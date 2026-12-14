package examplectl

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"examplectl/internal/ctlkit"
)

// fakeHost is a host with podman, systemd, a registry, and the example
// service. It records each command, so a test can say what a run did.
type fakeHost struct {
	t   *testing.T
	dir string
	env *ctlkit.Env
	out bytes.Buffer // Standard output
	err bytes.Buffer // Standard error

	podmanVersion string
	euid          int
	registry      map[string]string // Reference to digest, on the registry
	labels        map[string]string // Reference to version label
	local         map[string]string // Reference to digest, pulled
	podSecrets    map[string]string // Name to fingerprint label
	active        map[string]bool   // Running services
	running       string            // The image of the running service
	broken        map[string]bool   // Digests whose service does not answer
	db            map[string]string // Container to the data of its database
	dbVersion     map[string]string // Container to the output of --version
	loadFails     map[string]bool   // Containers whose load fails
	noCreds       bool              // systemd-creds does not work
	calls         []string          // "name arg arg ..."
	stdin         []string          // The standard input of each call
	streams       []string
	now           time.Time
}

const (
	refApproved = "registry.cyberdyne.example/approved/example:approved"
	digest1     = "sha256:1111111111111111111111111111111111111111111111111111111111111111"
	digest2     = "sha256:2222222222222222222222222222222222222222222222222222222222222222"
)

func newHost(t *testing.T) *fakeHost {
	t.Helper()
	h := &fakeHost{
		t: t, dir: t.TempDir(), podmanVersion: "5.4.0", euid: 1000,
		registry: map[string]string{refApproved: digest1}, labels: map[string]string{},
		local: map[string]string{}, podSecrets: map[string]string{},
		active: map[string]bool{}, broken: map[string]bool{},
		db: map[string]string{}, dbVersion: map[string]string{}, loadFails: map[string]bool{},
		now: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !h.active["example.service"] || h.broken[h.running] {
			w.WriteHeader(http.StatusServiceUnavailable)
		}
	}))
	t.Cleanup(srv.Close)
	environ := map[string]string{
		"EXAMPLECTL_CONFIG_DIR": filepath.Join(h.dir, "config"),
		"XDG_CONFIG_HOME":       filepath.Join(h.dir, "xdg"),
		"USER":                  "alice",
		"TEST_LISTEN":           strings.TrimPrefix(srv.URL, "http://"),
	}
	h.env = &ctlkit.Env{
		In: strings.NewReader(""), Out: &h.out, Err: &h.err,
		Run:  h.run,
		Pipe: h.pipe,
		Stream: func(_ context.Context, name string, args ...string) error {
			h.streams = append(h.streams, name+" "+strings.Join(args, " "))
			return nil
		},
		Now:        func() time.Time { return h.now },
		Sleep:      func(d time.Duration) { h.now = h.now.Add(d) },
		Euid:       func() int { return h.euid },
		Getenv:     func(k string) string { return environ[k] },
		HomeDir:    func() (string, error) { return h.dir, nil },
		Executable: func() (string, error) { return filepath.Join(h.dir, "bin", Prog), nil },
		IsTerminal: func() bool { return false },
		HTTP:       srv.Client(),
	}
	return h
}

func (h *fakeHost) listen() string { return h.env.Getenv("TEST_LISTEN") }

var imageLine = regexp.MustCompile(`(?m)^Image=.*@(sha256:[0-9a-f]+)$`)

