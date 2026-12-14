package ctlkit

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"filippo.io/age"
)

func TestParseFlags(t *testing.T) {
	fs := NewFlagSet("t")
	yes := fs.Bool("yes", false, "")
	out := fs.String("out", "", "")
	pos, err := ParseFlags(fs, []string{"backup.tar", "--yes", "second", "--out", "x", "--", "--literal"})
	if err != nil {
		t.Fatal(err)
	}
	if !*yes || *out != "x" || strings.Join(pos, ",") != "backup.tar,second,--literal" {
		t.Fatalf("yes=%v out=%q pos=%v", *yes, *out, pos)
	}
	if !Given(fs)["out"] || Given(fs)["missing"] {
		t.Fatalf("Given = %v", Given(fs))
	}

	_, err = ParseFlags(NewFlagSet("t"), []string{"--unknown"})
	if ExitCode(err) != ExitUsage {
		t.Fatalf("unknown flag: exit %d, want %d", ExitCode(err), ExitUsage)
	}
	_, err = ParseFlags(NewFlagSet("t"), []string{"-h"})
	if !errors.Is(err, flag.ErrHelp) || ExitCode(err) != ExitOK {
		t.Fatalf("-h: %v", err)
	}
	if ExitCode(errors.New("x")) != ExitError || ExitCode(ErrProblems) != ExitError {
		t.Fatal("a failure must exit with 1")
	}
}

func TestWriteFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "f")
	if err := os.WriteFile(path, []byte("a"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Same content, wrong mode: the mode must change.
	changed, err := WriteFile(path, []byte("a"), 0o600)
	if err != nil || !changed {
		t.Fatalf("changed=%v err=%v", changed, err)
	}
	if st, _ := os.Stat(path); st.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", st.Mode().Perm())
	}
	if changed, _ := WriteFile(path, []byte("a"), 0o600); changed {
		t.Fatal("second write must report no change")
	}
	if changed, _ := WriteFile(path, []byte("b"), 0o600); !changed {
		t.Fatal("new content must report a change")
	}
	left, _ := filepath.Glob(filepath.Join(filepath.Dir(path), ".*"))
	if len(left) != 0 {
		t.Fatalf("temporary files left: %v", left)
	}
}

func TestLock(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".lock")
	release, err := Lock(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Lock(path); err == nil {
		t.Fatal("second lock must fail")
	}
	release()
	release2, err := Lock(path)
	if err != nil {
		t.Fatalf("lock after release: %v", err)
	}
	release2()
}

// testEnv returns an Env with the environment env and without
// systemd-creds, so a new store keeps its key as a text file.
func testEnv(env map[string]string) *Env {
	e := DefaultEnv()
	e.Getenv = func(k string) string { return env[k] }
	e.Run = func(context.Context, []byte, string, ...string) ([]byte, error) {
		return nil, errors.New("no systemd-creds in this test")
	}
	return e
}

