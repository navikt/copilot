package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"go.yaml.in/yaml/v3"
)

const (
	apiVersion   = "fleet.nav.no/v1alpha1"
	maxBodyBytes = 256 << 10
	maxFileBytes = 64 << 10
	maxFiles     = 50
	declFile     = "repositorybinding.yaml"
)

var allowedKinds = map[string]bool{"MCPServer": true, "AgentProfile": true, "WorkloadBinding": true}

type metadata struct {
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
}

// object is one file's object. body holds apiVersion, kind, metadata and
// spec as parsed from the file and is what goes on the wire.
type object struct {
	Kind     string
	Metadata metadata
	body     map[string]any
}

func (o object) MarshalJSON() ([]byte, error) { return json.Marshal(o.body) }

func (o object) id() string { return o.Kind + "/" + o.Metadata.Namespace + "/" + o.Metadata.Name }

// inventoryError fails the whole run before any token is minted. file is the
// file name inside .nais/fleet (empty for the directories), text is fixed.
type inventoryError struct {
	file string
	text string
}

func (e *inventoryError) Error() string { return e.file + ": " + e.text }

func invErr(file, text string) error { return &inventoryError{file: file, text: text} }

// readInventory applies the inventory rule from docs/fleet/team-workflow.md.
// It returns the objects sorted by kind/namespace/name, the names of ignored
// entries and the RepositoryBinding declaration, which is shown and sent
// separately but never as an object (the core refuses that kind there).
func readInventory(root string) ([]object, []string, *object, error) {
	for _, dir := range []string{".nais", ".nais/fleet"} {
		fi, err := os.Lstat(filepath.Join(root, dir))
		if errors.Is(err, fs.ErrNotExist) {
			return []object{}, nil, nil, nil
		}
		if err != nil {
			return nil, nil, nil, invErr(dir, "kunne ikke leses")
		}
		if fi.Mode()&fs.ModeSymlink != 0 {
			return nil, nil, nil, invErr(dir, "er en symbolsk lenke")
		}
		if !fi.IsDir() {
			return nil, nil, nil, invErr(dir, "er ikke en mappe")
		}
	}
	fleetDir := filepath.Join(root, ".nais", "fleet")
	entries, err := os.ReadDir(fleetDir)
	if err != nil {
		return nil, nil, nil, invErr(".nais/fleet", "kunne ikke leses")
	}
	if len(entries) > maxFiles {
		return nil, nil, nil, invErr(".nais/fleet", "har flere enn 50 filer")
	}
	objects := []object{}
	var ignored []string
	var decl *object
	seen := map[string]string{}
	for _, e := range entries {
		name := e.Name()
		p := filepath.Join(fleetDir, name)
		fi, err := os.Lstat(p)
		if err != nil {
			return nil, nil, nil, invErr(name, "kunne ikke leses")
		}
		if fi.Mode()&fs.ModeSymlink != 0 {
			return nil, nil, nil, invErr(name, "er en symbolsk lenke")
		}
		if !strings.HasSuffix(name, ".yaml") || !fi.Mode().IsRegular() {
			ignored = append(ignored, name)
			continue
		}
		obj, err := readObject(p, fi)
		if err != nil {
			return nil, nil, nil, invErr(name, err.Error())
		}
		if (obj.Kind == "RepositoryBinding") != (name == declFile) {
			return nil, nil, nil, invErr(name, "RepositoryBinding hører hjemme i "+declFile+", og bare der")
		}
		if name == declFile {
			delete(obj.body, "spec")
			decl = &obj
			continue
		}
		if other, dup := seen[obj.id()]; dup {
			return nil, nil, nil, invErr(name, "har samme kind, namespace og navn som "+other)
		}
		seen[obj.id()] = name
		objects = append(objects, obj)
	}
	sort.Slice(objects, func(i, j int) bool { return objects[i].id() < objects[j].id() })
	return objects, ignored, decl, nil
}

func readObject(p string, want fs.FileInfo) (object, error) {
	f, err := os.Open(p) // #nosec G304 -- path is an Lstat-checked entry of .nais/fleet
	if err != nil {
		return object{}, errors.New("kunne ikke leses")
	}
	defer func() { _ = f.Close() }()
	got, err := f.Stat()
	if err != nil || !os.SameFile(want, got) {
		return object{}, errors.New("endret seg under lesing")
	}
	b, err := io.ReadAll(io.LimitReader(f, maxFileBytes+1))
	if err != nil {
		return object{}, errors.New("kunne ikke leses")
	}
	if len(b) > maxFileBytes {
		return object{}, errors.New("er over 64 KiB")
	}
	dec := yaml.NewDecoder(bytes.NewReader(b))
	var doc yaml.Node
	if err := dec.Decode(&doc); err != nil {
		if errors.Is(err, io.EOF) {
			return object{}, errors.New("er tom")
		}
		return object{}, errors.New("er ikke gyldig YAML")
	}
	var extra yaml.Node
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return object{}, errors.New("har mer enn ett YAML-dokument")
	}
	if dupKey(&doc) {
		return object{}, errors.New("har samme nøkkel to ganger")
	}
	var raw struct {
		APIVersion string `yaml:"apiVersion"`
		Kind       string `yaml:"kind"`
		Metadata   struct {
			Name      string `yaml:"name"`
			Namespace string `yaml:"namespace"`
		} `yaml:"metadata"`
	}
	var full map[string]any
	if err := doc.Decode(&raw); err != nil {
		return object{}, errors.New("har feil form")
	}
	if err := doc.Decode(&full); err != nil {
		return object{}, errors.New("har feil form")
	}
	body := map[string]any{}
	for _, k := range []string{"apiVersion", "kind", "metadata", "spec"} {
		if v, ok := full[k]; ok {
			body[k] = v
		}
	}
	if _, err := json.Marshal(body); err != nil {
		return object{}, errors.New("har verdier som ikke kan sendes som JSON")
	}
	switch {
	case raw.APIVersion != apiVersion:
		return object{}, fmt.Errorf("må ha apiVersion %s", apiVersion)
	case !allowedKinds[raw.Kind] && raw.Kind != "RepositoryBinding":
		return object{}, errors.New("har en kind som ikke støttes")
	case raw.Metadata.Name == "" || raw.Metadata.Namespace == "":
		return object{}, errors.New("mangler metadata.name eller metadata.namespace")
	}
	return object{Kind: raw.Kind, Metadata: metadata{Namespace: raw.Metadata.Namespace, Name: raw.Metadata.Name}, body: body}, nil
}

// dupKey reports a mapping with the same key twice at any depth.
func dupKey(n *yaml.Node) bool {
	if n.Kind == yaml.MappingNode {
		keys := map[string]bool{}
		for i := 0; i+1 < len(n.Content); i += 2 {
			k := n.Content[i].Value
			if keys[k] {
				return true
			}
			keys[k] = true
		}
	}
	for _, c := range n.Content {
		if dupKey(c) {
			return true
		}
	}
	return false
}
