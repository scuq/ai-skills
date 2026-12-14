package ctlkit

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
)

// Source is the place that has the releases of a project: the version
// tags, and the files of each release.
type Source interface {
	// Tags returns all tags of the repository.
	Tags(ctx context.Context) ([]string, error)
	// Open returns the content of one file of the release tag.
	Open(ctx context.Context, tag, file string) (io.ReadCloser, error)
}

// GitLab is a project on a GitLab host. The release files lie in the
// generic package registry of the project, as PACKAGE/TAG/FILE.
//
// A deploy token with the scopes read_repository and
// read_package_registry is sufficient. The releases API is not used,
// because a deploy token cannot have the scope read_api.
type GitLab struct {
	HTTP    *http.Client
	URL     string // For example "https://gitlab.cyberdyne.example"
	Project string // For example "net/example"
	Package string // The package name, usually the project name
	User    string // The username of the token
	Token   []byte
}

// Tags returns all tags of the project.
func (g *GitLab) Tags(ctx context.Context) ([]string, error) {
	return gitTags(ctx, g.HTTP, strings.TrimRight(g.URL, "/")+"/"+g.Project+".git", g.User, g.Token)
}

// Open returns one file of the package version tag.
func (g *GitLab) Open(ctx context.Context, tag, file string) (io.ReadCloser, error) {
	u := fmt.Sprintf("%s/api/v4/projects/%s/packages/generic/%s/%s/%s",
		strings.TrimRight(g.URL, "/"), url.PathEscape(g.Project),
		url.PathEscape(g.Package), url.PathEscape(tag), url.PathEscape(file))
	header := http.Header{}
	if len(g.Token) > 0 {
		name := "PRIVATE-TOKEN"
		if strings.HasPrefix(g.User, "gitlab+deploy-token") || strings.HasPrefix(string(g.Token), "gldt-") {
			name = "Deploy-Token"
		}
		header.Set(name, string(g.Token))
	}
	return httpGet(ctx, g.HTTP, u, header)
}

// GitHub is a repository on GitHub. The release files are the assets of
// the release with the tag. Without a token, the repository must be
// public.
type GitHub struct {
	HTTP  *http.Client
	URL   string // The default is "https://github.com"
	API   string // The default is "https://api.github.com"
	Repo  string // For example "cyberdyne/example"
	Token []byte
}

func (g *GitHub) base() (web, api string) {
	web, api = strings.TrimRight(g.URL, "/"), strings.TrimRight(g.API, "/")
	if web == "" {
		web = "https://github.com"
	}
	if api == "" {
		api = "https://api.github.com"
	}
	return web, api
}

// Tags returns all tags of the repository.
func (g *GitHub) Tags(ctx context.Context) ([]string, error) {
	web, _ := g.base()
	user := ""
	if len(g.Token) > 0 {
		user = "x-access-token"
	}
	return gitTags(ctx, g.HTTP, web+"/"+g.Repo+".git", user, g.Token)
}

// Open returns one asset of the release tag.
func (g *GitHub) Open(ctx context.Context, tag, file string) (io.ReadCloser, error) {
	web, api := g.base()
	if len(g.Token) == 0 {
		return httpGet(ctx, g.HTTP, fmt.Sprintf("%s/%s/releases/download/%s/%s",
			web, g.Repo, url.PathEscape(tag), url.PathEscape(file)), nil)
	}
	// The download URL of a private repository needs a browser session.
	// With a token, the asset comes from the API.
	auth := http.Header{"Authorization": {"Bearer " + string(g.Token)}}
	body, err := httpGet(ctx, g.HTTP, fmt.Sprintf("%s/repos/%s/releases/tags/%s", api, g.Repo, url.PathEscape(tag)), auth)
	if err != nil {
		return nil, err
	}
	defer body.Close()
	var release struct {
		Assets []struct {
			Name string `json:"name"`
			URL  string `json:"url"`
		} `json:"assets"`
	}
	if err := json.NewDecoder(io.LimitReader(body, 4<<20)).Decode(&release); err != nil {
		return nil, fmt.Errorf("release %s: %w", tag, err)
	}
	for _, a := range release.Assets {
		if a.Name == file {
			auth.Set("Accept", "application/octet-stream")
			return httpGet(ctx, g.HTTP, a.URL, auth)
		}
	}
	return nil, fmt.Errorf("release %s has no file %s", tag, file)
}

var tagRef = regexp.MustCompile(`refs/tags/([^\s^\x00]+)`)

// gitTags lists the tags of a repository with one request of the git
// smart HTTP protocol. The host needs no git, and the token needs no API
// scope.
func gitTags(ctx context.Context, c *http.Client, repo, user string, token []byte) ([]string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, repo+"/info/refs?service=git-upload-pack", nil)
	if err != nil {
		return nil, err
	}
	if len(token) > 0 {
		req.SetBasicAuth(user, string(token))
	}
	body, err := httpDo(c, req)
	if err != nil {
		return nil, err
	}
	defer body.Close()
	data, err := io.ReadAll(io.LimitReader(body, 16<<20))
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var tags []string
	for _, m := range tagRef.FindAllSubmatch(data, -1) {
		if t := string(m[1]); !seen[t] {
			seen[t] = true
			tags = append(tags, t)
		}
	}
	return tags, nil
}

func httpGet(ctx context.Context, c *http.Client, u string, header http.Header) (io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	for k, v := range header {
		req.Header[k] = v
	}
	return httpDo(c, req)
}

