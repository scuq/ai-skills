package ctlkit

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"time"
)

// Image is the record of one image in state.json.
type Image struct {
	Ref         string `json:"ref"`                    // The reference that the operator configured
	Digest      string `json:"digest"`                 // The digest that the unit file has now
	Previous    string `json:"previous,omitempty"`     // The digest before the last update
	PreviousRef string `json:"previous_ref,omitempty"` // The reference before the last update
}

// State is the content of state.json: what the ctl binary installed. The
// settings file says what the operator wants. state.json says what the
// host has.
type State struct {
	Images  map[string]Image `json:"images"`
	Updated time.Time        `json:"updated"`
}

// LoadState reads state.json. It reports whether the file exists.
func LoadState(path string) (State, bool, error) {
	st := State{Images: map[string]Image{}}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return st, false, nil
	}
	if err != nil {
		return st, false, err
	}
	if err := json.Unmarshal(data, &st); err != nil {
		return st, true, err
	}
	if st.Images == nil {
		st.Images = map[string]Image{}
	}
	return st, true, nil
}

// SaveState writes state.json with mode 0600.
func SaveState(path string, st State) error {
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	_, err = WriteFile(path, append(data, '\n'), 0o600)
	return err
}

// Pin records ref and digest for the image name. If the digest is new,
// the reference and the digest before it become PreviousRef and Previous.
// Pin reports whether the digest changed.
func (st *State) Pin(name, ref, digest string) bool {
	img := st.Images[name]
	changed := img.Digest != digest
	if changed && img.Digest != "" {
		img.Previous, img.PreviousRef = img.Digest, img.Ref
	}
	img.Ref, img.Digest = ref, digest
	st.Images[name] = img
	return changed
}