func (h *fakeHost) run(_ context.Context, stdin []byte, name string, args ...string) ([]byte, error) {
	line := name + " " + strings.Join(args, " ")
	h.calls = append(h.calls, line)
	h.stdin = append(h.stdin, string(stdin))
	has := func(prefix string) bool { return strings.HasPrefix(line, prefix) }
	last := args[len(args)-1]
	switch {
	case has("systemd-creds --user encrypt"):
		if h.noCreds {
			return nil, fmt.Errorf("exit status 1: no TPM and no host key")
		}
		return nil, os.WriteFile(last, sealBytes(stdin), 0o600)
	case has("systemd-creds --user decrypt"):
		data, err := os.ReadFile(args[len(args)-2])
		return sealBytes(data), err
	case has("podman exec"):
		return []byte(h.dbVersion[args[1]] + "\n"), nil
	case has("podman version"):
		return []byte(h.podmanVersion + "\n"), nil
	case has("podman login"):
		return nil, nil
	case has("podman pull"):
		// A registry keeps the image of a digest after the tag moves.
		if _, d, pinned := strings.Cut(last, "@"); pinned {
			h.local[last] = d
			return nil, nil
		}
		d, ok := h.registry[last]
		if !ok {
			return nil, fmt.Errorf("exit status 125: manifest unknown")
		}
		h.local[last] = d
		return nil, nil
	case has("podman image inspect --format {{.Digest}}"):
		return []byte(h.local[last] + "\n"), nil
	case has("podman image inspect"):
		return []byte(h.labels[last] + "\n"), nil
	case has("podman secret inspect"):
		label, ok := h.podSecrets[last]
		if !ok {
			return nil, fmt.Errorf("exit status 125: no secret")
		}
		return []byte(label + "\n"), nil
	case has("podman secret create"):
		for i, a := range args {
			if a == "--label" {
				h.podSecrets[args[len(args)-2]] = strings.TrimPrefix(args[i+1], "ctl-sha256=")
			}
		}
		return nil, nil
	case has("podman secret exists"):
		if _, ok := h.podSecrets[last]; !ok {
			return nil, fmt.Errorf("exit status 1")
		}
		return nil, nil
	case has("podman volume exists"), has("podman network exists"):
		return nil, nil
	case has("podman secret rm"), has("podman volume rm"), has("podman network rm"):
		delete(h.podSecrets, last)
		return nil, nil
	case has("loginctl show-user alice"):
		return []byte("Linger=yes\n"), nil
	case has("systemctl --user show"), has("systemctl --user daemon-reload"), has("systemctl --user reset-failed"):
		return nil, nil
	case has("systemctl --user is-active"):
		if h.active[last] {
			return []byte("active\n"), nil
		}
		return []byte("inactive\n"), fmt.Errorf("exit status 3")
	case has("systemctl --user start"), has("systemctl --user restart"):
		unit, err := os.ReadFile(filepath.Join(h.dir, "xdg", "containers", "systemd", "example.container"))
		if err != nil {
			return nil, err
		}
		h.running = imageLine.FindStringSubmatch(string(unit))[1]
		h.active[last] = true
		return nil, nil
	case has("systemctl --user stop"):
		h.active[last] = false
		return nil, nil
	}
	h.t.Fatalf("command not expected: %s", line)
	return nil, nil
}

// sealBytes stands for the encryption of systemd-creds: it changes each
// byte, so that the file does not hold the text of the key.
func sealBytes(data []byte) []byte {
	out := make([]byte, len(data))
	for i, b := range data {
		out[i] = b ^ 0x5a
	}
	return out
}

// pipe is the dump and the load of a database: "podman exec -i
// CONTAINER ...". A dump writes the data of the container. A load
// replaces it.
func (h *fakeHost) pipe(_ context.Context, stdin io.Reader, stdout io.Writer, name string, args ...string) error {
	line := name + " " + strings.Join(args, " ")
	h.calls = append(h.calls, line)
	container := args[2]
	if stdin == nil {
		_, err := io.WriteString(stdout, h.db[container])
		return err
	}
	data, err := io.ReadAll(stdin)
	if err != nil {
		return err
	}
	if h.loadFails[container] {
		return fmt.Errorf("exit status 1: load failed")
	}
	h.db[container] = string(data)
	return nil
}

// ctl runs one command and returns the exit status. It clears the
// record of the commands and of the output first.
func (h *fakeHost) ctl(stdin string, args ...string) int {
	h.calls, h.stdin, h.streams = nil, nil, nil
	h.out.Reset()
	h.err.Reset()
	h.env.In = strings.NewReader(stdin)
	return Main(args, h.env)
}

// must runs one command and fails the test if the exit status is not want.
func (h *fakeHost) must(want int, stdin string, args ...string) {
	h.t.Helper()
	if got := h.ctl(stdin, args...); got != want {
		h.t.Fatalf("%s %s: exit %d, want %d\nstdout: %s\nstderr: %s", Prog, strings.Join(args, " "), got, want, &h.out, &h.err)
	}
}

func (h *fakeHost) called(prefix string) bool {
	for _, c := range h.calls {
		if strings.HasPrefix(c, prefix) {
			return true
		}
	}
	return false
}

