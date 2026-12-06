package runtimecfg

import (
	"os"
	"path/filepath"
	"testing"

	"go.yaml.in/yaml/v3"
)

const whitelistAnnotation = "nginx.ingress.kubernetes.io/whitelist-source-range"

// checkIngressManifest requires a non-empty, valid whitelist on a runtime ingress manifest.
func checkIngressManifest(doc []byte) error {
	var m struct {
		Metadata struct {
			Annotations map[string]string `yaml:"annotations"`
		} `yaml:"metadata"`
	}
	if err := yaml.Unmarshal(doc, &m); err != nil {
		return err
	}
	_, err := ParseWhitelist(m.Metadata.Annotations[whitelistAnnotation])
	return err
}

func manifest(annotation string) []byte {
	return []byte("metadata:\n  annotations:\n    " + annotation + "\n")
}

func TestRuntimeContractIngressWhitelist(t *testing.T) {
	if err := checkIngressManifest(manifest(whitelistAnnotation + `: "203.0.113.4/32,198.51.100.0/24"`)); err != nil {
		t.Fatalf("valid manifest rejected: %v", err)
	}
	for name, doc := range map[string][]byte{
		"empty_list":    manifest(whitelistAnnotation + `: ""`),
		"missing_key":   manifest(`other: "203.0.113.4/32"`),
		"no_annotation": []byte("metadata:\n  name: x\n"),
		"catch_all":     manifest(whitelistAnnotation + `: "0.0.0.0/0"`),
	} {
		if checkIngressManifest(doc) == nil {
			t.Errorf("%s: manifest accepted", name)
		}
	}
}

// Any runtime ingress manifest added under .nais must carry a valid whitelist. None exists before runtime PR 4.
func TestRuntimeIngressManifestsInRepo(t *testing.T) {
	files, err := filepath.Glob("../../.nais/runtime-ingress*.yaml")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		doc, err := os.ReadFile(f) // #nosec G304 -- glob of repo files
		if err != nil {
			t.Fatal(err)
		}
		if err := checkIngressManifest(doc); err != nil {
			t.Errorf("%s: %v", f, err)
		}
	}
}
