// Package composefile reads two things out of a docker compose file: the value
// a service gives an environment variable, and the user it runs as.
//
// The values are secrets as a rule, so no error made here repeats one, nor the
// YAML parser's own message, which quotes the line it stopped at.
package composefile

import (
	"errors"
	"fmt"
	"io/fs"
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
// it came from somewhere this cannot see, which is not the same as unset. So
// is an env_file that cannot be read, or an extends, when nothing else sets it.
func Env(path, service, name string) (string, error) {
	svc, err := read(path, service)
	if err != nil {
		return "", err
	}
	value, found, err := inEnvironment(&svc.Environment, name)
	if err != nil {
		return "", fmt.Errorf("%s has an environment that could not be read", path)
	}
	if found {
		return expand(value, name, path)
	}
	value, found, err = inEnvFiles(&svc.EnvFile, name, path)
	if err != nil || found {
		return value, err
	}
	if !svc.Extends.IsZero() {
		return "", fmt.Errorf("%s has the service extend another one, which was not read", path)
	}
	return "", nil
}

// inEnvironment decodes rather than walks the nodes, which is what follows an
// alias and a merge. The error quotes the file, so it is not to be shown.
func inEnvironment(env *yaml.Node, name string) (value string, found bool, err error) {
	passedOn := "${" + name + "}" // from compose's own environment
	node := env
	if node.Kind == yaml.AliasNode {
		node = node.Alias
	}
	switch node.Kind {
	case yaml.SequenceNode: // - NAME=value
		var list []string
		if err := node.Decode(&list); err != nil {
			return "", false, err
		}
		for _, item := range list {
			key, v, hasValue := strings.Cut(item, "=")
			if key != name {
				continue
			}
			if !hasValue {
				v = passedOn
			}
			value, found = v, true
		}
	case yaml.MappingNode: // NAME: value
		var vars map[string]*string
		if err := node.Decode(&vars); err != nil {
			return "", false, err
		}
		v, ok := vars[name]
		if ok && v == nil {
			v = &passedOn
		}
		if ok {
			value, found = *v, true
		}
	}
	return value, found, nil
}

// envFile is an entry of env_file: a path, or a mapping that has one.
type envFile struct {
	Path     string `yaml:"path"`
	Required *bool  `yaml:"required"`
}

func (f *envFile) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind == yaml.ScalarNode {
		f.Path = n.Value
		return nil
	}
	type mapping envFile
	return n.Decode((*mapping)(f))
}

// inEnvFiles looks through a service's env_file entries, of which the last one
// that sets name counts. Only those beside the compose file or below it are
// read: an archive must not get its answer from a file of this machine.
//
// No error here wraps fs.ErrNotExist, which says that there is no compose file.
func inEnvFiles(entries *yaml.Node, name, path string) (value string, found bool, err error) {
	var files []envFile
	if entries.Kind == yaml.ScalarNode {
		files = []envFile{{Path: entries.Value}}
	} else if err := entries.Decode(&files); err != nil && !entries.IsZero() {
		return "", false, fmt.Errorf("%s has an env_file that could not be read", path)
	}
	// A line that names it in a form dotEnv does not read.
	unread := regexp.MustCompile(`(?m)^\s*(?:export\s+)?` + regexp.QuoteMeta(name) + `\s*(?::|$)`)
	for i := len(files) - 1; i >= 0; i-- {
		file, err := expand(files[i].Path, "env_file", path)
		if err != nil {
			return "", false, err
		}
		if !filepath.IsLocal(filepath.FromSlash(file)) {
			return "", false, fmt.Errorf("%s has the env_file %s, which is outside its folder and was not read", path, file)
		}
		data, err := os.ReadFile(filepath.Join(filepath.Dir(path), filepath.FromSlash(file)))
		if errors.Is(err, fs.ErrNotExist) {
			if files[i].Required != nil && !*files[i].Required {
				continue
			}
			return "", false, fmt.Errorf("%s has the env_file %s, which is not there", path, file)
		}
		if err != nil {
			return "", false, err
		}
		if value, found = parseEnv(data)[name]; found {
			if strings.Contains(value, "$") {
				return "", false, fmt.Errorf("%s has the env_file %s, where %s holds a $ and was not read", path, file, name)
			}
			return value, true, nil
		}
		if unread.Match(data) {
			return "", false, fmt.Errorf("%s has the env_file %s, where %s could not be read", path, file, name)
		}
	}
	return "", false, nil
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
	EnvFile     yaml.Node `yaml:"env_file"`
	Extends     yaml.Node `yaml:"extends"`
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

// dotEnv is the variables in the file at path. One that is not there has none.
func dotEnv(path string) map[string]string {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	return parseEnv(data)
}

// parseEnv reads NAME=value lines.
func parseEnv(data []byte) map[string]string {
	vars := map[string]string{}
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
