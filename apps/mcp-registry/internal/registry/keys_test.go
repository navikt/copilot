package registry

import (
	"encoding/json"
	"flag"
	"os"
	"reflect"
	"strings"
	"testing"
)

var updateKeys = flag.Bool("update-keys", false, "rewrite fleet-control's copy of the entry key tree")

// fleet-control cannot import this module, so it embeds this tree to refuse keys that differ from a
// field here only in letter case (encoding/json would still decode them).
const fleetKeysPath = "../../../fleet-control/internal/api/registry_keys.json"

// keyTree: a struct is an object of its JSON keys, a map is "*" (keys are data), anything else null.
func keyTree(t reflect.Type) any {
	for t.Kind() == reflect.Pointer || t.Kind() == reflect.Slice || t.Kind() == reflect.Array {
		t = t.Elem()
	}
	switch t.Kind() {
	case reflect.Map:
		return "*"
	case reflect.Struct:
		out := map[string]any{}
		addFields(t, out)
		if len(out) == 0 {
			return nil
		}
		return out
	}
	return nil
}

// addFields follows encoding/json: an untagged field uses its Go name, an untagged embedded struct
// promotes its fields, "-" and unexported fields are skipped. shortcut: no dominance rules for
// conflicting promoted names, upgrade if an entry type ever embeds two structs with a shared key.
func addFields(t reflect.Type, out map[string]any) {
	for i := range t.NumField() {
		f := t.Field(i)
		tag := f.Tag.Get("json")
		name, _, _ := strings.Cut(tag, ",")
		if tag == "-" {
			continue
		}
		ft := f.Type
		if ft.Kind() == reflect.Pointer {
			ft = ft.Elem()
		}
		if f.Anonymous && name == "" && ft.Kind() == reflect.Struct {
			addFields(ft, out)
			continue
		}
		if !f.IsExported() {
			continue
		}
		if name == "" {
			name = f.Name
		}
		out[name] = keyTree(f.Type)
	}
}

func TestFleetControlKeyTreeMatchesEntry(t *testing.T) {
	want, err := json.MarshalIndent(keyTree(reflect.TypeFor[StaticServerData]()), "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	want = append(want, '\n')
	if *updateKeys {
		if err = os.WriteFile(fleetKeysPath, want, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	got, err := os.ReadFile(fleetKeysPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(want) {
		t.Fatalf("%s is stale; run: go test ./internal/registry -run TestFleetControlKeyTreeMatchesEntry -update-keys", fleetKeysPath)
	}
}

func TestKeyTreeFollowsNewFields(t *testing.T) {
	type embedded struct {
		Promoted string `json:"promoted"`
	}
	type entry struct {
		embedded
		Untagged string
		Skipped  string `json:"-"`
		Added    []struct {
			Inner string `json:"innerKey"`
		} `json:"addedKey"`
		Data map[string]string `json:"data"`
	}
	tree := keyTree(reflect.TypeFor[entry]()).(map[string]any)
	if !reflect.DeepEqual(tree["addedKey"], map[string]any{"innerKey": nil}) || tree["data"] != "*" ||
		!hasKey(tree, "promoted") || !hasKey(tree, "Untagged") || hasKey(tree, "Skipped") || hasKey(tree, "-") {
		t.Fatalf("new fields missing from the key tree: %v", tree)
	}
}

func hasKey(m map[string]any, k string) bool { _, ok := m[k]; return ok }