func (h *fakeHost) state() ctlkit.Image {
	st, _, err := ctlkit.LoadState(filepath.Join(h.dir, "config", "state", "state.json"))
	if err != nil {
		h.t.Fatal(err)
	}
	return st.Images["app"]
}

// secret returns the value of a secret in the store.
func (h *fakeHost) secret(name string) string {
	h.t.Helper()
	store, err := ctlkit.OpenStore(context.Background(), h.env, scope, filepath.Join(h.dir, "config", "secrets"), Prog)
	if err != nil {
		h.t.Fatal(err)
	}
	value, err := store.Get(name)
	if err != nil {
		h.t.Fatal(err)
	}
	return string(value)
}

func (h *fakeHost) init(extra ...string) {
	h.t.Helper()
	h.must(0, "", append([]string{"init", "--listen", h.listen()}, extra...)...)
}

func TestInitTwice(t *testing.T) {
	h := newHost(t)
	const password = "registry-test-password"
	h.must(0, password+"\n", "init", "--listen", h.listen(),
		"--registry", "registry.cyberdyne.example", "--registry-user", "robot$example", "--registry-password-stdin")
	if !strings.HasSuffix(h.out.String(), "result: changed\n") {
		t.Fatalf("first run: %q", h.out.String())
	}
	if !h.active["example.service"] || h.running != digest1 {
		t.Fatalf("service active=%v image=%s", h.active["example.service"], h.running)
	}

	// No secret is in an argument, in the output, or in a file as text.
	appKey := h.secret("app-key")
	if _, err := os.Stat(filepath.Join(h.dir, "config", "secrets", ".identity")); err == nil {
		t.Fatal("the key of the store is a text file, although systemd-creds works")
	}
	everything := strings.Join(h.calls, "\n") + h.out.String() + h.err.String()
	filepath.WalkDir(h.dir, func(path string, d os.DirEntry, _ error) error {
		if d.Type().IsRegular() {
			data, _ := os.ReadFile(path)
			everything += string(data)
		}
		return nil
	})
	for _, secret := range []string{password, appKey} {
		if strings.Contains(everything, secret) {
			t.Fatalf("a secret is in an argument, in the output, or in a file")
		}
	}
	if !strings.Contains(strings.Join(h.stdin, "\n"), password) {
		t.Fatal("the registry password did not go to podman login on standard input")
	}

	unit, _ := os.ReadFile(filepath.Join(h.dir, "xdg", "containers", "systemd", "example.container"))
	want := "Image=registry.cyberdyne.example/approved/example@" + digest1 + "\n"
	if !strings.Contains(string(unit), want) {
		t.Fatalf("the unit does not pin the image:\n%s", unit)
	}

	// The registry moves the tag. A second init must not follow it.
	h.registry[refApproved] = digest2
	h.must(0, "", "init")
	if !strings.HasSuffix(h.out.String(), "result: unchanged\n") {
		t.Fatalf("second run: %q\n%s", h.out.String(), h.err.String())
	}
	for _, prefix := range []string{"podman pull", "podman login", "podman secret create",
		"systemctl --user start", "systemctl --user restart", "systemctl --user daemon-reload"} {
		if h.called(prefix) {
			t.Errorf("second run called: %s", prefix)
		}
	}

	// An image that the registry does not have changes nothing.
	settings := filepath.Join(h.dir, "config", "examplectl.yaml")
	before, _ := os.ReadFile(settings)
	h.must(1, "", "init", "--image", "registry.cyberdyne.example/approved/example:missing")
	if after, _ := os.ReadFile(settings); !bytes.Equal(before, after) || !strings.Contains(h.err.String(), "Nothing changed") {
		t.Fatalf("a failed pull changed the settings\n%s", h.err.String())
	}

	// A changed setting restarts the service with the new image.
	const next = "registry.cyberdyne.example/approved/example:next"
	h.registry[next] = digest2
	h.must(0, "", "init", "--image", next)
	if h.running != digest2 || !h.called("systemctl --user restart example.service") {
		t.Fatalf("running %s, calls %v", h.running, h.calls)
	}
}