func openTestStore(t *testing.T, env map[string]string, dir string) *Store {
	t.Helper()
	s, err := OpenStore(context.Background(), testEnv(env), User, dir, "examplectl")
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestStore(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "secrets")
	s := openTestStore(t, nil, dir)
	if s.Source() != IdentityPlain || s.SealError == nil {
		t.Fatalf("source %q, seal error %v", s.Source(), s.SealError)
	}
	value := []byte("test-value-" + t.Name())
	if err := s.Set("registry-password", value); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(filepath.Join(dir, "registry-password.age"))
	if bytes.Contains(raw, value) || !bytes.Contains(raw, []byte("BEGIN AGE ENCRYPTED FILE")) {
		t.Fatal("the file is not an age file")
	}
	for _, f := range []string{".", ".identity", "registry-password.age"} {
		st, err := os.Stat(filepath.Join(dir, f))
		if err != nil || st.Mode().Perm()&0o077 != 0 {
			t.Fatalf("%s: mode %v, err %v", f, st.Mode().Perm(), err)
		}
	}

	// A second process reads with the identity from the file.
	s2 := openTestStore(t, nil, dir)
	if got, err := s2.Get("registry-password"); err != nil || !bytes.Equal(got, value) {
		t.Fatalf("Get = %q, %v", got, err)
	}
	if _, err := s2.Get("release-token"); !errors.Is(err, ErrNoSecret) {
		t.Fatalf("missing secret: %v", err)
	}
	if err := s2.Set("../escape", value); ExitCode(err) != ExitUsage {
		t.Fatalf("bad name: %v", err)
	}

	generated, created, err := s2.Ensure("app-key", 32)
	if err != nil || !created || len(generated) != 64 {
		t.Fatalf("Ensure = %d bytes, created %v, %v", len(generated), created, err)
	}
	again, created, _ := s2.Ensure("app-key", 32)
	if created || !bytes.Equal(again, generated) {
		t.Fatal("Ensure must keep a value that exists")
	}

	oldIdentity, _ := os.ReadFile(filepath.Join(dir, ".identity"))
	if n, err := s2.Rekey(context.Background()); err != nil || n != 2 {
		t.Fatalf("Rekey = %d, %v", n, err)
	}
	newIdentity, _ := os.ReadFile(filepath.Join(dir, ".identity"))
	if bytes.Equal(oldIdentity, newIdentity) {
		t.Fatal("Rekey must replace the identity")
	}
	s3 := openTestStore(t, nil, dir)
	if got, err := s3.Get("registry-password"); err != nil || !bytes.Equal(got, value) {
		t.Fatalf("after Rekey: %q, %v", got, err)
	}
	// The old identity must not decrypt the new files.
	os.WriteFile(filepath.Join(dir, ".identity"), oldIdentity, 0o600)
	s4 := openTestStore(t, nil, dir)
	if _, err := s4.Get("registry-password"); err == nil {
		t.Fatal("the old identity still decrypts")
	}

	names, _ := s3.List()
	if strings.Join(names, ",") != "app-key,registry-password" {
		t.Fatalf("List = %v", names)
	}
	if removed, _ := s3.Delete("app-key"); !removed {
		t.Fatal("Delete must report the removal")
	}
}

func TestStoreCredential(t *testing.T) {
	dir := t.TempDir()
	first := openTestStore(t, nil, filepath.Join(dir, "a"))
	first.Set("app-key", []byte("v"))
	cred := filepath.Join(dir, "cred")
	os.Mkdir(cred, 0o700)
	id, _ := os.ReadFile(filepath.Join(dir, "a", ".identity"))
	os.WriteFile(filepath.Join(cred, "examplectl-identity"), id, 0o400)
	os.Remove(filepath.Join(dir, "a", ".identity"))

	s := openTestStore(t, map[string]string{"CREDENTIALS_DIRECTORY": cred}, filepath.Join(dir, "a"))
	if s.Source() != IdentityCredential {
		t.Fatalf("source %q", s.Source())
	}
	if got, err := s.Get("app-key"); err != nil || string(got) != "v" {
		t.Fatalf("Get with the credential: %q, %v", got, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "a", ".identity")); err == nil {
		t.Fatal("the store must not write an identity when a credential gives one")
	}
	if _, err := s.Rekey(context.Background()); err == nil {
		t.Fatal("Rekey must refuse an identity from a credential")
	}
}

func TestRefs(t *testing.T) {
	for ref, ok := range map[string]bool{
		"docker.io/library/postgres:18":               true,
		"registry.cyberdyne.example/a/b:v1.2.3":       true,
		"localhost/example:dev":                       true,
		"registry.cyberdyne.example:5000/b@sha256:aa": true,
		"postgres:18":      false,
		"library/postgres": false,
	} {
		if err := CheckRef(ref); (err == nil) != ok {
			t.Errorf("CheckRef(%q) = %v, want ok=%v", ref, err, ok)
		}
	}
	repo, tag := SplitRef("registry.cyberdyne.example:5000/apps/example:v1.2.3")
	if repo != "registry.cyberdyne.example:5000/apps/example" || tag != "v1.2.3" {
		t.Fatalf("SplitRef = %q, %q", repo, tag)
	}
	if _, tag := SplitRef("registry.cyberdyne.example:5000/apps/example"); tag != "" {
		t.Fatalf("a port is not a tag: %q", tag)
	}
	if got := PinnedRef("r.example/a:approved", "sha256:ab"); got != "r.example/a@sha256:ab" {
		t.Fatalf("PinnedRef = %q", got)
	}
	if got := PinnedRef("r.example/a@sha256:old", "sha256:ab"); got != "r.example/a@sha256:ab" {
		t.Fatalf("PinnedRef of a pinned reference = %q", got)
	}
}

