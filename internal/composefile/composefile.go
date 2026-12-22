// Package composefile reads two things out of a docker compose file: the value
// a service gives an environment variable, and the user it runs as.
//
// The values are secrets as a rule, so no error made here repeats one, nor the
// YAML parser's own message, which quotes the line it stopped at.
package composefile

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"
)

// ErrNoService is a file that declares no service of that name.
var ErrNoService = errors.New("no such service")

// Env returns what the compose file at path sets name to for service, and ""
// when it does not set it. A value taken from a variable, as in ${APP_KEY},
// is looked up in the .env file beside it. One that is not there is an error:
// it came from somewhere this cannot see, which is not the same as unset.
func Env(path, service, name string) (string, error) {
	svc, err := read(path, service)
	if err != nil {
		return "", err
	}
	env := svc.Environment
	for env.Kind == yaml.AliasNode {
		env = *env.Alias
	}
	value, found := "", false
	switch env.Kind {
	case yaml.SequenceNode: // - NAME=value
		for _, item := range env.Content {
			key, v, hasValue := strings.Cut(item.Value, "=")
			if key != name {
				continue
			}
			if !hasValue { // passed on from compose's own environment
				v = "${" + name + "}"
			}
			value, found = v, true
		}
	case yaml.MappingNode: // NAME: value
		for i := 0; i+1 < len(env.Content); i += 2 {
			if env.Content[i].Value != name {
				continue
			}
			value, found = env.Content[i+1].Value, true
			if env.Content[i+1].Tag == "!!null" {
				value = "${" + name + "}"
			}
		}
	}
	if !found {
		return "", nil
	}
	return expand(value, name, path)
}

// User is the service's user:, and "" when it has none.
func User(path, service string) (string, error) {
	svc, err := read(path, service)
	if err != nil {
		return "", err
	}
	return expand(svc.User, "user", path)
}

type declared struct {
	Environment yaml.Node `yaml:"environment"`
	User        string    `yaml:"user"`
}

func read(path, service string) (declared, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return declared{}, err
	}
	var file struct {
		Services map[string]declared `yaml:"services"`
	}
	if err := yaml.Unmarshal(data, &file); err != nil {
		return declared{}, fmt.Errorf("%s is not valid YAML", path)
	}
	svc, ok := file.Services[service]
	if !ok {
		return declared{}, ErrNoService
	}
	return svc, nil
}

// reference is compose's $$, $NAME, ${NAME} and ${NAME:-default}. The other
// forms are left for expand to refuse.
var reference = regexp.MustCompile(`\$(?:\$|([A-Za-z_][A-Za-z0-9_]*)|\{([A-Za-z_][A-Za-z0-9_]*)(?::?-([^${}]*))?\}|)`)

func expand(value, name, path string) (string, error) {
	if !strings.Contains(value, "$") {
		return value, nil
	}
	vars := dotEnv(filepath.Join(filepath.Dir(path), ".env"))
	unknown := false
	out := reference.ReplaceAllStringFunc(value, func(ref string) string {
		if ref == "$$" {
			return "$"
		}
		m := reference.FindStringSubmatch(ref)
		if v := vars[m[1]+m[2]]; v != "" {
			return v
		}
		if m[3] == "" {
			unknown = true
		}
		return m[3]
	})
	if unknown {
		return "", fmt.Errorf("%s takes %s from a variable that is not in the .env file beside it", path, name)
	}
	return out, nil
}

// dotEnv reads NAME=value lines. A file that is not there has none.
func dotEnv(path string) map[string]string {
	vars := map[string]string{}
	data, err := os.ReadFile(path)
	if err != nil {
		return vars
	}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimPrefix(strings.TrimSpace(line), "export ")
		key, value, ok := strings.Cut(line, "=")
		if !ok || strings.HasPrefix(line, "#") {
			continue
		}
		value = strings.TrimSpace(value)
		if n := len(value); n >= 2 && (value[0] == '"' || value[0] == '\'') && value[n-1] == value[0] {
			value = value[1 : n-1]
		} else if i := strings.Index(value, " #"); i >= 0 {
			value = strings.TrimSpace(value[:i])
		}
		vars[strings.TrimSpace(key)] = value
	}
	return vars
}