func TestInitFailures(t *testing.T) {
	h := newHost(t)
	h.podmanVersion = "4.3.1"
	h.must(1, "", "init", "--listen", h.listen())
	if !strings.Contains(h.err.String(), "Nothing changed") || !strings.Contains(h.err.String(), "FAIL  podman") {
		t.Fatalf("stderr: %s", h.err.String())
	}
	if _, err := os.Stat(filepath.Join(h.dir, "config", "examplectl.yaml")); err == nil {
		t.Fatal("init wrote settings on a host that is not ready")
	}

	h = newHost(t)
	h.euid = 0
	h.must(1, "", "init", "--listen", h.listen())
	if !strings.Contains(h.err.String(), "do not run as root") {
		t.Fatalf("stderr: %s", h.err.String())
	}

	h = newHost(t)
	h.must(2, "", "init", "--image", "example:latest")
	h.must(2, "", "init", "extra")
	h.must(2, "", "init", "--registry-user", "robot")

	// A registry user without a stored password names the command.
	h.must(1, "", "init", "--listen", h.listen(), "--registry", "registry.cyberdyne.example", "--registry-user", "robot")
	if !strings.Contains(h.err.String(), "examplectl secret set registry-password") {
		t.Fatalf("stderr: %s", h.err.String())
	}
}

func TestUpdateAndRollback(t *testing.T) {
	h := newHost(t)
	h.init()

	h.must(0, "", "update")
	if !strings.HasSuffix(h.out.String(), "result: unchanged\n") || h.called("systemctl --user restart") {
		t.Fatalf("update without a new image: %q", h.out.String())
	}

	h.registry[refApproved] = digest2
	h.must(0, "", "update")
	if h.running != digest2 || !strings.HasSuffix(h.out.String(), "result: changed\n") {
		t.Fatalf("running %s, out %q", h.running, h.out.String())
	}
	if got := h.state(); got.Digest != digest2 || got.Previous != digest1 {
		t.Fatalf("state = %+v", got)
	}

	h.must(0, "", "rollback")
	if h.running != digest1 {
		t.Fatalf("after rollback: running %s", h.running)
	}
	if got := h.state(); got.Digest != digest1 || got.Previous != digest2 {
		t.Fatalf("state after rollback = %+v", got)
	}
}

func TestUpdateRollsBackBrokenImage(t *testing.T) {
	h := newHost(t)
	h.init()
	h.registry[refApproved] = digest2
	h.broken[digest2] = true
	h.must(1, "", "update")
	if !strings.Contains(h.err.String(), "The service runs the image from before") {
		t.Fatalf("stderr: %s", h.err.String())
	}
	if h.running != digest1 {
		t.Fatalf("running %s after a failed update", h.running)
	}
	if got := h.state(); got.Digest != digest1 || got.Previous != "" {
		t.Fatalf("state = %+v", got)
	}
	h.must(0, "", "status")
	h.must(1, "", "rollback")
}