func TestRenderUnits(t *testing.T) {
	fsys := fstest.MapFS{
		"t/b.network.tmpl":   {Data: []byte("[Network]\n")},
		"t/a.container.tmpl": {Data: []byte("Image={{.Image}}\n")},
	}
	units, err := RenderUnits(fsys, "t", map[string]string{"Image": "r.example/a@sha256:ab"})
	if err != nil {
		t.Fatal(err)
	}
	if len(units) != 2 || units[0].Name != "a.container" || units[0].Service() != "a.service" || units[1].Service() != "b-network.service" {
		t.Fatalf("units = %+v", units)
	}
	if _, err := RenderUnits(fsys, "t", map[string]string{}); err == nil {
		t.Fatal("a missing key must be an error")
	}
	fsys["t/a.container.tmpl"] = &fstest.MapFile{Data: []byte("Environment=URL=http://${HOST}\n")}
	if _, err := RenderUnits(fsys, "t", map[string]string{}); err == nil {
		t.Fatal("${...} in a unit must be an error")
	}
}

func TestStatePin(t *testing.T) {
	st := State{Images: map[string]Image{}}
	if !st.Pin("app", "r.example/a:v1.0.0", "sha256:1") {
		t.Fatal("first Pin must report a change")
	}
	if st.Pin("app", "r.example/a:v1.0.0", "sha256:1") {
		t.Fatal("same digest must report no change")
	}
	st.Pin("app", "r.example/a:v1.1.0", "sha256:2")
	want := Image{Ref: "r.example/a:v1.1.0", Digest: "sha256:2", Previous: "sha256:1", PreviousRef: "r.example/a:v1.0.0"}
	if st.Images["app"] != want {
		t.Fatalf("state = %+v", st.Images["app"])
	}
	path := filepath.Join(t.TempDir(), "state.json")
	if err := SaveState(path, st); err != nil {
		t.Fatal(err)
	}
	got, found, err := LoadState(path)
	if err != nil || !found || got.Images["app"] != want {
		t.Fatalf("LoadState = %+v, %v, %v", got, found, err)
	}
}

func TestNewest(t *testing.T) {
	got, err := Newest([]string{"v1.9.0", "v1.10.0", "v1.2.3", "latest", "v2.0.0-rc1", "weekly"})
	if err != nil || got != "v1.10.0" {
		t.Fatalf("Newest = %q, %v", got, err)
	}
	if _, err := Newest([]string{"latest"}); err == nil {
		t.Fatal("no version tag must be an error")
	}
}