// httpDo sends req and returns the body of a 200 answer. The error for a
// different status names the host and the path, and never the body or a
// header: they can hold secret data.
func httpDo(c *http.Client, req *http.Request) (io.ReadCloser, error) {
	resp, err := c.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode == http.StatusOK {
		return resp.Body, nil
	}
	resp.Body.Close()
	where := req.URL.Host + req.URL.Path
	switch resp.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden:
		return nil, fmt.Errorf("%s: status %d: the token is missing, expired, or has too few scopes", where, resp.StatusCode)
	case http.StatusNotFound:
		return nil, fmt.Errorf("%s: status 404: the file does not exist, or the token cannot see the project", where)
	}
	return nil, fmt.Errorf("%s: status %d", where, resp.StatusCode)
}

var versionTag = regexp.MustCompile(`^v(\d+)\.(\d+)\.(\d+)$`)

// IsVersion reports whether tag has the form vX.Y.Z.
func IsVersion(tag string) bool { return versionTag.MatchString(tag) }

func versionKey(tag string) [3]int {
	var k [3]int
	fmt.Sscanf(tag, "v%d.%d.%d", &k[0], &k[1], &k[2])
	return k
}

// Newest returns the tag with the highest version of the form vX.Y.Z. It
// ignores all other tags.
func Newest(tags []string) (string, error) {
	var versions []string
	for _, t := range tags {
		if IsVersion(t) {
			versions = append(versions, t)
		}
	}
	if len(versions) == 0 {
		return "", errors.New("the repository has no tag of the form vX.Y.Z")
	}
	sort.Slice(versions, func(i, j int) bool {
		a, b := versionKey(versions[i]), versionKey(versions[j])
		for n := range a {
			if a[n] != b[n] {
				return a[n] < b[n]
			}
		}
		return false
	})
	return versions[len(versions)-1], nil
}

// The limits on a download. A release binary of a ctl tool has 10 MB to
// 30 MB.
const (
	maxSums   = 1 << 20
	maxBinary = 512 << 20
)

// BinaryName returns the release filename of the program name for this
// machine, for example "examplectl-linux-amd64".
func BinaryName(name string) string {
	return fmt.Sprintf("%s-%s-%s", name, runtime.GOOS, runtime.GOARCH)
}

// Download gets file of the release tag, compares it with the SHA-256 in
// the file SHA256SUMS of the same release, and writes it to dest with
// mode 0755. If the checksum is not correct, dest does not change.
//
// SHA256SUMS comes from the same source as the file. The comparison finds
// a damaged or incomplete download. It does not prove who made the file.
func Download(ctx context.Context, src Source, tag, file, dest string) error {
	want, err := checksum(ctx, src, tag, file)
	if err != nil {
		return err
	}
	body, err := src.Open(ctx, tag, file)
	if err != nil {
		return err
	}
	defer body.Close()
	tmp, err := os.CreateTemp(filepath.Dir(dest), "."+filepath.Base(dest)+".part*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	sum := sha256.New()
	n, err := io.Copy(io.MultiWriter(tmp, sum), io.LimitReader(body, maxBinary+1))
	if err == nil && n > maxBinary {
		err = fmt.Errorf("%s is larger than %d bytes", file, maxBinary)
	}
	if err == nil {
		err = tmp.Chmod(0o755)
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return fmt.Errorf("download %s: %w. Nothing changed", file, err)
	}
	if got := hex.EncodeToString(sum.Sum(nil)); got != want {
		return fmt.Errorf("%s: the SHA-256 is %s, SHA256SUMS says %s. Nothing changed", file, got, want)
	}
	return os.Rename(tmp.Name(), dest)
}

func checksum(ctx context.Context, src Source, tag, file string) (string, error) {
	body, err := src.Open(ctx, tag, "SHA256SUMS")
	if err != nil {
		return "", err
	}
	defer body.Close()
	sc := bufio.NewScanner(io.LimitReader(body, maxSums))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) == 2 && strings.TrimPrefix(f[1], "*") == file && len(f[0]) == 64 {
			return strings.ToLower(f[0]), nil
		}
	}
	if err := sc.Err(); err != nil {
		return "", err
	}
	return "", fmt.Errorf("SHA256SUMS of %s has no line for %s", tag, file)
}

// SelfUpdate replaces the running binary with the release tag. It keeps
// the old binary as NAME.prev in the same directory. The new file is
// complete and checked before the rename, and the rename is atomic, so
// the path always holds a binary that works.
func SelfUpdate(ctx context.Context, env *Env, src Source, name, tag string) (path string, err error) {
	exe, err := env.Executable()
	if err != nil {
		return "", err
	}
	if exe, err = filepath.EvalSymlinks(exe); err != nil {
		return "", err
	}
	next := filepath.Join(filepath.Dir(exe), "."+filepath.Base(exe)+".new")
	if err := Download(ctx, src, tag, BinaryName(name), next); err != nil {
		return "", err
	}
	defer os.Remove(next)
	prev := exe + ".prev"
	os.Remove(prev)
	if err := os.Link(exe, prev); err != nil {
		return "", fmt.Errorf("keep the old binary: %w. Nothing changed", err)
	}
	if err := os.Rename(next, exe); err != nil {
		return "", fmt.Errorf("install the new binary: %w. Nothing changed", err)
	}
	return exe, nil
}