func TestUpdateFromRelease(t *testing.T) {
	const token = "gldt-test-token"
	binary := "binary v1.1.0"
	sum := sha256.Sum256([]byte(binary))
	asset := ctlkit.BinaryName(Prog)
	files := map[string]string{asset: binary, "SHA256SUMS": hex.EncodeToString(sum[:]) + "  " + asset + "\n"}
	forge := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/net/example.git/info/refs":
			fmt.Fprint(w, "003dabc refs/tags/v1.0.0\n003dabc refs/tags/v1.1.0\n0000")
		case r.Header.Get("Deploy-Token") != token:
			w.WriteHeader(http.StatusUnauthorized)
		default:
			fmt.Fprint(w, files[filepath.Base(r.URL.Path)])
		}
	}))
	defer forge.Close()

	h := newHost(t)
	const repo = "registry.cyberdyne.example/apps/example"
	h.registry = map[string]string{repo + ":v1.0.0": digest1, repo + ":v1.1.0": digest2}
	h.labels = map[string]string{repo + ":v1.1.0": "1.1.0"}
	exe := filepath.Join(h.dir, "bin", Prog)
	os.MkdirAll(filepath.Dir(exe), 0o755)
	os.WriteFile(exe, []byte("binary v1.0.0"), 0o755)
	defer func(v string) { Version = v }(Version)
	Version = "v1.0.0"

	h.init("--image", repo+":v1.0.0", "--release-forge", "gitlab", "--release-url", forge.URL,
		"--release-project", "net/example", "--release-user", "gitlab+deploy-token-7")
	h.must(1, "", "update", "--check")
	h.must(0, token+"\n", "secret", "set", "release-token")

	h.must(0, "", "update", "--check")
	if !strings.Contains(h.out.String(), "available  v1.1.0") || h.called("podman pull") {
		t.Fatalf("--check: %q", h.out.String())
	}

	// The old binary replaces itself and gives the work to the new one.
	h.must(0, "", "update")
	if got, _ := os.ReadFile(exe); string(got) != binary {
		t.Fatalf("binary = %q", got)
	}
	if got, _ := os.ReadFile(exe + ".prev"); string(got) != "binary v1.0.0" {
		t.Fatalf("kept binary = %q", got)
	}
	if len(h.streams) != 1 || !strings.HasSuffix(h.streams[0], "update --version v1.1.0 --handoff") {
		t.Fatalf("handoff = %v", h.streams)
	}
	if h.called("podman pull") || h.running != digest1 {
		t.Fatal("the old binary changed the image")
	}

	// The new binary changes the image.
	Version = "v1.1.0"
	h.must(0, "", "update", "--version", "v1.1.0", "--handoff")
	if h.running != digest2 || h.state().Ref != repo+":v1.1.0" {
		t.Fatalf("running %s, state %+v", h.running, h.state())
	}
	if !strings.HasSuffix(h.out.String(), "result: changed\n") {
		t.Fatalf("out = %q", h.out.String())
	}

	// An image whose label is not the release must not start.
	h.registry[repo+":v1.2.0"] = digest1
	h.labels[repo+":v1.2.0"] = "1.1.9"
	h.must(1, "", "update", "--version", "v1.2.0", "--no-self")
	if !strings.Contains(h.err.String(), "Nothing changed") || h.running != digest2 {
		t.Fatalf("stderr: %s", h.err.String())
	}
	h.must(2, "", "update", "--version", "1.2")
}

func TestStatusAndService(t *testing.T) {
	h := newHost(t)
	h.must(1, "", "status")
	if !strings.Contains(h.out.String(), "fix: examplectl init") {
		t.Fatalf("status: %s", h.out.String())
	}
	h.must(1, "", "up")

	h.init()
	h.must(0, "", "status", "--json")
	var report struct {
		OK     bool
		Checks []ctlkit.Check
	}
	if err := json.Unmarshal(h.out.Bytes(), &report); err != nil || !report.OK || len(report.Checks) != 4 {
		t.Fatalf("status --json: %v\n%s", err, h.out.String())
	}
	h.must(0, "", "doctor")

	h.must(0, "", "down")
	h.must(0, "", "down")
	h.must(1, "", "status")
	if !strings.Contains(h.out.String(), "FAIL  service") {
		t.Fatalf("status after down: %s", h.out.String())
	}
	h.must(0, "", "up")
	h.must(0, "", "restart")
	if !h.called("systemctl --user restart example.service") {
		t.Fatal("restart did not restart")
	}
	h.must(0, "", "logs", "-n", "5")
	if len(h.streams) != 1 || h.streams[0] != "journalctl --user -u example.service -n 5 --no-pager" {
		t.Fatalf("logs = %v", h.streams)
	}

	// A unit that someone changed by hand is a warning of doctor.
	unit := filepath.Join(h.dir, "xdg", "containers", "systemd", "example.container")
	os.WriteFile(unit, []byte("[Container]\nImage=x@"+digest1+"\n"), 0o644)
	h.must(0, "", "doctor")
	if !strings.Contains(h.out.String(), "WARN  units") {
		t.Fatalf("doctor: %s", h.out.String())
	}
}

