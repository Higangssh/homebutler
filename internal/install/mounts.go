package install

import (
	"os"
	"path/filepath"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// DataMounts returns the host folders inside an installed app's own directory
// that its compose file mounts, for every app in this machine's registry. They
// are the paths homebutler chose when it installed the app, so a restore may
// write to them without being told to.
//
// The folders are listed rather than the app's directory, because that also
// holds docker-compose.yml: a restore that could replace it would let an
// archive choose what the next `docker compose up` runs. For the same reason a
// compose file edited to mount the whole directory gives nothing. A media
// folder and the Docker socket lie outside it and are left out too.
//
// Nothing here is read from an archive. An app that is not in the registry, or
// whose compose file cannot be read, has none.
func DataMounts() []string {
	var out []string
	for name, app := range loadInstalled() {
		if ValidateAppName(name) != nil || !filepath.IsAbs(app.Path) {
			continue
		}
		out = append(out, dataMountsIn(filepath.Clean(app.Path))...)
	}
	sort.Strings(out)
	return out
}

func dataMountsIn(appDir string) []string {
	composeFile := filepath.Join(appDir, "docker-compose.yml")
	data, err := os.ReadFile(composeFile)
	if err != nil {
		return nil
	}
	var file struct {
		Services map[string]struct {
			Volumes []yaml.Node `yaml:"volumes"`
		} `yaml:"services"`
	}
	if yaml.Unmarshal(data, &file) != nil {
		return nil
	}
	var out []string
	for _, svc := range file.Services {
		for _, v := range svc.Volumes {
			source := filepath.Clean(volumeSource(v))
			rel, inside := strings.CutPrefix(source, appDir+string(filepath.Separator))
			// Only docker-compose.yml and what homebutler writes beside it are
			// files at the top; a mount of one of those is not app data.
			if !inside || source == composeFile || strings.HasPrefix(rel, ".") {
				continue
			}
			out = append(out, source)
		}
	}
	return out
}

// volumeSource is the host side of a compose volume, in its short form
// (/host:/container:ro) or its long one, and empty when it has none.
func volumeSource(v yaml.Node) string {
	var long struct {
		Type   string `yaml:"type"`
		Source string `yaml:"source"`
	}
	switch v.Kind {
	case yaml.ScalarNode:
		if source, _, ok := strings.Cut(v.Value, ":"); ok {
			return source
		}
	case yaml.MappingNode:
		if v.Decode(&long) == nil && long.Type == "bind" {
			return long.Source
		}
	}
	return ""
}
