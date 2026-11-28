package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/scuq/ai-skills/internal/install"
)

// fakeGitHub serves one release with a bundle of files and a SHA256SUMS asset.
func fakeGitHub(t *testing.T, tag string, files map[string]string, damage bool) *httptest.Server {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, content := range files {
		tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(content)), Typeflag: tar.TypeReg})
		tw.Write([]byte(content))
	}
	tw.Close()
	gz.Close()
	bundle := buf.Bytes()
	sum := sha256.Sum256(bundle)
	if damage {
		sum[0] ^= 0xff
	}
	sums := fmt.Sprintf("%s  %s\n", hex.EncodeToString(sum[:]), install.BundleName)

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/o/r/releases/latest", "/repos/o/r/releases/tags/" + tag:
			fmt.Fprintf(w, `{"tag_name":%q,"assets":[{"name":%q,"browser_download_url":"%s/dl/bundle"},{"name":"SHA256SUMS","browser_download_url":"%s/dl/sums"}]}`,
				tag, install.BundleName, srv.URL, srv.URL)
		case "/dl/bundle":
			w.Write(bundle)
		case "/dl/sums":
			fmt.Fprint(w, sums)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func runCmd(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := run(context.Background(), args, &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestUpdateFlow(t *testing.T) {
	claude := t.TempDir()
	os.MkdirAll(filepath.Join(claude, "skills/mine"), 0o755)
	os.WriteFile(filepath.Join(claude, "skills/mine/SKILL.md"), []byte("mine"), 0o644)
	os.MkdirAll(filepath.Join(claude, "agents"), 0o755)
	os.WriteFile(filepath.Join(claude, "agents/alpha.md"), []byte("agent"), 0o644)

	v1 := fakeGitHub(t, "v0.1.0", map[string]string{
		"VERSION":                  "0.1.0\n",
		"skills/alpha/SKILL.md":    "alpha 1",
		"skills/alpha/ref/x.txt":   "x",
		"skills/beta/SKILL.md":     "beta",
		"agents/alpha.md":          "agent",
		"skills/alpha/ref/y/z.txt": "z",
	}, false)
	common := []string{"--claude-dir", claude, "--repo", "o/r", "--api-url", v1.URL}

	code, out, errOut := runCmd(t, append([]string{"update"}, common...)...)
	if code != 0 {
		t.Fatalf("update v0.1.0: exit %d\n%s%s", code, out, errOut)
	}
	for _, want := range []string{"none -> v0.1.0", "adopt    agents/alpha.md", "install  skills/alpha", "install  skills/beta", "Installed ai-skills v0.1.0."} {
		if !strings.Contains(out, want) {
			t.Errorf("update output has no %q:\n%s", want, out)
		}
	}
	if readFile(t, filepath.Join(claude, "skills/alpha/ref/y/z.txt")) != "z" || readFile(t, filepath.Join(claude, "skills/mine/SKILL.md")) != "mine" {
		t.Error("files after update are not correct")
	}
	if matches, _ := filepath.Glob(filepath.Join(claude, ".ai-skills-tmp-*")); len(matches) > 0 {
		t.Errorf("staging directory is still there: %v", matches)
	}

	code, out, _ = runCmd(t, append([]string{"update"}, common...)...)
	if code != 0 || !strings.Contains(out, "v0.1.0 is up to date") {
		t.Errorf("second update: exit %d\n%s", code, out)
	}

	code, out, _ = runCmd(t, append([]string{"status"}, common...)...)
	if code != 0 || !strings.Contains(out, "Installed: v0.1.0") || !strings.Contains(out, "ok       skills/alpha") || !strings.Contains(out, "Latest release: v0.1.0") {
		t.Errorf("status: exit %d\n%s", code, out)
	}

	// Release v0.2.0 changes alpha and removes beta. alpha has a local change.
	v2 := fakeGitHub(t, "v0.2.0", map[string]string{
		"VERSION":               "0.2.0\n",
		"skills/alpha/SKILL.md": "alpha 2",
		"agents/alpha.md":       "agent",
	}, false)
	common[len(common)-1] = v2.URL
	os.WriteFile(filepath.Join(claude, "skills/alpha/SKILL.md"), []byte("local"), 0o644)

	code, out, _ = runCmd(t, append([]string{"status", "--offline"}, common...)...)
	if code != 0 || !strings.Contains(out, "modified skills/alpha") || strings.Contains(out, "Latest") {
		t.Errorf("status --offline: exit %d\n%s", code, out)
	}

	code, out, _ = runCmd(t, append([]string{"update", "--dry-run"}, common...)...)
	if code != 0 || !strings.Contains(out, "update   skills/alpha (local changes)") || !strings.Contains(out, "remove   skills/beta") || !strings.Contains(out, "Dry run") {
		t.Errorf("update --dry-run: exit %d\n%s", code, out)
	}

	code, _, errOut = runCmd(t, append([]string{"update"}, common...)...)
	if code != 1 || !strings.Contains(errOut, "--force") || readFile(t, filepath.Join(claude, "skills/alpha/SKILL.md")) != "local" {
		t.Errorf("update with a conflict: exit %d\n%s", code, errOut)
	}

	code, out, errOut = runCmd(t, append([]string{"update", "--force"}, common...)...)
	if code != 0 {
		t.Fatalf("update --force: exit %d\n%s%s", code, out, errOut)
	}
	if readFile(t, filepath.Join(claude, "skills/alpha/SKILL.md")) != "alpha 2" {
		t.Error("alpha is not version 2")
	}
	if _, err := os.Stat(filepath.Join(claude, "skills/beta")); !os.IsNotExist(err) {
		t.Error("beta still exists")
	}
	backups, _ := filepath.Glob(filepath.Join(claude, install.BackupDirName, "*", "skills/alpha/SKILL.md"))
	if len(backups) != 1 || readFile(t, backups[0]) != "local" {
		t.Errorf("backup = %v", backups)
	}
}

func TestUpdateRejectsDamagedBundle(t *testing.T) {
	srv := fakeGitHub(t, "v0.1.0", map[string]string{"skills/a/SKILL.md": "a"}, true)
	claude := t.TempDir()
	code, _, errOut := runCmd(t, "update", "--claude-dir", claude, "--repo", "o/r", "--api-url", srv.URL)
	if code != 1 || !strings.Contains(errOut, "SHA-256") {
		t.Errorf("exit %d\n%s", code, errOut)
	}
	if _, err := os.Stat(filepath.Join(claude, "skills")); !os.IsNotExist(err) {
		t.Error("update with a damaged bundle wrote files")
	}
}

func TestUsage(t *testing.T) {
	tests := []struct {
		args []string
		code int
	}{
		{nil, exitUsage},
		{[]string{"frobnicate"}, exitUsage},
		{[]string{"update", "extra"}, exitUsage},
		{[]string{"update", "--bogus"}, exitUsage},
		{[]string{"update", "--target", "unknown"}, exitUsage},
		{[]string{"version"}, exitOK},
		{[]string{"--help"}, exitOK},
		{[]string{"status", "-h"}, exitOK},
	}
	for _, tt := range tests {
		if code, _, _ := runCmd(t, tt.args...); code != tt.code {
			t.Errorf("run(%q) = %d, want %d", tt.args, code, tt.code)
		}
	}
	for i, line := range strings.Split(usage, "\n") {
		if len(line) > 80 {
			t.Errorf("usage line %d is longer than 80 characters", i+1)
		}
	}
}

func TestReplaceExecutable(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ai-skillsctl")
	os.WriteFile(path, []byte("old"), 0o755)
	if err := replaceExecutable(path, []byte("new")); err != nil {
		t.Fatal(err)
	}
	info, _ := os.Stat(path)
	if readFile(t, path) != "new" || info.Mode().Perm() != 0o755 {
		t.Errorf("content %q, mode %v", readFile(t, path), info.Mode())
	}
	if entries, _ := os.ReadDir(filepath.Dir(path)); len(entries) != 1 {
		t.Errorf("directory has %d entries, want 1", len(entries))
	}
}

func TestUpdateBothDestinations(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	claude := filepath.Join(home, ".claude")
	codex := filepath.Join(home, ".agents")
	skill := filepath.Join("skills", "alpha", "SKILL.md")
	agent := filepath.Join("agents", "alpha.md")
	v1 := fakeGitHub(t, "v1.0.0", map[string]string{
		"skills/alpha/SKILL.md": "skill 1",
		"skills/alpha/ref.md":   "reference",
		"agents/alpha.md":       "agent 1",
	}, false)
	invoke := func(cmd, url string, args ...string) (string, int) {
		t.Helper()
		flags := []string{cmd, "--repo", "o/r", "--api-url", url}
		code, out, errOut := runCmd(t, append(flags, args...)...)
		return out + errOut, code
	}
	assertMissing := func(path string) {
		t.Helper()
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			t.Fatalf("%s exists or could not be checked: %v", path, err)
		}
	}
	if out, code := invoke("update", v1.URL, "--dry-run"); code != 0 ||
		!strings.Contains(out, "(claude)") || !strings.Contains(out, "(codex)") {
		t.Fatalf("dry run exit %d: %s", code, out)
	}
	assertMissing(claude)
	assertMissing(codex)

	if out, code := invoke("update", v1.URL); code != 0 {
		t.Fatalf("first update exit %d: %s", code, out)
	}
	for _, dir := range []string{claude, codex} {
		if got := readFile(t, filepath.Join(dir, skill)); got != "skill 1" {
			t.Errorf("skill in %s = %q", dir, got)
		}
		if got := readFile(t, filepath.Join(dir, "skills", "alpha", "ref.md")); got != "reference" {
			t.Errorf("reference in %s = %q", dir, got)
		}
	}
	if got := readFile(t, filepath.Join(claude, agent)); got != "agent 1" {
		t.Errorf("Claude agent = %q", got)
	}
	assertMissing(filepath.Join(codex, "agents"))
	m, err := install.LoadManifest(codex)
	if err != nil || m.Version != "v1.0.0" || len(m.Items) != 1 || m.Items["skills/alpha"] == "" {
		t.Fatalf("Codex manifest = %+v, %v", m, err)
	}

	v2 := fakeGitHub(t, "v2.0.0", map[string]string{
		"skills/alpha/SKILL.md": "skill 2",
		"agents/alpha.md":       "agent 2",
	}, false)
	if err := os.WriteFile(filepath.Join(codex, skill), []byte("local Codex skill"), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, code := invoke("update", v2.URL); code != exitError || !strings.Contains(out, "--force") {
		t.Fatalf("conflicting update exit %d: %s", code, out)
	}
	if got := readFile(t, filepath.Join(claude, skill)); got != "skill 1" {
		t.Fatalf("Claude changed despite Codex conflict: %q", got)
	}
	if out, code := invoke("status", v2.URL, "--offline"); code != 0 ||
		strings.Count(out, "Installed: v1.0.0") != 2 || !strings.Contains(out, "modified skills/alpha") ||
		strings.Contains(out, "Latest release") {
		t.Fatalf("offline status exit %d: %s", code, out)
	}
	if out, code := invoke("update", v2.URL, "--force"); code != 0 {
		t.Fatalf("forced update exit %d: %s", code, out)
	}
	for _, dir := range []string{claude, codex} {
		if got := readFile(t, filepath.Join(dir, skill)); got != "skill 2" {
			t.Errorf("updated skill in %s = %q", dir, got)
		}
	}
	backups, err := filepath.Glob(filepath.Join(codex, install.BackupDirName, "*", skill))
	if err != nil || len(backups) != 1 || readFile(t, backups[0]) != "local Codex skill" {
		t.Fatalf("Codex backups = %v, %v", backups, err)
	}
}

func TestSelectCodexDestination(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	srv := fakeGitHub(t, "v1.0.0", map[string]string{"skills/alpha/SKILL.md": "skill"}, false)
	project := filepath.Join(home, "project", ".agents")
	code, out, errOut := runCmd(t, "update", "--codex-dir", project, "--repo", "o/r", "--api-url", srv.URL)
	if code != 0 || readFile(t, filepath.Join(project, "skills", "alpha", "SKILL.md")) != "skill" {
		t.Fatalf("Codex update exit %d: %s%s", code, out, errOut)
	}
	for _, name := range []string{".claude", ".agents"} {
		if _, err := os.Stat(filepath.Join(home, name)); !os.IsNotExist(err) {
			t.Errorf("unexpected default destination %s: %v", name, err)
		}
	}
	code, _, errOut = runCmd(t, "status", "--offline", "--claude-dir", project, "--codex-dir", project)
	if code != exitUsage || !strings.Contains(errOut, "separate") {
		t.Errorf("shared destination exit %d: %s", code, errOut)
	}
}
