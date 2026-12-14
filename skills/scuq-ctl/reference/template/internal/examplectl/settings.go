package examplectl

import (
	"errors"
	"fmt"
	"net"
	"path/filepath"

	"examplectl/internal/ctlkit"
)

// Settings is the content of examplectl.yaml: what the operator wants.
// The only way to change it is a flag of init. A later run without the
// flag keeps the value.
type Settings struct {
	Image    string   `yaml:"image"`
	Listen   string   `yaml:"listen"`
	Registry Registry `yaml:"registry"`
	Release  Release  `yaml:"release"`
	Backup   Backup   `yaml:"backup"`
}

// Backup holds the age public keys that a backup is encrypted to. The
// command "backup keygen" adds one. The host never has the private key.
type Backup struct {
	Recipients []string `yaml:"recipients"`
}

// Registry is the login for the image registry. Without a user, pulls
// are anonymous.
type Registry struct {
	Host string `yaml:"host"`
	User string `yaml:"user"`
}

// Release is the source of new versions for update. Without a forge,
// update pulls the configured image tag again and does not replace the
// binary.
type Release struct {
	Forge   string `yaml:"forge"`   // "", "gitlab", or "github"
	URL     string `yaml:"url"`     // The host, for example https://gitlab.cyberdyne.example
	Project string `yaml:"project"` // For example net/example
	User    string `yaml:"user"`    // The username of the token, GitLab only
}

// Defaults returns the settings of a new installation.
func Defaults() Settings {
	return Settings{
		Image:  "registry.cyberdyne.example/approved/example:approved",
		Listen: "127.0.0.1:8080",
	}
}

const settingsHeader = "# Settings of examplectl. Change them with the flags of examplectl init.\n"

// Check returns all errors in the settings, not only the first.
func (s Settings) Check() error {
	var errs []error
	if err := ctlkit.CheckRef(s.Image); err != nil {
		errs = append(errs, err)
	}
	if _, _, err := net.SplitHostPort(s.Listen); err != nil {
		errs = append(errs, fmt.Errorf("listen %q: write HOST:PORT", s.Listen))
	}
	if s.Registry.User != "" && s.Registry.Host == "" {
		errs = append(errs, errors.New("registry user without a registry host"))
	}
	switch s.Release.Forge {
	case "":
	case "gitlab":
		if s.Release.URL == "" || s.Release.Project == "" {
			errs = append(errs, errors.New("release forge gitlab: the URL and the project are necessary"))
		}
	case "github":
		if s.Release.Project == "" {
			errs = append(errs, errors.New("release forge github: the project is necessary"))
		}
	default:
		errs = append(errs, fmt.Errorf("release forge %q: use gitlab or github", s.Release.Forge))
	}
	if len(s.Backup.Recipients) > 0 {
		if _, err := ctlkit.ParseRecipients(s.Backup.Recipients); err != nil {
			errs = append(errs, err)
		}
	}
	for _, db := range databases {
		if err := db.Check(); err != nil {
			errs = append(errs, err)
		}
	}
	if err := errors.Join(errs...); err != nil {
		return ctlkit.Usagef("%v", err)
	}
	return nil
}

// A secretSpec describes one secret of the installation.
type secretSpec struct {
	Name      string
	Help      string
	Generated int    // If not 0, init makes a random value of this many bytes.
	Podman    string // If not empty, init gives the value to podman under this name.
	// HostBound is true for a secret that belongs to one host, for
	// example the password that init generated for the database server
	// of this host. A backup has it. A restore does not load it.
	HostBound bool
}

// secrets lists all secrets. The command "secret set" accepts only these
// names.
var secrets = []secretSpec{
	{Name: "app-key", Help: "key of the service, made by init", Generated: 32, Podman: "example-app-key"},
	{Name: "registry-password", Help: "password of the registry user"},
	{Name: "release-token", Help: "token to read releases from the forge"},
}

// databases lists the databases that backup dumps and restore loads.
// The example service has none. reference/backup.md shows an entry and
// the unit lines for each engine.
var databases = []ctlkit.Database{}

// configFiles lists the files of the service that backup saves and
// restore writes, as paths below the config directory. The settings
// file and state.json are always in a backup.
var configFiles = []string{}

func (a *app) settingsPath() string { return filepath.Join(a.paths.Config, Prog+".yaml") }
func (a *app) statePath() string    { return filepath.Join(a.paths.State, "state.json") }
