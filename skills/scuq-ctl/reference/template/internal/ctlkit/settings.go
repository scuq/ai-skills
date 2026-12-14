package ctlkit

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"

	"gopkg.in/yaml.v3"
)

// LoadYAML reads the settings file path into v. It reports whether the
// file exists. A key that v does not have is not an error: warning names
// the problem, so that an older binary can read the file of a newer one.
func LoadYAML(path string, v any) (found bool, warning string, err error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, "", nil
	}
	if err != nil {
		return false, "", err
	}
	strict := yaml.NewDecoder(bytes.NewReader(data))
	strict.KnownFields(true)
	if err := strict.Decode(v); err == nil {
		return true, "", nil
	} else {
		warning = fmt.Sprintf("%s: %v", path, err)
	}
	if err := yaml.Unmarshal(data, v); err != nil {
		return true, "", fmt.Errorf("%s: %w", path, err)
	}
	return true, warning, nil
}

// SaveYAML writes v to the settings file path with mode 0600. The header
// is a comment at the top of the file. It reports whether the file
// changed.
func SaveYAML(path, header string, v any) (bool, error) {
	body, err := yaml.Marshal(v)
	if err != nil {
		return false, err
	}
	return WriteFile(path, append([]byte(header), body...), 0o600)
}
