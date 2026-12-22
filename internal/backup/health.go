package backup

import (
	"crypto/tls"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"
)

// HealthCheck is one HTTP request that an app answers one way when it works
// and another way, or not at all, when it does not.
type HealthCheck struct {
	Scheme string // "https", for a certificate nobody signed; "" is http
	// Host is the Host header, for an app that refuses names it was not told.
	Host string
	Path string // e.g. "/", "/health"
	// OldPath is asked instead when Path is a 404, as it is in an image from
	// before the app had it. Its answer is judged by ExpectCodes alone.
	OldPath     string
	ExpectCodes []int // of the answer, after any redirect
	// Body is what the answer has to hold, for an app that says in words what
	// its status does not. Compared without white space.
	Body          string
	ContainerPort string // the port in the container, one its template publishes

	// What a drill has to give the container besides its data, because the
	// template gives it too and the app does not work without.
	Env []string // variables, read from the compose file in the archive
	// OwnerEnv are variables too, for an image that gives its data to the user
	// they name. One the archive does not have is left out.
	OwnerEnv []string
	User     bool // the user: of that compose file, when it has one
	CapAdd   []string

	BootTimeout   time.Duration // max wait for container to start
	HealthTimeout time.Duration // max wait for the answer
}

const (
	DefaultBootTimeout   = 60 * time.Second
	DefaultHealthTimeout = 30 * time.Second

	// slowHealthTimeout is for an app that sets up or migrates a database
	// before it answers. The slowest here, stirling-pdf, takes 15 seconds on
	// two cores of a Mac mini, and a Raspberry Pi needs longer. Its image and
	// uptime-kuma's allow themselves two and three minutes.
	slowHealthTimeout = 3 * time.Minute
)

// HealthChecks maps app names to their health check. Every app in
// install.Registry has one, and each was seen to pass on a working install and
// to fail on a broken one whose container kept running.
var HealthChecks = map[string]HealthCheck{
	// The page on / is nginx's, and is there when the app behind it is not.
	"nginx-proxy-manager": {
		Path:          "/api/",
		ExpectCodes:   []int{200},
		Body:          `"status":"OK"`,
		ContainerPort: "81",
		BootTimeout:   DefaultBootTimeout,
		HealthTimeout: slowHealthTimeout,
	},
	"vaultwarden": {
		Path:          "/alive",
		ExpectCodes:   []int{200},
		ContainerPort: "80",
		BootTimeout:   DefaultBootTimeout,
		HealthTimeout: DefaultHealthTimeout,
	},
	"filebrowser": {
		Path:          "/health",
		ExpectCodes:   []int{200},
		Body:          `"status":"OK"`,
		ContainerPort: "80",
		User:          true, // its data is that user's, and its image has another
		BootTimeout:   DefaultBootTimeout,
		HealthTimeout: DefaultHealthTimeout,
	},
	// Static files behind nginx: the page is all there is to ask for, and any
	// path that does not exist answers with it too.
	"it-tools": {
		Path:          "/",
		ExpectCodes:   []int{200},
		Body:          "<title>IT Tools",
		ContainerPort: "80",
		BootTimeout:   DefaultBootTimeout,
		HealthTimeout: DefaultHealthTimeout,
	},
	// Nothing listens until the database is open and migrated, so any page
	// says as much as another. It has no health endpoint.
	"uptime-kuma": {
		Path:          "/",
		ExpectCodes:   []int{200},
		ContainerPort: "3001",
		BootTimeout:   DefaultBootTimeout,
		HealthTimeout: slowHealthTimeout,
	},
	"pi-hole": pihole,
	// The service name in pi-hole's compose file, so the name in a backup.
	"pihole": pihole,
	// Pings the database once gitea is set up. 1.17 is the first to have it.
	"gitea": {
		Path:          "/api/healthz",
		OldPath:       "/",
		ExpectCodes:   []int{200},
		Body:          `"status":"pass"`,
		ContainerPort: "3000",
		BootTimeout:   DefaultBootTimeout,
		HealthTimeout: slowHealthTimeout,
	},
	// 200 and "Degraded" while it is still migrating its database.
	"jellyfin": {
		Path:          "/health",
		ExpectCodes:   []int{200},
		Body:          "Healthy",
		ContainerPort: "8096",
		BootTimeout:   DefaultBootTimeout,
		HealthTimeout: slowHealthTimeout,
	},
	// What the image's own health check asks for. It needs no token.
	"plex": {
		Path:          "/identity",
		ExpectCodes:   []int{200},
		Body:          "machineIdentifier=",
		ContainerPort: "32400",
		BootTimeout:   DefaultBootTimeout,
		HealthTimeout: slowHealthTimeout,
	},
	// / leads to a page that is there when portainer has locked itself, as it
	// does when nobody makes an administrator in its first five minutes.
	"portainer": {
		Scheme:        "https",
		Path:          "/api/system/status",
		OldPath:       "/api/status",
		ExpectCodes:   []int{200},
		Body:          `"Version":`,
		ContainerPort: "9443",
		BootTimeout:   DefaultBootTimeout,
		HealthTimeout: DefaultHealthTimeout,
	},
	// /api/healthcheck says "up" while the page is an error 500. Homepage
	// answers 400 to a name that is not in HOMEPAGE_ALLOWED_HOSTS, and always
	// allows this one.
	"homepage": {
		Host:          "localhost:3000",
		Path:          "/",
		ExpectCodes:   []int{200},
		ContainerPort: "3000",
		BootTimeout:   DefaultBootTimeout,
		HealthTimeout: slowHealthTimeout,
	},
	// Leads to the setup page or to the login page. Its status endpoint wants
	// a login, and a DNS server that cannot start takes the page with it.
	"adguard-home": {
		Path:          "/",
		ExpectCodes:   []int{200},
		ContainerPort: "3000",
		BootTimeout:   DefaultBootTimeout,
		HealthTimeout: DefaultHealthTimeout,
	},
	"stirling-pdf": {
		Path:          "/api/v1/info/status",
		ExpectCodes:   []int{200},
		Body:          `"status":"UP"`,
		ContainerPort: "8080",
		OwnerEnv:      []string{"PUID", "PGID"},
		BootTimeout:   DefaultBootTimeout,
		HealthTimeout: slowHealthTimeout,
	},
	// 500 when the database cannot be read. Without its key the image stops
	// its setup, and the container keeps running and answers nothing.
	"speedtest-tracker": {
		Path:          "/api/healthcheck",
		ExpectCodes:   []int{200},
		Body:          "is running",
		ContainerPort: "80",
		Env:           []string{"APP_KEY"},
		OwnerEnv:      []string{"PUID", "PGID"},
		BootTimeout:   DefaultBootTimeout,
		HealthTimeout: slowHealthTimeout,
	},
	// Reads the default group from the database, where / is a static page.
	"mealie": {
		Path:          "/api/app/about",
		ExpectCodes:   []int{200},
		Body:          `"version":`,
		ContainerPort: "9000",
		OwnerEnv:      []string{"PUID", "PGID"},
		BootTimeout:   DefaultBootTimeout,
		HealthTimeout: slowHealthTimeout,
	},
}

