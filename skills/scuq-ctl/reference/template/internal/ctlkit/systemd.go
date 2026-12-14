package ctlkit

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"text/template"
)

// Systemd runs systemctl and journalctl in one scope.
type Systemd struct {
	Env   *Env
	Scope Scope
}

func (s *Systemd) systemctl(ctx context.Context, args ...string) (string, error) {
	out, err := s.Env.Run(ctx, nil, "systemctl", s.Scope.systemctl(args...)...)
	if err != nil {
		return strings.TrimSpace(string(out)), fmt.Errorf("systemctl %s: %w", strings.Join(args, " "), err)
	}
	return strings.TrimSpace(string(out)), nil
}

// DaemonReload makes systemd read the unit files again. The Quadlet
// generator runs at this moment and reports a unit that it cannot parse.
func (s *Systemd) DaemonReload(ctx context.Context) error {
	_, err := s.systemctl(ctx, "daemon-reload")
	return err
}

// Start starts the service. It first clears a failed state, which
// otherwise makes systemd refuse the start.
func (s *Systemd) Start(ctx context.Context, service string) error {
	s.systemctl(ctx, "reset-failed", service)
	_, err := s.systemctl(ctx, "start", service)
	return s.hint(err, service)
}

// Restart restarts the service.
func (s *Systemd) Restart(ctx context.Context, service string) error {
	s.systemctl(ctx, "reset-failed", service)
	_, err := s.systemctl(ctx, "restart", service)
	return s.hint(err, service)
}

// Stop stops the service.
func (s *Systemd) Stop(ctx context.Context, service string) error {
	_, err := s.systemctl(ctx, "stop", service)
	return err
}

// ActiveState returns the state of the service: "active", "inactive",
// "failed", "activating", or a different state word of systemd.
func (s *Systemd) ActiveState(ctx context.Context, service string) string {
	out, _ := s.systemctl(ctx, "is-active", service)
	if out == "" {
		return "unknown"
	}
	return out
}

// Logs shows the journal of the services. If follow is true, it does not
// return until the context ends.
func (s *Systemd) Logs(ctx context.Context, lines int, follow bool, services ...string) error {
	var args []string
	if s.Scope == User {
		args = append(args, "--user")
	}
	for _, svc := range services {
		args = append(args, "-u", svc)
	}
	args = append(args, "-n", fmt.Sprint(lines), "--no-pager")
	if follow {
		args = append(args, "-f")
	}
	return s.Env.Stream(ctx, "journalctl", args...)
}

func (s *Systemd) hint(err error, service string) error {
	if err == nil {
		return nil
	}
	user := ""
	if s.Scope == User {
		user = "--user "
	}
	return fmt.Errorf("%w. See: journalctl %s-u %s -n 50", err, user, service)
}

// Unit is one Quadlet unit file.
type Unit struct {
	Name string // The filename, for example "example.container"
	Text string
}

// Service returns the name of the systemd service that Quadlet makes
// from the unit file.
func (u Unit) Service() string {
	base, kind, _ := strings.Cut(u.Name, ".")
	if kind == "container" {
		return base + ".service"
	}
	return base + "-" + kind + ".service"
}

// RenderUnits renders each file NAME.tmpl in the directory dir of fsys
// with data and returns the units, sorted by name. A key that data does
// not have is an error.
//
// A rendered unit must not contain "${". Quadlet expands a variable when
// it parses the unit, before an EnvironmentFile loads, and gives an empty
// string without an error.
func RenderUnits(fsys fs.FS, dir string, data any) ([]Unit, error) {
	files, err := fs.Glob(fsys, dir+"/*.tmpl")
	if err != nil {
		return nil, err
	}
	sort.Strings(files)
	var units []Unit
	for _, f := range files {
		text, err := fs.ReadFile(fsys, f)
		if err != nil {
			return nil, err
		}
		t, err := template.New(f).Option("missingkey=error").Parse(string(text))
		if err != nil {
			return nil, err
		}
		var buf bytes.Buffer
		if err := t.Execute(&buf, data); err != nil {
			return nil, err
		}
		if strings.Contains(buf.String(), "${") {
			return nil, fmt.Errorf("%s: a unit must not contain ${...}", f)
		}
		name := strings.TrimSuffix(filepath.Base(f), ".tmpl")
		units = append(units, Unit{Name: name, Text: buf.String()})
	}
	return units, nil
}

// WriteUnits writes the units to dir and returns the units whose file
// changed. A unit has no secret, so the mode is 0644.
func WriteUnits(dir string, units []Unit) ([]Unit, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	var changed []Unit
	for _, u := range units {
		c, err := WriteFile(filepath.Join(dir, u.Name), []byte(u.Text), 0o644)
		if err != nil {
			return nil, err
		}
		if c {
			changed = append(changed, u)
		}
	}
	return changed, nil
}

// RemoveUnits removes the unit files from dir and returns the units that
// it removed.
func RemoveUnits(dir string, units []Unit) ([]Unit, error) {
	var removed []Unit
	for _, u := range units {
		err := os.Remove(filepath.Join(dir, u.Name))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return removed, err
		}
		removed = append(removed, u)
	}
	return removed, nil
}
