package ctlkit

import (
	"errors"
	"fmt"
	"path/filepath"
)

// Scope says which systemd manager and which podman store a ctl binary
// uses. A project selects one scope and does not change it.
type Scope int

const (
	// User is the systemd manager of one unprivileged user, with rootless
	// podman. It is the default for a new project.
	User Scope = iota
	// System is the systemd manager of the host, with podman as root. Use
	// it only when the service needs a privilege that User cannot give.
	System
)

// Paths are the directories of one installation.
type Paths struct {
	Config  string // Settings, the registry auth file, the lock file
	Secrets string // The secret store
	State   string // state.json
	Units   string // Quadlet unit files
}

// Paths returns the directories for the program name. A value of dirEnv in
// the environment, for example EXAMPLECTL_CONFIG_DIR, replaces the config
// directory, and the state directory then lies below it.
func (s Scope) Paths(env *Env, name, dirEnv string) (Paths, error) {
	if dir := env.Getenv(dirEnv); dir != "" {
		return Paths{
			Config:  dir,
			Secrets: filepath.Join(dir, "secrets"),
			State:   filepath.Join(dir, "state"),
			Units:   s.unitDir(env),
		}, nil
	}
	if s == System {
		return Paths{
			Config:  filepath.Join("/etc", name),
			Secrets: filepath.Join("/etc", name, "secrets"),
			State:   filepath.Join("/var/lib", name),
			Units:   s.unitDir(env),
		}, nil
	}
	home, err := env.HomeDir()
	if err != nil {
		return Paths{}, fmt.Errorf("find the home directory: %w", err)
	}
	config := env.Getenv("XDG_CONFIG_HOME")
	if config == "" {
		config = filepath.Join(home, ".config")
	}
	state := env.Getenv("XDG_STATE_HOME")
	if state == "" {
		state = filepath.Join(home, ".local", "state")
	}
	return Paths{
		Config:  filepath.Join(config, name),
		Secrets: filepath.Join(config, name, "secrets"),
		State:   filepath.Join(state, name),
		Units:   s.unitDir(env),
	}, nil
}

func (s Scope) unitDir(env *Env) string {
	if s == System {
		return "/etc/containers/systemd"
	}
	config := env.Getenv("XDG_CONFIG_HOME")
	if config == "" {
		home, _ := env.HomeDir()
		config = filepath.Join(home, ".config")
	}
	return filepath.Join(config, "containers", "systemd")
}

// Check returns an error if the process has the wrong user for the scope.
func (s Scope) Check(env *Env) error {
	root := env.Euid() == 0
	switch {
	case s == User && root:
		return errors.New("do not run as root: the service belongs to an unprivileged user")
	case s == System && !root:
		return errors.New("run as root: the service belongs to the host")
	}
	return nil
}

// WantedBy returns the systemd target that starts the service at boot.
func (s Scope) WantedBy() string {
	if s == System {
		return "multi-user.target"
	}
	return "default.target"
}

// systemctl returns the arguments of a systemctl call in this scope.
func (s Scope) systemctl(args ...string) []string {
	if s == User {
		return append([]string{"--user"}, args...)
	}
	return args
}
