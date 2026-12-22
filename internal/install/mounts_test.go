package install

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"text/template"
)

// installedAs writes the compose file an install of app would, and registers
// it. It returns the app's directory.
func installedAs(t *testing.T, name, compose string) string {
	t.Helper()
	dir := AppDir(name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "docker-compose.yml"), []byte(compose), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := saveInstalled(installedApp{Name: name, Path: dir}); err != nil {
		t.Fatal(err)
	}
	return dir
}

func render(t *testing.T, app App, dir string) string {
	t.Helper()
	tmpl, err := template.New(app.Name).Parse(app.ComposeFile)
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	if err := tmpl.Execute(&b, composeContext{
		Port: app.DefaultPort, AppDir: dir, DataDir: filepath.Join(dir, "data"), UID: 1000, GID: 1000,
		User: "1000:1000", MediaDir: "/mnt/media", DockerSocket: "/var/run/docker.sock",
	}); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

// Every app in the catalogue that keeps data on the host must have it found,
// and nothing outside its data folder.
func TestDataMountsOfEveryCatalogueApp(t *testing.T) {
	for name, app := range Registry {
		t.Run(name, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			dir := installedAs(t, name, render(t, app, AppDir(name)))
			data := filepath.Join(dir, "data")
			got := DataMounts()
			if strings.Contains(app.ComposeFile, "{{.DataDir}}") && len(got) == 0 {
				t.Fatal("no data folder found, so restoring this app's own backup would be refused")
			}
			for _, m := range got {
				state := slices.ContainsFunc(app.StateDirs, func(s StateDir) bool { return m == filepath.Join(dir, s.Name) })
				if m != data && !state && !strings.HasPrefix(m, data+string(filepath.Separator)) {
					t.Errorf("%s is not a folder this app keeps data in", m)
				}
			}
			for _, never := range []string{dir, filepath.Join(dir, "docker-compose.yml"), "/mnt/media", "/var/run/docker.sock"} {
				if slices.Contains(got, never) {
					t.Errorf("%s is permitted", never)
				}
			}
		})
	}
}

func TestDataMountsLeavesOutWhatIsNotTheAppsData(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	other := AppDir("gitea")
	dir := installedAs(t, "vaultwarden", `services:
  v:
    image: x
    volumes:
      - `+AppDir("vaultwarden")+`/data:/data
      - type: bind
        source: `+AppDir("vaultwarden")+`/more
        target: /more
      - `+AppDir("vaultwarden")+`:/all
      - `+AppDir("vaultwarden")+`/docker-compose.yml:/c
      - `+AppDir("vaultwarden")+`/.env:/env
      - `+AppDir("vaultwarden")+`/data/../../gitea/data:/other
      - `+other+`/data:/other2
      - /etc:/etc
      - named:/n
      - /anonymous
`)
	want := []string{filepath.Join(dir, "data"), filepath.Join(dir, "more")}
	if got := DataMounts(); !slices.Equal(got, want) {
		t.Errorf("DataMounts() = %v, want %v", got, want)
	}

	// Only what the registry names counts: a folder that merely looks like an
	// app has nothing.
	if err := os.MkdirAll(other, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(other, "docker-compose.yml"), []byte("services: {g: {volumes: [\""+other+"/data:/d\"]}}"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := DataMounts(); !slices.Equal(got, want) {
		t.Errorf("an app that is not in the registry changed the answer to %v", got)
	}
}