func TestSecretCommand(t *testing.T) {
	h := newHost(t)
	h.must(2, "", "secret")
	h.must(2, "", "secret", "set")
	h.must(2, "value\n", "secret", "set", "not-a-secret")
	h.must(2, "", "secret", "set", "release-token")
	h.must(0, "token-value\n", "secret", "set", "release-token")
	h.must(0, "", "secret", "list")
	if strings.Contains(h.out.String(), "token-value") || !regexp.MustCompile(`release-token\s+set`).MatchString(h.out.String()) {
		t.Fatalf("list: %s", h.out.String())
	}
	h.must(0, "", "secret", "rekey")
	h.must(0, "", "secret", "delete", "release-token")
	h.must(0, "", "secret", "list")
	if !regexp.MustCompile(`release-token\s+not set`).MatchString(h.out.String()) {
		t.Fatalf("list after delete: %s", h.out.String())
	}

	// A new value of a secret that the container reads restarts it.
	h.init()
	h.must(0, "a-new-app-key\n", "secret", "set", "app-key")
	h.must(0, "", "init")
	if !h.called("podman secret create") || !h.called("systemctl --user restart example.service") {
		t.Fatalf("calls: %v", h.calls)
	}
}

func TestUninstall(t *testing.T) {
	h := newHost(t)
	h.init()
	h.must(1, "", "uninstall", "--purge")
	if !h.active["example.service"] {
		t.Fatal("a refused purge stopped the service")
	}
	h.must(0, "", "uninstall")
	if h.active["example.service"] {
		t.Fatal("the service still runs")
	}
	if _, err := os.Stat(filepath.Join(h.dir, "config", "examplectl.yaml")); err != nil {
		t.Fatal("uninstall without --purge removed the settings")
	}
	h.must(0, "", "uninstall", "--yes", "--purge")
	if _, err := os.Stat(filepath.Join(h.dir, "config")); err == nil {
		t.Fatal("--purge kept the config directory")
	}
	if len(h.podSecrets) != 0 {
		t.Fatalf("podman secrets left: %v", h.podSecrets)
	}
}

func TestUsage(t *testing.T) {
	h := newHost(t)
	h.must(2, "")
	h.must(2, "", "bogus")
	h.must(0, "", "help")
	if !strings.HasPrefix(h.out.String(), "examplectl - ") {
		t.Fatalf("help: %s", h.out.String())
	}
	h.must(0, "", "status", "--help")
	h.must(0, "", "version")
	if h.out.String() != Version+"\n" {
		t.Fatalf("version: %q", h.out.String())
	}
}

// withData gives the example service four databases, one for each
// engine, one config file, and one secret that belongs to the host. It
// puts the lists of the package back at the end of the test.
func withData(t *testing.T, h *fakeHost) {
	t.Helper()
	oldDB, oldFiles, oldSecrets := databases, configFiles, secrets
	t.Cleanup(func() { databases, configFiles, secrets = oldDB, oldFiles, oldSecrets })
	databases = []ctlkit.Database{
		{Name: "main", Engine: ctlkit.Postgres, Container: "example-postgres", Database: "example", User: "postgres"},
		{Name: "legacy", Engine: ctlkit.MariaDB, Container: "example-mariadb", Database: "legacy", User: "root", PasswordFile: "/run/secrets/db-password"},
		{Name: "shop", Engine: ctlkit.MySQL, Container: "example-mysql", Database: "shop", User: "root", PasswordFile: "/run/secrets/db-password"},
		{Name: "events", Engine: ctlkit.MongoDB, Container: "example-mongo", User: "root", PasswordFile: "/run/secrets/db-password", ReplicaSet: true},
	}
	configFiles = []string{"app/config.json"}
	secrets = append(slices.Clone(secrets), secretSpec{Name: "db-password", Help: "password of the database servers", Generated: 24, HostBound: true})
	h.dbVersion = map[string]string{
		"example-postgres": "postgres (PostgreSQL) 18.1",
		"example-mariadb":  "mariadbd  Ver 11.4.4-MariaDB-ubu2404 for debian-linux-gnu",
		"example-mysql":    "/usr/sbin/mysqld  Ver 8.4.3 for Linux on x86_64",
		"example-mongo":    "db version v8.0.4\nBuild Info: {}",
	}
	for c := range h.dbVersion {
		h.db[c] = "data of " + c + ", first state"
	}
}

