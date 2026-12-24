package config

import (
	"fmt"
	"strconv"

	"gopkg.in/yaml.v3"
)

// AddServers is the config file current with servers added to its list. The
// text that is there stays as it is, comments and blank lines included. It
// fails where that cannot be done, such as for a list written on one line, and
// for a name the list already has.
//
// It is not a Patch, because the dashboard makes those and a server here
// carries what a browser may not choose: the key file, and local.
func AddServers(current []byte, servers []ServerConfig) ([]byte, error) {
	for _, s := range servers {
		var file Config
		if err := yaml.Unmarshal(current, &file); err != nil {
			return nil, fmt.Errorf("failed to parse config: %w", err)
		}
		if file.FindServer(s.Name) != nil {
			return nil, fmt.Errorf("server %q is in the config already", s.Name)
		}

		at := func(key string) []step { return []step{mapKey("servers"), seqItem(s.Name), mapKey(key)} }
		edits := []edit{textEdit(at("name"), s.Name), textEdit(at("host"), s.Host)}
		if s.Local {
			edits = append(edits, edit{path: at("local"), value: "true"})
		}
		if s.Port != 0 {
			edits = append(edits, edit{path: at("port"), value: strconv.Itoa(s.Port)})
		}
		for _, field := range []struct{ key, value string }{
			{"user", s.User}, {"key", s.KeyFile}, {"auth", s.AuthMode}, {"password", s.Password}, {"bin", s.BinPath},
		} {
			if field.value != "" {
				edits = append(edits, textEdit(at(field.key), field.value))
			}
		}
		var err error
		if current, err = applyEdits(current, edits, nil); err != nil {
			return nil, err
		}
	}
	return current, nil
}
