package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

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
	Namespace string
	Name      string
}

// object is one file's object. body holds apiVersion, kind, metadata and
// spec as parsed from the file and is what goes on the wire.
type object struct {
	Kind     string
	Metadata metadata
	body     map[string]any
	// specDropped: the declaration had a spec the core does not read; the summary says so.
	specDropped bool
}

func (o object) MarshalJSON() ([]byte, error) { return json.Marshal(o.body) }

func (o object) id() ident {
	return ident{Kind: o.Kind, Namespace: o.Metadata.Namespace, Name: o.Metadata.Name}
}

func less(a, b ident) bool {
	if a.Kind != b.Kind {
		return a.Kind < b.Kind
	}
	if a.Namespace != b.Namespace {
		return a.Namespace < b.Namespace
	}
	return a.Name < b.Name
}

// inventoryError fails the whole run before any token is minted. file and
// other are caller-controlled names and are rendered through code(); text is
// fixed.
type inventoryError struct {
	file  string
	text  string
	other string
}

func (e *inventoryError) Error() string { return e.file + ": " + e.text }

func invErr(file, text string) error { return &inventoryError{file: file, text: text} }

// git runs a plumbing command against the checkout. Only the object store is
// read, so .gitattributes, filters and working-tree edits cannot change bytes.
func git(root string, args ...string) ([]byte, error) {
	cmd := exec.Command("git", append([]string{"-c", "safe.directory=*", "-c", "core.fsmonitor=false", "-C", root}, args...)...) // #nosec G204 -- fixed git plumbing commands
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "HOME=/nonexistent"}
	return cmd.Output()
}

type treeEntry struct {
	mode, typ, oid, name string
}

// lsTree lists path at sha. With a trailing slash it lists the tree's children.
func lsTree(root, sha, path string) ([]treeEntry, error) {
	out, err := git(root, "ls-tree", "-z", sha, "--", path)
	if err != nil {
		return nil, err
	}
	var es []treeEntry
	for _, rec := range strings.Split(string(out), "\x00") {
		if rec == "" {
			continue
		}
		meta, name, ok := strings.Cut(rec, "\t")
		f := strings.Fields(meta)
		if !ok || len(f) != 3 {
			return nil, errors.New("ls-tree")
		}
		if i := strings.LastIndex(name, "/"); i >= 0 {
			name = name[i+1:]
		}
		es = append(es, treeEntry{mode: f[0], typ: f[1], oid: f[2], name: name})
	}
	return es, nil
}

// checkHead verifies that the checkout is exactly sha.
func checkHead(root, sha string) error {
	out, err := git(root, "rev-parse", "--verify", "HEAD^{commit}")
	if err != nil || strings.TrimSpace(string(out)) != sha {
		return invErr(".", "checkout er ikke commiten jobben gjelder")
	}
	return nil
}

// readInventory applies the inventory rule from docs/fleet/team-workflow.md
// to the tree at sha. It returns the objects sorted by kind/namespace/name,
// the names of ignored entries and the RepositoryBinding declaration, which
// is sent separately and never as an object (the core refuses that kind there).
func readInventory(root, sha string) ([]object, []string, *object, error) {
	for _, dir := range []string{".nais", ".nais/fleet"} {
		es, err := lsTree(root, sha, dir)
		if err != nil {
			return nil, nil, nil, invErr(dir, "kunne ikke leses")
		}
		if len(es) == 0 {
			return []object{}, nil, nil, nil
		}
		switch {
		case es[0].mode == "120000":
			return nil, nil, nil, invErr(dir, "er en symbolsk lenke")
		case es[0].mode != "040000":
			return nil, nil, nil, invErr(dir, "er ikke en mappe")
		}
	}
	entries, err := lsTree(root, sha, ".nais/fleet/")
	if err != nil {
		return nil, nil, nil, invErr(".nais/fleet", "kunne ikke leses")
	}
	// The core's limit is on objects: the declaration and ignored files do not count.
	manifests := 0
	for _, e := range entries {
		if strings.HasSuffix(e.name, ".yaml") && e.name != declFile {
			manifests++
		}
	}
	if manifests > maxFiles {
		return nil, nil, nil, invErr(".nais/fleet", "har flere enn 50 objektfiler (.yaml)")
	}
	objects := []object{}
	var ignored []string
	var decl *object
	seen := map[ident]string{}
	for _, e := range entries {
		name := e.name
		if !utf8.ValidString(name) {
			return nil, nil, nil, invErr("?", "har et filnavn som ikke er gyldig UTF-8")
		}
		regular := e.mode == "100644" || e.mode == "100755"
		switch {
		case e.mode == "120000":
			return nil, nil, nil, invErr(name, "er en symbolsk lenke")
		case !strings.HasSuffix(name, ".yaml"):
			ignored = append(ignored, name)
			continue
		case !regular:
			return nil, nil, nil, invErr(name, "er ikke en vanlig fil")
		}
		obj, err := readObject(root, e.oid)
		if err != nil {
			return nil, nil, nil, invErr(name, err.Error())
		}
		// Data only for now: the core will check it against GitHub (#3772).
		obj.body["source"] = map[string]any{"path": ".nais/fleet/" + name, "blob": e.oid}
		if (obj.Kind == "RepositoryBinding") != (name == declFile) {
			return nil, nil, nil, invErr(name, "RepositoryBinding hører hjemme i "+declFile+", og bare der")
		}
		if name == declFile {
			_, obj.specDropped = obj.body["spec"]
			delete(obj.body, "spec")
			decl = &obj
			continue
		}
		if other, dup := seen[obj.id()]; dup {
			return nil, nil, nil, &inventoryError{file: name, text: "har samme kind, namespace og navn som", other: other}
		}
		seen[obj.id()] = name
		objects = append(objects, obj)
	}
	sort.Slice(objects, func(i, j int) bool { return less(objects[i].id(), objects[j].id()) })
	return objects, ignored, decl, nil
}