// fakeForge serves the tags and the release files of one project in the
// URL layout of GitLab and of GitHub.
func fakeForge(t *testing.T, token string, files map[string]string) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	refs := "001e# service=git-upload-pack\n0000" +
		"003fabc refs/heads/main\x00multi_ack\n" +
		"003dabc refs/tags/v1.0.0\n003dabc refs/tags/v1.1.0\n0040abc refs/tags/v1.1.0^{}\n003dabc refs/tags/weekly\n0000"
	serveRefs := func(w http.ResponseWriter, r *http.Request) {
		if _, pass, _ := r.BasicAuth(); pass != token {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		fmt.Fprint(w, refs)
	}
	mux.HandleFunc("/net/example.git/info/refs", serveRefs)
	mux.HandleFunc("/api/v4/projects/net%2Fexample/packages/generic/example/v1.1.0/{file}", func(w http.ResponseWriter, r *http.Request) {
		body, ok := files[r.PathValue("file")]
		switch {
		case r.Header.Get("Deploy-Token") != token:
			w.WriteHeader(http.StatusUnauthorized)
		case !ok:
			w.WriteHeader(http.StatusNotFound)
		default:
			fmt.Fprint(w, body)
		}
	})
	mux.HandleFunc("/repos/net/example/releases/tags/v1.1.0", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+token {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		fmt.Fprint(w, `{"assets":[`)
		i := 0
		for name := range files {
			if i > 0 {
				fmt.Fprint(w, ",")
			}
			fmt.Fprintf(w, `{"name":%q,"url":"http://%s/asset/%s"}`, name, r.Host, name)
			i++
		}
		fmt.Fprint(w, `]}`)
	})
	mux.HandleFunc("/asset/{file}", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Accept") != "application/octet-stream" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		fmt.Fprint(w, files[r.PathValue("file")])
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func sumLine(name, content string) string {
	sum := sha256.Sum256([]byte(content))
	return hex.EncodeToString(sum[:]) + "  " + name + "\n"
}

func TestSources(t *testing.T) {
	const token = "gldt-test-token"
	binary := "new binary"
	files := map[string]string{"tool-linux-amd64": binary, "SHA256SUMS": sumLine("tool-linux-amd64", binary)}
	srv := fakeForge(t, token, files)
	ctx := context.Background()

	sources := map[string]Source{
		"gitlab": &GitLab{HTTP: srv.Client(), URL: srv.URL, Project: "net/example", Package: "example", User: "gitlab+deploy-token-1", Token: []byte(token)},
		"github": &GitHub{HTTP: srv.Client(), URL: srv.URL, API: srv.URL, Repo: "net/example", Token: []byte(token)},
	}
	for name, src := range sources {
		tags, err := src.Tags(ctx)
		if err != nil {
			t.Fatalf("%s: Tags: %v", name, err)
		}
		if newest, _ := Newest(tags); newest != "v1.1.0" || len(tags) != 3 {
			t.Fatalf("%s: tags %v", name, tags)
		}
		dest := filepath.Join(t.TempDir(), "tool")
		if err := Download(ctx, src, "v1.1.0", "tool-linux-amd64", dest); err != nil {
			t.Fatalf("%s: Download: %v", name, err)
		}
		got, _ := os.ReadFile(dest)
		st, _ := os.Stat(dest)
		if string(got) != binary || st.Mode().Perm() != 0o755 {
			t.Fatalf("%s: file %q, mode %v", name, got, st.Mode().Perm())
		}
	}

	// A wrong token gives an error that does not hold the token.
	bad := &GitLab{HTTP: srv.Client(), URL: srv.URL, Project: "net/example", Package: "example", User: "gitlab+deploy-token-1", Token: []byte("gldt-wrong")}
	if _, err := bad.Tags(ctx); err == nil || strings.Contains(err.Error(), "gldt-wrong") {
		t.Fatalf("wrong token: %v", err)
	}

	// A wrong checksum leaves the destination as it was.
	files["SHA256SUMS"] = sumLine("tool-linux-amd64", "a different binary")
	dest := filepath.Join(t.TempDir(), "tool")
	os.WriteFile(dest, []byte("old"), 0o755)
	err := Download(ctx, sources["gitlab"], "v1.1.0", "tool-linux-amd64", dest)
	if err == nil || !strings.Contains(err.Error(), "Nothing changed") {
		t.Fatalf("wrong checksum: %v", err)
	}
	if got, _ := os.ReadFile(dest); string(got) != "old" {
		t.Fatalf("the destination changed: %q", got)
	}
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(dest), ".*")); len(left) != 0 {
		t.Fatalf("temporary files left: %v", left)
	}
}

func TestSteps(t *testing.T) {
	var progress, out bytes.Buffer
	s := NewSteps(&progress)
	s.Step(Kept, "settings %s", "x")
	s.Step(Note, "n")
	s.Result(&out)
	s.Step(Restarted, "example.service")
	s.Result(&out)
	if out.String() != "result: unchanged\nresult: changed\n" {
		t.Fatalf("results = %q", out.String())
	}
	if !strings.HasPrefix(progress.String(), "kept      settings x\n") {
		t.Fatalf("progress = %q", progress.String())
	}
}

func TestConfirm(t *testing.T) {
	env := testEnv(nil)
	var prompt bytes.Buffer
	env.Err = &prompt
	env.IsTerminal = func() bool { return false }
	if err := Confirm(env, false, "example", "c"); err == nil {
		t.Fatal("no terminal and no --yes must refuse")
	}
	if err := Confirm(env, true, "example", "c"); err != nil {
		t.Fatal(err)
	}
	env.IsTerminal = func() bool { return true }
	env.In = strings.NewReader("wrong\n")
	if err := Confirm(env, false, "example", "c"); err == nil {
		t.Fatal("a wrong token must refuse")
	}
	env.In = strings.NewReader("example\n")
	if err := Confirm(env, false, "example", "c"); err != nil {
		t.Fatal(err)
	}
}