func TestBackupRestore(t *testing.T) {
	h := newHost(t)
	withData(t, h)
	h.init()
	config := filepath.Join(h.dir, "config", "app", "config.json")
	os.MkdirAll(filepath.Dir(config), 0o700)
	os.WriteFile(config, []byte(`{"state":"first"}`), 0o600)
	archive := filepath.Join(h.dir, "backup.tar.age")
	key := filepath.Join(h.dir, "offline", "backup.key")
	os.MkdirAll(filepath.Dir(key), 0o700)

	// Without a backup key, backup names the command that makes one.
	h.must(1, "", "backup", "--out", archive)
	if !strings.Contains(h.err.String(), "examplectl backup keygen") {
		t.Fatalf("stderr: %s", h.err.String())
	}
	h.must(2, "", "backup", "keygen")
	h.must(0, "", "backup", "keygen", "--out", key)
	h.must(1, "", "backup", "keygen", "--out", key)

	h.must(0, "", "backup", "--out", archive)
	appKey, dbPassword := h.secret("app-key"), h.secret("db-password")
	raw, _ := os.ReadFile(archive)
	for _, text := range []string{appKey, dbPassword, "first state", `"state"`, "manifest.json"} {
		if bytes.Contains(raw, []byte(text)) {
			t.Fatalf("the archive holds %q as text", text)
		}
	}
	if st, _ := os.Stat(archive); st.Mode().Perm() != 0o600 {
		t.Fatalf("archive mode %v", st.Mode().Perm())
	}
	// No password is an argument on the host: only the path of its file.
	for _, c := range h.calls {
		if strings.Contains(c, dbPassword) {
			t.Fatalf("a password is an argument: %s", c)
		}
	}
	if left, _ := filepath.Glob(filepath.Join(h.dir, "config", "state", ".spool-*")); len(left) != 0 {
		t.Fatalf("dump files left: %v", left)
	}

	// Change all that the backup has.
	for c := range h.db {
		h.db[c] = "data of " + c + ", second state"
	}
	os.WriteFile(config, []byte(`{"state":"second"}`), 0o600)
	h.must(0, "replaced-app-key\n", "secret", "set", "app-key")
	h.must(0, "replaced-db-password\n", "secret", "set", "db-password")

	// --check and a refused confirmation change nothing.
	h.must(0, "", "restore", archive, "--identity-file", key, "--check")
	h.must(1, "", "restore", archive, "--identity-file", key)
	h.must(2, "", "restore", archive)
	if !strings.Contains(h.db["example-mongo"], "second state") || !h.active["example.service"] {
		t.Fatal("a restore that did not run changed the host")
	}

	h.must(0, "", "restore", "--yes", archive, "--identity-file", key)
	for c, data := range h.db {
		if data != "data of "+c+", first state" {
			t.Errorf("database in %s: %q", c, data)
		}
	}
	if got, _ := os.ReadFile(config); string(got) != `{"state":"first"}` {
		t.Errorf("config file: %s", got)
	}
	if got := h.secret("app-key"); got != appKey {
		t.Error("the secret app-key is not the value of the backup")
	}
	if got := h.secret("db-password"); got != "replaced-db-password" {
		t.Error("restore loaded a secret that belongs to the host")
	}
	if !h.active["example.service"] || !strings.HasSuffix(h.out.String(), "result: changed\n") {
		t.Fatalf("service active=%v, out %q", h.active["example.service"], h.out.String())
	}
	before, _ := filepath.Glob(filepath.Join(h.dir, "config", "state", "backups", "pre-restore-*.tar.age"))
	if len(before) != 1 {
		t.Fatalf("backups from before the restore: %v", before)
	}

	// The backup from before the restore loads too, and has the second state.
	h.now = h.now.Add(time.Minute)
	h.must(0, "", "restore", before[0], "--identity-file", key, "--yes")
	if !strings.Contains(h.db["example-mysql"], "second state") {
		t.Fatalf("database after the second restore: %q", h.db["example-mysql"])
	}
}

