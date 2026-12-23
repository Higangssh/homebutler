package docker

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestWhatANewContainerWouldNotHave(t *testing.T) {
	id := strings.Repeat("ab12", 16)
	volume := func(name, to string) inspectMount {
		return inspectMount{Type: "volume", Name: name, Destination: to, RW: true}
	}
	for name, tc := range map[string]struct {
		mounts []inspectMount
		diff   string
		want   []DataAtRisk
	}{
		"nothing": {want: []DataAtRisk{}},
		"what programs write at every start": {
			diff: "C /etc\nA /run/nginx.pid\nC /etc/nginx/conf.d/default.conf\nA /var/cache/app/index.db\nA /tmp/x.sqlite\n" +
				"A /home/node/.cache/n8n/a.db\nA /app/logs/requests.db\nA /root/.aspnet/key.xml\nA /app/node_modules/x/data.db",
			want: []DataAtRisk{}},
		"a database made in the container": {
			diff: "C /var/lib/grafana\nA /var/lib/grafana/grafana.db\nA /var/lib/grafana/other.db\nA /var/lib/grafana/plugins/a.js",
			want: []DataAtRisk{{"/var/lib/grafana/grafana.db", InContainer}}},
		"a database the image brought":     {diff: "C /macvendor.db\nD /old.db", want: []DataAtRisk{}},
		"a link to a database in a volume": {diff: "A /link/a.db", want: []DataAtRisk{}},
		"a data folder of a database server": {
			diff: "A /pg/PG_VERSION\nA /pg/base\nA /my/ibdata1",
			want: []DataAtRisk{{"/my/ibdata1", InContainer}, {"/pg/PG_VERSION", InContainer}}},
		"a volume nobody named": {
			mounts: []inspectMount{volume(id, "/data"), volume(id, "/cache"), volume(id, "/transcode"), volume("db", "/db"),
				{Type: "bind", Source: "/srv", Destination: "/srv", RW: true},
				{Type: "volume", Name: id, Destination: "/ro"}},
			want: []DataAtRisk{{"/data", InUnnamedVolume}}},
	} {
		t.Run(name, func(t *testing.T) {
			got := atRiskIn(tc.mounts, tc.diff, func(p string) bool { return strings.HasPrefix(p, "/link/") })
			if got == nil || !slices.Equal(got, tc.want) {
				t.Errorf("got %+v, want %+v", got, tc.want)
			}
		})
	}
	var many strings.Builder
	for i := range 50 {
		many.WriteString("A /d" + strings.Repeat("x", i) + "/a.db\n")
	}
	if got := atRiskIn(nil, many.String(), func(string) bool { return false }); len(got) != maxAtRisk {
		t.Errorf("%d places named", len(got))
	}
}

func TestInspectSaysWhatIsAtRisk(t *testing.T) {
	doc := `[{"Name":"/x","Config":{"Image":"img"},"Mounts":[{"Type":"volume","Name":"` + strings.Repeat("0f", 32) + `","Destination":"/data","RW":true}]}]`
	res, err := parseDockerInspect(doc, "A /app/app.sqlite", func(string) bool { return false }, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(res)
	if want := `"data_at_risk":[{"path":"/data","where":"unnamed_volume"},{"path":"/app/app.sqlite","where":"container"}]`; !strings.Contains(string(b), want) {
		t.Errorf("%s", b)
	}
}

// A docker that hangs on the container's files does not hold up the rest, and
// the answer says that they were not looked at.
func TestInspectDoesNotWaitForAHangingDiff(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake docker is a shell script")
	}
	dir := t.TempDir()
	script := "#!/bin/sh\ncase $1 in inspect) echo '[{\"Name\":\"/x\",\"Config\":{\"Image\":\"img\"}}]';; diff) echo slow >&2; sleep 15;; cp) sleep 15 & sleep 15;; esac\n"
	if err := os.WriteFile(filepath.Join(dir, "docker"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	was := lookWithin
	lookWithin = 200 * time.Millisecond
	t.Cleanup(func() { lookWithin = was })

	began := time.Now()
	res, err := Inspect("x")
	if err != nil || res.Image != "img" || res.DataAtRisk == nil || !strings.Contains(res.DataAtRiskError, "no answer within") {
		t.Errorf("%+v, %v", res, err)
	}
	if isLink("x", "/a.db") {
		t.Error("a file nobody could look at is a link")
	}
	if took := time.Since(began); took > 10*time.Second {
		t.Errorf("took %s", took)
	}
}