func TestDatabaseArgs(t *testing.T) {
	const pw = "/run/secrets/db-password"
	join := func(args []string) string { return strings.Join(args, " ") }
	cases := []struct {
		db         Database
		dump, load string // The end of the podman arguments
	}{
		{Database{Name: "main", Engine: Postgres, Container: "pg", Database: "example", User: "postgres"},
			"exec -i pg pg_dump --format=custom --no-owner --no-privileges --username postgres --dbname example",
			"exec -i pg pg_restore --clean --if-exists --no-owner --no-privileges --single-transaction --exit-on-error --username postgres --dbname example"},
		{Database{Name: "main", Engine: Postgres, Container: "pg", Database: "example", User: "app", PasswordFile: pw},
			"sh PGPASSWORD " + pw + " pg_dump --format=custom --no-owner --no-privileges --username app --dbname example",
			"sh PGPASSWORD " + pw + " pg_restore --clean --if-exists --no-owner --no-privileges --single-transaction --exit-on-error --username app --dbname example"},
		{Database{Name: "legacy", Engine: MariaDB, Container: "maria", Database: "legacy", User: "root", PasswordFile: pw},
			"sh " + pw + " mariadb-dump --single-transaction --routines --triggers --events --add-drop-database --user root --databases legacy",
			"sh " + pw + " mariadb --user root"},
		{Database{Name: "shop", Engine: MySQL, Container: "mysql", Database: "shop", User: "root", PasswordFile: pw},
			"sh " + pw + " mysqldump --single-transaction --routines --triggers --events --add-drop-database --set-gtid-purged=OFF --no-tablespaces --user root --databases shop",
			"sh " + pw + " mysql --user root"},
		{Database{Name: "events", Engine: MongoDB, Container: "mongo", User: "root", PasswordFile: pw, ReplicaSet: true},
			"sh " + pw + " mongodump --archive --gzip --quiet --username root --authenticationDatabase admin --oplog",
			"sh " + pw + " mongorestore --archive --gzip --quiet --drop --username root --authenticationDatabase admin --oplogReplay"},
		{Database{Name: "events", Engine: MongoDB, Container: "mongo", Database: "events", User: "root"},
			"exec -i mongo mongodump --archive --gzip --quiet --db events",
			"exec -i mongo mongorestore --archive --gzip --quiet --drop --nsInclude events.*"},
	}
	for _, c := range cases {
		if err := c.db.Check(); err != nil {
			t.Errorf("%s: %v", c.db.Engine, err)
		}
		if got := join(c.db.dumpArgs()); !strings.HasSuffix(got, c.dump) {
			t.Errorf("%s dump:\n got %s\nwant %s", c.db.Engine, got, c.dump)
		}
		if got := join(c.db.loadArgs()); !strings.HasSuffix(got, c.load) {
			t.Errorf("%s load:\n got %s\nwant %s", c.db.Engine, got, c.load)
		}
	}

	for _, bad := range []Database{
		{Name: "x", Engine: Postgres, Container: "pg", User: "postgres"},
		{Name: "x", Engine: "oracle", Container: "c", Database: "d", User: "u"},
		{Name: "x", Engine: MySQL, Container: "c", Database: "d; rm -rf /", User: "u"},
		{Name: "x", Engine: MySQL, Container: "c", Database: "d", User: "u", PasswordFile: "$(id)"},
		{Name: "x", Engine: MongoDB, Container: "c", Database: "d", User: "u", ReplicaSet: true},
	} {
		if bad.Check() == nil {
			t.Errorf("Check accepted %+v", bad)
		}
	}

	pg, mongo := Database{Name: "a", Engine: Postgres}, Database{Name: "b", Engine: MongoDB}
	for _, c := range []struct {
		db           Database
		dump, server string
		ok           bool
	}{
		{pg, "17.6", "18.1", true}, {pg, "18.3", "18.1", true}, {pg, "18.1", "17.6", false},
		{mongo, "7.0", "8.0", true}, {mongo, "8.0", "8.0", true}, {mongo, "8.0", "7.0", false}, {mongo, "8.2", "8.0", false},
	} {
		if err := c.db.CanLoad(c.dump, c.server); (err == nil) != c.ok {
			t.Errorf("%s: CanLoad(%s, %s) = %v", c.db.Engine, c.dump, c.server, err)
		}
	}
}