// pihole serves its pages and answers this with 200 when its DNS server did
// not start, and says so in the answer. One that serves DHCP does not start
// it without NET_ADMIN. Version 5 has no API.
var pihole = HealthCheck{
	Path:          "/api/info/login",
	OldPath:       "/admin",
	ExpectCodes:   []int{200},
	Body:          `"dns":true`,
	ContainerPort: "80",
	CapAdd:        []string{"NET_ADMIN"},
	BootTimeout:   DefaultBootTimeout,
	HealthTimeout: slowHealthTimeout,
}

// healthClient follows redirects, and takes any certificate: the checks are
// for an app on this machine, and portainer signs its own.
var healthClient = &http.Client{
	Timeout: 5 * time.Second,
	Transport: &http.Transport{
		// The container on a port may be another one by the next request.
		DisableKeepAlives: true,
		TLSClientConfig:   &tls.Config{InsecureSkipVerify: true}, // #nosec G402 -- see above.
	},
}

// Ask makes the check once against the app published on hostPort of this
// machine. No error is an app that works. The status is 0 when it did not
// answer. An app that is starting fails too, so ask again until HealthTimeout,
// and not every second: speedtest-tracker answers 429 when asked too often.
func (hc HealthCheck) Ask(hostPort string) (int, error) {
	status, body, err := hc.get(hostPort, hc.Path)
	want := hc.Body
	if err == nil && status == http.StatusNotFound && hc.OldPath != "" {
		status, _, err = hc.get(hostPort, hc.OldPath)
		want = ""
	}
	if err != nil {
		return 0, err
	}
	if !slices.Contains(hc.ExpectCodes, status) {
		return status, fmt.Errorf("HTTP %d on port %s", status, hostPort)
	}
	if !strings.Contains(squeeze(body), squeeze(want)) {
		return status, fmt.Errorf("HTTP %d on port %s, but the answer does not say that the app works", status, hostPort)
	}
	return status, nil
}

func (hc HealthCheck) get(hostPort, path string) (int, string, error) {
	scheme := hc.Scheme
	if scheme == "" {
		scheme = "http"
	}
	req, err := http.NewRequest(http.MethodGet, scheme+"://localhost:"+hostPort+path, nil)
	if err != nil {
		return 0, "", err
	}
	req.Host = hc.Host
	resp, err := healthClient.Do(req)
	if err != nil {
		return 0, "", err
	}
	defer resp.Body.Close()
	// Enough for what the checks look for. A body cut short does not hold it.
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	return resp.StatusCode, string(body), nil
}

func squeeze(s string) string { return strings.Join(strings.Fields(s), "") }
