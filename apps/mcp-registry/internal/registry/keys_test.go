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
		for i := range t.NumField() {
			f := t.Field(i)
			name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
			if !f.IsExported() || name == "-" || name == "" {
				continue
			}
			out[name] = keyTree(f.Type)
		}
		if len(out) == 0 {
			return nil
		}
		return out
	}
	return nil
}

func TestFleetControlKeyTreeMatchesEntry(t *testing.T) {
	want, err := json.MarshalIndent(keyTree(reflect.TypeFor[StaticServerData]()), "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	want = append(want, '\n')
	if *updateKeys {
		if err := os.WriteFile(fleetKeysPath, want, 0o644); err != nil {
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
	type entry struct {
		StaticServerData
		Added []struct {
			Inner string `json:"innerKey"`
		} `json:"addedKey"`
		Data map[string]string `json:"data"`
	}
	tree := keyTree(reflect.TypeFor[entry]()).(map[string]any)
	if !reflect.DeepEqual(tree["addedKey"], map[string]any{"innerKey": nil}) || tree["data"] != "*" {
		t.Fatalf("new fields missing from the key tree: %v", tree)
	}
}