// The three shell scripts must run in a POSIX shell and must not show
// the password in the arguments of the tool.
func TestPasswordScripts(t *testing.T) {
	dir := t.TempDir()
	pw := filepath.Join(dir, "password")
	os.WriteFile(pw, []byte("pass word$1\n"), 0o600)

	out, err := exec.Command("sh", "-c", envScript, "sh", "PGPASSWORD", pw, "sh", "-c", `printf "%s|%s" "$PGPASSWORD" "$*"`, "tool", "a b").Output()
	if err != nil || string(out) != "pass word$1|a b" {
		t.Fatalf("envScript: %q, %v", out, err)
	}

	// The tool prints its arguments and the content of the config file.
	tool := filepath.Join(dir, "tool")
	os.WriteFile(tool, []byte("#!/bin/sh\nfor last; do :; done\nprintf '%s|' \"$1\"\ncat \"$last\"\nprintf '%s' \"$last\" > "+dir+"/path\n"), 0o755)
	out, err = exec.Command("sh", "-c", mongoScript, "sh", pw, tool, "--archive").Output()
	if err != nil || string(out) != "--archive|password: 'pass word$1'\n" {
		t.Fatalf("mongoScript: %q, %v", out, err)
	}
	config, _ := os.ReadFile(filepath.Join(dir, "path"))
	if _, err := os.Stat(string(config)); err == nil {
		t.Fatalf("mongoScript left the config file %s", config)
	}

	// For cnfScript the tool prints its first argument and the option file.
	os.WriteFile(tool, []byte("#!/bin/sh\nf=\"${1#--defaults-extra-file=}\"\nprintf '%s|' \"$2\"\ncat \"$f\"\nprintf '%s' \"$f\" > "+dir+"/path\n"), 0o755)
	out, err = exec.Command("sh", "-c", cnfScript, "sh", pw, tool, "--user").Output()
	if err != nil || string(out) != "--user|[client]\npassword=\"pass word$1\"\n" {
		t.Fatalf("cnfScript: %q, %v", out, err)
	}
	config, _ = os.ReadFile(filepath.Join(dir, "path"))
	if _, err := os.Stat(string(config)); err == nil {
		t.Fatalf("cnfScript left the option file %s", config)
	}
}

func TestArchive(t *testing.T) {
	dir := t.TempDir()
	id, _ := age.GenerateX25519Identity()
	to, err := ParseRecipients([]string{id.Recipient().String()})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ParseRecipients(nil); err == nil {
		t.Fatal("no recipient must be an error")
	}
	dump := filepath.Join(dir, "dump")
	os.WriteFile(dump, bytes.Repeat([]byte("row\n"), 100000), 0o600)
	var a Archive
	a.Add("secrets/app-key", []byte("value"))
	a.AddFile("db/main", dump)
	dest := filepath.Join(dir, "backup.tar.age")
	if err := a.Write(dest, to, Manifest{Service: "example"}); err != nil {
		t.Fatal(err)
	}

	out := filepath.Join(dir, "out")
	m, err := Extract(dest, []age.Identity{id}, out)
	if err != nil || m.Service != "example" || len(m.Entries) != 2 {
		t.Fatalf("Extract = %+v, %v", m, err)
	}
	got, _ := os.ReadFile(filepath.Join(out, "db", "main"))
	want, _ := os.ReadFile(dump)
	if !bytes.Equal(got, want) {
		t.Fatal("the dump is not the same after Extract")
	}

	other, _ := age.GenerateX25519Identity()
	if _, err := Extract(dest, []age.Identity{other}, filepath.Join(dir, "o2")); err == nil {
		t.Fatal("a different key opened the archive")
	}
	raw, _ := os.ReadFile(dest)
	for name, data := range map[string][]byte{"cut": raw[:len(raw)/2], "changed": append(append([]byte{}, raw[:len(raw)-50]...), bytes.Repeat([]byte{0}, 50)...)} {
		bad := filepath.Join(dir, name)
		os.WriteFile(bad, data, 0o600)
		if _, err := Extract(bad, []age.Identity{id}, filepath.Join(dir, "out-"+name)); err == nil {
			t.Fatalf("Extract accepted an archive that is %s", name)
		}
	}
}
