package ctlkit

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"filippo.io/age"
	"filippo.io/age/armor"
)

// Store is a directory of secrets, one age file for each secret. The
// files are encrypted to one X25519 identity.
//
// The store gets the identity from the first source that has it:
//
//  1. The systemd credential NAME-identity in $CREDENTIALS_DIRECTORY.
//     A unit that runs the ctl binary, for example an update timer,
//     gets it with LoadCredentialEncrypted=.
//  2. The file identity.cred in the store. systemd-creds encrypted it
//     with the key of the host, and with the TPM if the host has one.
//     A copy of the store on a different host cannot be decrypted.
//  3. The file .identity in the store, as text with mode 0600. The
//     store uses it only when systemd-creds cannot encrypt on this
//     host. It protects only a copy that does not include the file.
//
// No source protects against root on the same host.
type Store struct {
	env      *Env
	scope    Scope
	dir      string
	name     string // The program name, for the credential name
	identity *age.X25519Identity
	source   IdentitySource
	// SealError says why the identity is a text file, if it is one.
	SealError error
}

// IdentitySource says where the identity of a store comes from.
type IdentitySource string

// The sources of an identity.
const (
	IdentityCredential IdentitySource = "systemd credential"
	IdentitySealed     IdentitySource = "file encrypted by systemd-creds"
	IdentityPlain      IdentitySource = "text file"
)

// ErrNoSecret is the error of Get for a secret that the store does not have.
var ErrNoSecret = errors.New("secret not set")

var secretName = regexp.MustCompile(`^[a-z][a-z0-9-]{0,62}$`)

const (
	sealedFile = "identity.cred"
	plainFile  = ".identity"
)

// OpenStore returns the store in dir for the program name. It makes the
// directory and the identity if they do not exist.
func OpenStore(ctx context.Context, env *Env, scope Scope, dir, name string) (*Store, error) {
	s := &Store{env: env, scope: scope, dir: dir, name: name}
	if err := EnsureDir(dir, 0o700); err != nil {
		return nil, err
	}
	if err := s.load(ctx); err != nil {
		return nil, err
	}
	return s, nil
}

// Source returns where the identity comes from.
func (s *Store) Source() IdentitySource { return s.source }

func (s *Store) credName() string { return s.name + "-identity" }

func (s *Store) load(ctx context.Context) error {
	var text []byte
	var err error
	sealed, plain := filepath.Join(s.dir, sealedFile), filepath.Join(s.dir, plainFile)
	cred := filepath.Join(s.env.Getenv("CREDENTIALS_DIRECTORY"), s.credName())
	switch {
	case s.env.Getenv("CREDENTIALS_DIRECTORY") != "" && exists(cred):
		s.source = IdentityCredential
		text, err = os.ReadFile(cred)
	case exists(sealed):
		s.source = IdentitySealed
		text, err = s.env.Run(ctx, nil, "systemd-creds", s.credsArgs("decrypt", "--name="+s.credName(), sealed, "-")...)
		if err != nil {
			err = fmt.Errorf("decrypt %s: %w", sealed, err)
		}
	case exists(plain):
		s.source = IdentityPlain
		if err = os.Chmod(plain, 0o600); err == nil {
			text, err = os.ReadFile(plain)
		}
	default:
		id, err := age.GenerateX25519Identity()
		if err != nil {
			return err
		}
		s.identity = id
		return s.save(ctx, id)
	}
	if err != nil {
		return err
	}
	for _, line := range strings.Split(string(text), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if s.identity, err = age.ParseX25519Identity(line); err != nil {
			return fmt.Errorf("the identity from the %s is not an age identity", s.source)
		}
		return nil
	}
	return fmt.Errorf("the %s has no age identity", s.source)
}

// save writes the identity to the store: encrypted by systemd-creds, or
// as a text file if systemd-creds cannot encrypt on this host.
func (s *Store) save(ctx context.Context, id *age.X25519Identity) error {
	sealed, plain := filepath.Join(s.dir, sealedFile), filepath.Join(s.dir, plainFile)
	text := []byte(id.String() + "\n")
	part := sealed + ".part"
	os.Remove(part)
	_, err := s.env.Run(ctx, text, "systemd-creds", s.credsArgs("encrypt", "--name="+s.credName(), "-", part)...)
	if err == nil {
		err = os.Chmod(part, 0o600)
	}
	if err == nil {
		err = os.Rename(part, sealed)
	}
	if err == nil {
		s.source, s.SealError = IdentitySealed, nil
		return removeIfExists(plain)
	}
	os.Remove(part)
	s.source, s.SealError = IdentityPlain, err
	if _, err := WriteFile(plain, text, 0o600); err != nil {
		return err
	}
	return removeIfExists(sealed)
}

