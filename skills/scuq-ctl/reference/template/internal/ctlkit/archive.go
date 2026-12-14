package ctlkit

import (
	"archive/tar"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"filippo.io/age"
)

// Manifest is the first file of a backup archive. It lists all other
// files with their SHA-256, so that a load finds a file that is missing,
// cut, or changed.
type Manifest struct {
	Service   string           `json:"service"`
	Version   string           `json:"version"` // The version of the ctl binary
	Created   time.Time        `json:"created"`
	Images    map[string]Image `json:"images"`
	Databases []DumpInfo       `json:"databases"`
	Entries   []Entry          `json:"entries"`
}

// DumpInfo describes the dump of one database.
type DumpInfo struct {
	Name    string `json:"name"`
	Engine  Engine `json:"engine"`
	Version string `json:"version"` // The version of the server that made the dump
}

// Entry is one file in a backup archive.
type Entry struct {
	Name   string `json:"name"` // For example "db/main" or "secrets/app-key"
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

// Archive collects the files of a backup. An archive is a tar stream,
// encrypted with age to the backup recipients. The host has only the
// public keys of the recipients: it can make a backup without a person,
// and it cannot read a backup.
type Archive struct {
	sources []source
}

type source struct {
	name string
	data []byte // The content, or
	path string // the file that has the content
}

// Add adds a file with the content data.
func (a *Archive) Add(name string, data []byte) {
	a.sources = append(a.sources, source{name: name, data: data})
}

// AddFile adds the file at path. Write reads it.
func (a *Archive) AddFile(name, path string) {
	a.sources = append(a.sources, source{name: name, path: path})
}

func (s source) open() (io.ReadCloser, int64, error) {
	if s.path == "" {
		return io.NopCloser(bytes.NewReader(s.data)), int64(len(s.data)), nil
	}
	f, err := os.Open(s.path)
	if err != nil {
		return nil, 0, err
	}
	st, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, 0, err
	}
	return f, st.Size(), nil
}

const manifestName = "manifest.json"

// ParseRecipients returns the age recipients for the public keys.
func ParseRecipients(keys []string) ([]age.Recipient, error) {
	if len(keys) == 0 {
		return nil, errors.New("no backup recipient")
	}
	var out []age.Recipient
	for _, k := range keys {
		r, err := age.ParseX25519Recipient(k)
		if err != nil {
			return nil, fmt.Errorf("backup recipient %q: not an age public key", k)
		}
		out = append(out, r)
	}
	return out, nil
}

// Write writes the archive to dest with mode 0600, through a temporary
// file and a rename. It fills m.Entries.
func (a *Archive) Write(dest string, to []age.Recipient, m Manifest) error {
	m.Entries = nil
	for _, s := range a.sources {
		r, size, err := s.open()
		if err != nil {
			return err
		}
		sum := sha256.New()
		_, err = io.Copy(sum, r)
		r.Close()
		if err != nil {
			return err
		}
		m.Entries = append(m.Entries, Entry{Name: s.name, Size: size, SHA256: hex.EncodeToString(sum.Sum(nil))})
	}
	manifest, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}

	tmp, err := os.CreateTemp(filepath.Dir(dest), "."+filepath.Base(dest)+".part*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	if err := tmp.Chmod(0o600); err != nil {
		return err
	}
	enc, err := age.Encrypt(tmp, to...)
	if err != nil {
		return err
	}
	tw := tar.NewWriter(enc)
	all := append([]source{{name: manifestName, data: manifest}}, a.sources...)
	for _, s := range all {
		r, size, err := s.open()
		if err != nil {
			return err
		}
		err = tw.WriteHeader(&tar.Header{Name: s.name, Size: size, Mode: 0o600, ModTime: m.Created})
		if err == nil {
			_, err = io.Copy(tw, r)
		}
		r.Close()
		if err != nil {
			return fmt.Errorf("write %s to the archive: %w", s.name, err)
		}
	}
	if err := tw.Close(); err != nil {
		return err
	}
	if err := enc.Close(); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), dest)
}

// ReadIdentities reads the age identities from the file path. It refuses
// a file that other users can read.
func ReadIdentities(path string) ([]age.Identity, error) {
	st, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if st.Mode().Perm()&0o077 != 0 {
		return nil, fmt.Errorf("%s: other users can read the key. Run: chmod 600 %s", path, path)
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	ids, err := age.ParseIdentities(f)
	if err != nil {
		return nil, fmt.Errorf("%s: not an age identity file", path)
	}
	return ids, nil
}

// Extract decrypts the archive src with the identities and writes its
// files below the directory dir, each with mode 0600. It returns the
// manifest. It fails, and the caller must change nothing, if the
// archive has a file that the manifest does not list, or if a file is
// missing, or has a different size or SHA-256.
func Extract(src string, ids []age.Identity, dir string) (Manifest, error) {
	var m Manifest
	f, err := os.Open(src)
	if err != nil {
		return m, err
	}
	defer f.Close()
	dec, err := age.Decrypt(f, ids...)
	if err != nil {
		return m, fmt.Errorf("%s: the key does not open this archive: %w", src, err)
	}
	tr := tar.NewReader(dec)
	hdr, err := tr.Next()
	if err != nil || hdr.Name != manifestName {
		return m, fmt.Errorf("%s: not a backup archive", src)
	}
	if err := json.NewDecoder(io.LimitReader(tr, 4<<20)).Decode(&m); err != nil {
		return m, fmt.Errorf("%s: manifest: %w", src, err)
	}
	want := map[string]Entry{}
	for _, e := range m.Entries {
		if !fs.ValidPath(e.Name) || e.Name == manifestName || strings.HasPrefix(e.Name, ".") {
			return m, fmt.Errorf("%s: entry name %q is not valid", src, e.Name)
		}
		want[e.Name] = e
	}
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return m, fmt.Errorf("%s: the archive is cut or damaged: %w", src, err)
		}
		e, ok := want[hdr.Name]
		if !ok {
			return m, fmt.Errorf("%s: file %q is not in the manifest", src, hdr.Name)
		}
		delete(want, hdr.Name)
		path := filepath.Join(dir, filepath.FromSlash(e.Name))
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return m, err
		}
		out, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			return m, err
		}
		sum := sha256.New()
		n, err := io.Copy(io.MultiWriter(out, sum), io.LimitReader(tr, e.Size+1))
		if cerr := out.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return m, fmt.Errorf("%s: the archive is cut or damaged: %w", src, err)
		}
		if n != e.Size || hex.EncodeToString(sum.Sum(nil)) != e.SHA256 {
			return m, fmt.Errorf("%s: file %q is not as the manifest says", src, e.Name)
		}
	}
	for name := range want {
		return m, fmt.Errorf("%s: file %q is missing", src, name)
	}
	return m, nil
}
