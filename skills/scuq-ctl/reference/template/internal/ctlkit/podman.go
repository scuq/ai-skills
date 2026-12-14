package ctlkit

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"strings"
)

// Podman runs podman commands through Env.
type Podman struct {
	Env *Env
	// AuthFile is the registry auth file. The default auth file of podman
	// lies in $XDG_RUNTIME_DIR, which a reboot empties, so a ctl binary
	// keeps its own file in the config directory.
	AuthFile string
}

func (p *Podman) run(ctx context.Context, stdin []byte, args ...string) (string, error) {
	out, err := p.Env.Run(ctx, stdin, "podman", args...)
	if err != nil {
		return "", fmt.Errorf("podman %s: %w", strings.Join(args[:min(2, len(args))], " "), err)
	}
	return strings.TrimSpace(string(out)), nil
}

func (p *Podman) authArgs() []string {
	if p.AuthFile == "" {
		return nil
	}
	if _, err := os.Stat(p.AuthFile); err != nil {
		return nil
	}
	return []string{"--authfile", p.AuthFile}
}

// CheckRef returns an error if ref has no registry host. Podman refuses a
// short name such as "postgres:18" when it cannot ask on a terminal.
func CheckRef(ref string) error {
	host, _, ok := strings.Cut(ref, "/")
	if !ok || !(strings.ContainsAny(host, ".:") || host == "localhost") {
		return fmt.Errorf("image %q: write the registry host, for example docker.io/library/%s", ref, ref)
	}
	return nil
}

// SplitRef returns the repository and the tag of an image reference. The
// tag is empty for a reference with a digest or without a tag.
func SplitRef(ref string) (repo, tag string) {
	if r, _, ok := strings.Cut(ref, "@"); ok {
		return r, ""
	}
	if i := strings.LastIndex(ref, ":"); i > strings.LastIndex(ref, "/") {
		return ref[:i], ref[i+1:]
	}
	return ref, ""
}

// PinnedRef returns the reference REPOSITORY@DIGEST. A unit file has only
// pinned references, so a restart never starts a different image.
func PinnedRef(ref, digest string) string {
	repo, _ := SplitRef(ref)
	return repo + "@" + digest
}

// WithTag returns ref with its tag replaced by tag.
func WithTag(ref, tag string) string {
	repo, _ := SplitRef(ref)
	return repo + ":" + tag
}

// Login logs in to the registry host and writes AuthFile. The password
// goes to podman on standard input.
func (p *Podman) Login(ctx context.Context, host, user string, password []byte) error {
	_, err := p.run(ctx, password, "login", "--authfile", p.AuthFile,
		"--username", user, "--password-stdin", host)
	return err
}

// Pull pulls the image ref.
func (p *Podman) Pull(ctx context.Context, ref string) error {
	args := append([]string{"pull", "--quiet"}, p.authArgs()...)
	if _, err := p.run(ctx, nil, append(args, ref)...); err != nil {
		if p.AuthFile != "" && p.authArgs() == nil {
			return fmt.Errorf("%w. If the registry needs a login, give --registry-user and --registry-password-stdin to init", err)
		}
		return err
	}
	return nil
}

// Digest returns the digest of the local image ref, for example
// "sha256:0f3a...".
func (p *Podman) Digest(ctx context.Context, ref string) (string, error) {
	d, err := p.run(ctx, nil, "image", "inspect", "--format", "{{.Digest}}", ref)
	if err != nil {
		return "", err
	}
	if !strings.HasPrefix(d, "sha256:") {
		return "", fmt.Errorf("image %s has no digest: %q", ref, d)
	}
	return d, nil
}

// Label returns the value of an image label, or "" if the image does not
// have the label.
func (p *Podman) Label(ctx context.Context, ref, label string) (string, error) {
	v, err := p.run(ctx, nil, "image", "inspect", "--format",
		fmt.Sprintf("{{index .Config.Labels %q}}", label), ref)
	if v == "<no value>" {
		v = ""
	}
	return v, err
}

// The label on a podman secret that holds the fingerprint of its value.
const fingerprintLabel = "ctl-sha256"

// PutSecret makes the podman secret name with value, or replaces it if
// the value is different. It reports whether it changed the secret. The
// value goes to podman on standard input. The fingerprint label lets the
// next run compare without a read of the secret.
func (p *Podman) PutSecret(ctx context.Context, name string, value []byte) (bool, error) {
	sum := sha256.Sum256(value)
	want := hex.EncodeToString(sum[:])
	have, err := p.run(ctx, nil, "secret", "inspect", "--format",
		fmt.Sprintf("{{index .Spec.Labels %q}}", fingerprintLabel), name)
	if err == nil && have == want {
		return false, nil
	}
	_, err = p.run(ctx, value, "secret", "create", "--replace",
		"--label", fingerprintLabel+"="+want, name, "-")
	return err == nil, err
}

// Remove removes podman objects of one kind: "secret", "volume", or
// "network". It returns the names that it removed. An object that does
// not exist is not an error.
func (p *Podman) Remove(ctx context.Context, kind string, names ...string) ([]string, error) {
	var removed []string
	for _, n := range names {
		if _, err := p.run(ctx, nil, kind, "exists", n); err != nil {
			continue
		}
		if _, err := p.run(ctx, nil, kind, "rm", n); err != nil {
			return removed, err
		}
		removed = append(removed, n)
	}
	return removed, nil
}

// Version returns the major and minor version of podman.
func (p *Podman) Version(ctx context.Context) (major, minor int, err error) {
	v, err := p.run(ctx, nil, "version", "--format", "{{.Client.Version}}")
	if err != nil {
		return 0, 0, err
	}
	if _, err := fmt.Sscanf(v, "%d.%d", &major, &minor); err != nil {
		return 0, 0, fmt.Errorf("podman version %q: %w", v, err)
	}
	return major, minor, nil
}