func readObject(root, oid string) (object, error) {
	sz, err := git(root, "cat-file", "-s", oid)
	if err != nil {
		return object{}, errors.New("kunne ikke leses")
	}
	if n, aerr := strconv.Atoi(strings.TrimSpace(string(sz))); aerr != nil || n > maxFileBytes {
		return object{}, errors.New("er over 64 KiB")
	}
	b, err := git(root, "cat-file", "blob", oid)
	if err != nil || len(b) > maxFileBytes {
		return object{}, errors.New("kunne ikke leses")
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
	if hasAlias(&doc) {
		return object{}, errors.New("bruker anker, alias eller <<, som ikke er lov")
	}
	if dupKey(&doc) {
		return object{}, errors.New("har samme nøkkel to ganger")
	}
	var full map[string]any
	if err := doc.Decode(&full); err != nil {
		return object{}, errors.New("har feil form")
	}
	av, _ := full["apiVersion"].(string)
	kind, _ := full["kind"].(string)
	md, _ := full["metadata"].(map[string]any)
	name, _ := md["name"].(string)
	ns, _ := md["namespace"].(string)
	switch {
	case av != apiVersion:
		return object{}, fmt.Errorf("må ha apiVersion %s", apiVersion)
	case !allowedKinds[kind] && kind != "RepositoryBinding":
		return object{}, errors.New("har en kind som ikke støttes")
	case name == "" || ns == "":
		return object{}, errors.New("mangler metadata.name eller metadata.namespace (tekst)")
	case len(md) != 2:
		return object{}, errors.New("har andre felt i metadata enn name og namespace")
	}
	// The core decodes with DisallowUnknownFields; dropping a key here would send what it never checked.
	for k := range full {
		if k != "apiVersion" && k != "kind" && k != "metadata" && k != "spec" {
			return object{}, errors.New("har andre felt øverst enn apiVersion, kind, metadata og spec")
		}
	}
	body := map[string]any{"apiVersion": av, "kind": kind, "metadata": map[string]any{"name": name, "namespace": ns}}
	if spec, ok := full["spec"]; ok {
		body["spec"] = spec
	}
	if _, err := json.Marshal(body); err != nil {
		return object{}, errors.New("har verdier som ikke kan sendes som JSON")
	}
	return object{Kind: kind, Metadata: metadata{Namespace: ns, Name: name}, body: body}, nil
}

// hasAlias reports anchors and aliases anywhere, and merge keys (<< as a
// mapping key). They are refused before decoding, so expansion can never
// outgrow the size limits. << as a plain value is allowed.
func hasAlias(n *yaml.Node) bool {
	if n.Kind == yaml.AliasNode || n.Anchor != "" {
		return true
	}
	if n.Kind == yaml.MappingNode {
		for i := 0; i < len(n.Content); i += 2 {
			if k := n.Content[i]; k.Tag == "!!merge" || (k.Value == "<<" && k.Style == 0) {
				return true
			}
		}
	}
	for _, c := range n.Content {
		if hasAlias(c) {
			return true
		}
	}
	return false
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
