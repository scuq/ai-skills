package ctlkit

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
)

// Level is the result of one check.
type Level string

// The levels of a check.
const (
	LevelOK   Level = "ok"
	LevelWarn Level = "warn" // The service works, but the operator must act.
	LevelFail Level = "fail" // The service does not work, or cannot be installed.
)

// Check is one line of a report.
type Check struct {
	Name   string `json:"name"`
	Level  Level  `json:"level"`
	Detail string `json:"detail"`
	Fix    string `json:"fix,omitempty"` // The command that corrects the problem
}

// Report is the result of doctor or status.
type Report struct {
	Checks []Check `json:"checks"`
}

// Add appends a check to the report.
func (r *Report) Add(name string, level Level, detail, fix string) {
	r.Checks = append(r.Checks, Check{Name: name, Level: level, Detail: detail, Fix: fix})
}

// Failed reports whether a check has the level fail.
func (r *Report) Failed() bool {
	for _, c := range r.Checks {
		if c.Level == LevelFail {
			return true
		}
	}
	return false
}

// Write writes the report as text, or as JSON if asJSON is true. The
// level is always a word. A report does not use color as the only signal.
func (r *Report) Write(w io.Writer, asJSON bool) error {
	if asJSON {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(struct {
			OK     bool    `json:"ok"`
			Checks []Check `json:"checks"`
		}{!r.Failed(), r.Checks})
	}
	for _, c := range r.Checks {
		fmt.Fprintf(w, "%-5s %-14s %s\n", strings.ToUpper(string(c.Level)), c.Name, c.Detail)
		if c.Fix != "" && c.Level != LevelOK {
			fmt.Fprintf(w, "%-5s %-14s fix: %s\n", "", "", c.Fix)
		}
	}
	return nil
}

// Err returns ErrProblems if a check failed.
func (r *Report) Err() error {
	if r.Failed() {
		return ErrProblems
	}
	return nil
}

// CheckHost adds the checks that each Quadlet installation needs: the
// user of the process, the podman version, the systemd manager, and, in
// the scope User, linger. Each failure names the command that corrects
// it, so that one run shows all work for the administrator.
func CheckHost(ctx context.Context, env *Env, scope Scope, r *Report) {
	if err := scope.Check(env); err != nil {
		r.Add("user", LevelFail, err.Error(), "")
	} else {
		r.Add("user", LevelOK, "the process has the correct user", "")
	}

	// Quadlet has pods and the option --replace of podman secret create
	// from podman 5.0.
	p := &Podman{Env: env}
	switch major, minor, err := p.Version(ctx); {
	case err != nil:
		r.Add("podman", LevelFail, err.Error(), "dnf install podman")
	case major < 5:
		r.Add("podman", LevelFail, fmt.Sprintf("version %d.%d, necessary is 5.0 or later", major, minor), "dnf upgrade podman")
	default:
		r.Add("podman", LevelOK, fmt.Sprintf("version %d.%d", major, minor), "")
	}

	sd := &Systemd{Env: env, Scope: scope}
	if _, err := sd.systemctl(ctx, "show", "--property", "Version"); err != nil {
		fix := ""
		if scope == User {
			// A login through su or sudo often has no XDG_RUNTIME_DIR.
			fix = "log in with ssh or machinectl shell, not with su"
		}
		r.Add("systemd", LevelFail, err.Error(), fix)
	} else {
		r.Add("systemd", LevelOK, "the manager answers", "")
	}

	if scope == User {
		user := env.Getenv("USER")
		out, err := env.Run(ctx, nil, "loginctl", "show-user", user, "--property", "Linger")
		switch {
		case err != nil:
			r.Add("linger", LevelWarn, err.Error(), "loginctl enable-linger "+user)
		case strings.TrimSpace(string(out)) != "Linger=yes":
			r.Add("linger", LevelFail, "off: the service stops at logout and does not start at boot", "loginctl enable-linger "+user)
		default:
			r.Add("linger", LevelOK, "on", "")
		}
	}
}