func TestRestoreRefuses(t *testing.T) {
	h := newHost(t)
	withData(t, h)
	h.init()
	os.MkdirAll(filepath.Join(h.dir, "config", "app"), 0o700)
	os.WriteFile(filepath.Join(h.dir, "config", "app", "config.json"), []byte("{}"), 0o600)
	archive, key := filepath.Join(h.dir, "backup.tar.age"), filepath.Join(h.dir, "backup.key")
	h.must(0, "", "backup", "keygen", "--out", key)
	h.must(0, "", "backup", "--out", archive)
	state := func() string { return fmt.Sprint(h.db, h.active) }
	want := state()
	refused := func(why string, args ...string) {
		t.Helper()
		h.must(1, "", args...)
		if !strings.Contains(h.err.String(), "Nothing changed") || state() != want {
			t.Fatalf("%s: stderr %s", why, h.err.String())
		}
	}

	// A key that does not open the archive.
	other := filepath.Join(h.dir, "other.key")
	otherHost := newHost(t)
	otherHost.must(0, "", "backup", "keygen", "--out", other)
	refused("wrong key", "restore", archive, "--identity-file", other, "--yes")

	// A key file that other users can read.
	os.Chmod(key, 0o644)
	h.must(1, "", "restore", archive, "--identity-file", key, "--yes")
	if !strings.Contains(h.err.String(), "chmod 600") {
		t.Fatalf("stderr: %s", h.err.String())
	}
	os.Chmod(key, 0o600)

	// An archive that is cut.
	raw, _ := os.ReadFile(archive)
	cut := filepath.Join(h.dir, "cut.tar.age")
	os.WriteFile(cut, raw[:len(raw)-200], 0o600)
	refused("cut archive", "restore", cut, "--identity-file", key, "--yes")

	// A server that is older than the server of the dump.
	h.dbVersion["example-mongo"] = "db version v7.0.14"
	refused("older server", "restore", archive, "--identity-file", key, "--yes")
	if !strings.Contains(h.err.String(), "mongodb 8.0, and the server is the older 7.0") {
		t.Fatalf("stderr: %s", h.err.String())
	}
	h.dbVersion["example-mongo"] = "db version v8.0.4"

	// A load that fails names the backup from before.
	h.loadFails["example-mariadb"] = true
	h.must(1, "", "restore", archive, "--identity-file", key, "--yes")
	if !strings.Contains(h.err.String(), "possibly has a part of the new data") || !strings.Contains(h.err.String(), "pre-restore-") {
		t.Fatalf("stderr: %s", h.err.String())
	}
}

func TestUpdateMakesBackup(t *testing.T) {
	h := newHost(t)
	withData(t, h)
	h.init()
	os.MkdirAll(filepath.Join(h.dir, "config", "app"), 0o700)
	os.WriteFile(filepath.Join(h.dir, "config", "app", "config.json"), []byte("{}"), 0o600)
	h.must(0, "", "backup", "keygen", "--out", filepath.Join(h.dir, "backup.key"))
	pattern := filepath.Join(h.dir, "config", "state", "backups", "pre-update-*.tar.age")

	h.must(0, "", "update")
	if got, _ := filepath.Glob(pattern); len(got) != 0 {
		t.Fatalf("an update without a new image made a backup: %v", got)
	}
	// Five updates keep the newest three backups.
	for i := range 5 {
		h.now = h.now.Add(time.Hour)
		h.registry[refApproved] = fmt.Sprintf("sha256:%064d", i)
		h.must(0, "", "update")
	}
	got, _ := filepath.Glob(pattern)
	if len(got) != 3 || !strings.Contains(got[2], h.now.Format("20060102T15")) {
		t.Fatalf("backups: %v", got)
	}
}

func TestStoreKeyFallback(t *testing.T) {
	h := newHost(t)
	h.noCreds = true
	h.init()
	if !strings.Contains(h.err.String(), "warn      the key of the secret store is a text file") {
		t.Fatalf("stderr: %s", h.err.String())
	}
	h.must(0, "", "doctor")
	if !strings.Contains(h.out.String(), "WARN  secret key") || !strings.Contains(h.out.String(), "fix: examplectl secret rekey") {
		t.Fatalf("doctor: %s", h.out.String())
	}
	appKey := h.secret("app-key")

	// When systemd-creds works, rekey encrypts the new key with it.
	h.noCreds = false
	h.must(0, "", "secret", "rekey")
	secrets := filepath.Join(h.dir, "config", "secrets")
	if _, err := os.Stat(filepath.Join(secrets, ".identity")); err == nil {
		t.Fatal("rekey left the text file")
	}
	if _, err := os.Stat(filepath.Join(secrets, "identity.cred")); err != nil {
		t.Fatal(err)
	}
	if h.secret("app-key") != appKey {
		t.Fatal("rekey lost a secret")
	}
	h.must(0, "", "doctor")
	if !strings.Contains(h.out.String(), "OK    secret key") {
		t.Fatalf("doctor: %s", h.out.String())
	}
}
