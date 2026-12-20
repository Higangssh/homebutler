package contract

import (
	"os"
	"testing"

	"gopkg.in/yaml.v3"
)

// The API reference on the docs site is built from this file, and a YAML
// mistake in it, such as a bare ": " or an unescaped apostrophe inside a
// description, fails only the docs build, after a pull request looks green.
// Reading it here puts the failure next to the change.
func TestTheOpenAPISpecIsValidYAML(t *testing.T) {
	data, err := os.ReadFile("../../docs/openapi/homebutler.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var spec struct {
		OpenAPI string         `yaml:"openapi"`
		Paths   map[string]any `yaml:"paths"`
	}
	if err := yaml.Unmarshal(data, &spec); err != nil {
		t.Fatalf("docs/openapi/homebutler.yaml does not parse: %v", err)
	}
	if spec.OpenAPI == "" || len(spec.Paths) == 0 {
		t.Fatalf("docs/openapi/homebutler.yaml parsed but has no openapi version or paths")
	}
}