// credsArgs returns the arguments of a systemd-creds call. In the scope
// User, the credential belongs to the user of the process, which needs
// systemd 256 or later.
func (s *Store) credsArgs(args ...string) []string {
	if s.scope == User {
		return append([]string{"--user"}, args...)
	}
	return args
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func removeIfExists(path string) error {
	err := os.Remove(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

func (s *Store) path(name string) (string, error) {
	if !secretName.MatchString(name) {
		return "", Usagef("secret name %q: use lowercase letters, digits, and hyphens", name)
	}
	return filepath.Join(s.dir, name+".age"), nil
}

// Set encrypts value and stores it as the secret name.
func (s *Store) Set(name string, value []byte) error {
	return s.write(name, value, s.identity.Recipient())
}

func (s *Store) write(name string, value []byte, to ...age.Recipient) error {
	path, err := s.path(name)
	if err != nil {
		return err
	}
	var buf bytes.Buffer
	aw := armor.NewWriter(&buf)
	w, err := age.Encrypt(aw, to...)
	if err != nil {
		return err
	}
	if _, err := w.Write(value); err != nil {
		return err
	}
	if err := w.Close(); err != nil {
		return err
	}
	if err := aw.Close(); err != nil {
		return err
	}
	_, err = WriteFile(path, buf.Bytes(), 0o600)
	return err
}

// Get returns the value of the secret name. If the store does not have
// it, the error is ErrNoSecret.
func (s *Store) Get(name string) ([]byte, error) {
	path, err := s.path(name)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("%s: %w", name, ErrNoSecret)
	}
	if err != nil {
		return nil, err
	}
	r, err := age.Decrypt(armor.NewReader(bytes.NewReader(data)), s.identity)
	if err != nil {
		return nil, fmt.Errorf("decrypt the secret %s: %w", name, err)
	}
	return io.ReadAll(r)
}

// Ensure returns the secret name. If the store does not have it, Ensure
// makes a random value of n bytes, written as 2n hexadecimal characters,
// and reports created. Hexadecimal text needs no quoting in a URL, a unit
// file, or a shell.
func (s *Store) Ensure(name string, n int) (value []byte, created bool, err error) {
	value, err = s.Get(name)
	if err == nil {
		return value, false, nil
	}
	if !errors.Is(err, ErrNoSecret) {
		return nil, false, err
	}
	raw := make([]byte, n)
	if _, err := rand.Read(raw); err != nil {
		return nil, false, err
	}
	value = []byte(hex.EncodeToString(raw))
	return value, true, s.Set(name, value)
}

// List returns the names of the secrets in the store, sorted.
func (s *Store) List() ([]string, error) {
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, e := range entries {
		if n, ok := strings.CutSuffix(e.Name(), ".age"); ok && secretName.MatchString(n) {
			names = append(names, n)
		}
	}
	sort.Strings(names)
	return names, nil
}

// Delete removes the secret name. It reports whether the secret was there.
func (s *Store) Delete(name string) (bool, error) {
	path, err := s.path(name)
	if err != nil {
		return false, err
	}
	err = os.Remove(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

// Rekey makes a new identity and encrypts all secrets to it. It returns
// the number of secrets. Each secret can be decrypted with the stored
// identity at each moment: Rekey first encrypts to the old and the new
// identity, then replaces the stored identity, then encrypts to the new
// identity only.
func (s *Store) Rekey(ctx context.Context) (int, error) {
	if s.source == IdentityCredential {
		return 0, errors.New("the identity is a systemd credential of the unit: replace the credential, not the store")
	}
	names, err := s.List()
	if err != nil {
		return 0, err
	}
	values := map[string][]byte{}
	for _, n := range names {
		if values[n], err = s.Get(n); err != nil {
			return 0, err
		}
	}
	next, err := age.GenerateX25519Identity()
	if err != nil {
		return 0, err
	}
	for _, n := range names {
		if err := s.write(n, values[n], s.identity.Recipient(), next.Recipient()); err != nil {
			return 0, err
		}
	}
	if err := s.save(ctx, next); err != nil {
		return 0, err
	}
	s.identity = next
	for _, n := range names {
		if err := s.Set(n, values[n]); err != nil {
			return 0, err
		}
	}
	return len(names), nil
}
