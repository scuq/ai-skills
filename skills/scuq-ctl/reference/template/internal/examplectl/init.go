package examplectl

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"time"

	"examplectl/internal/ctlkit"
)

// The time that the service gets to answer after a start.
const healthTimeout = 90 * time.Second

func (a *app) cmdInit(ctx context.Context, args []string) error {
	fs := ctlkit.NewFlagSet("init")
	in := Settings{}
	fs.StringVar(&in.Image, "image", "", "")
	fs.StringVar(&in.Listen, "listen", "", "")
	fs.StringVar(&in.Registry.Host, "registry", "", "")
	fs.StringVar(&in.Registry.User, "registry-user", "", "")
	fs.StringVar(&in.Release.Forge, "release-forge", "", "")
	fs.StringVar(&in.Release.URL, "release-url", "", "")
	fs.StringVar(&in.Release.Project, "release-project", "", "")
	fs.StringVar(&in.Release.User, "release-user", "", "")
	passwordStdin := fs.Bool("registry-password-stdin", false, "")
	noStart := fs.Bool("no-start", false, "")
	pos, err := ctlkit.ParseFlags(fs, args)
	if err != nil {
		return err
	}
	if err := ctlkit.NoArgs("init", pos); err != nil {
		return err
	}
	release, err := a.open(true)
	if err != nil {
		return err
	}
	defer release()

	// Only a flag that the operator typed changes a setting. A flag with
	// an empty value clears the setting.
	for name, dst := range map[string]struct{ to, from *string }{
		"image":           {&a.set.Image, &in.Image},
		"listen":          {&a.set.Listen, &in.Listen},
		"registry":        {&a.set.Registry.Host, &in.Registry.Host},
		"registry-user":   {&a.set.Registry.User, &in.Registry.User},
		"release-forge":   {&a.set.Release.Forge, &in.Release.Forge},
		"release-url":     {&a.set.Release.URL, &in.Release.URL},
		"release-project": {&a.set.Release.Project, &in.Release.Project},
		"release-user":    {&a.set.Release.User, &in.Release.User},
	} {
		if ctlkit.Given(fs)[name] {
			*dst.to = *dst.from
		}
	}
	if err := a.set.Check(); err != nil {
		return err
	}

	// Check the host before the first change. A host that is not ready
	// must fail here, with all problems in one report, and not later with
	// a container that does not start.
	var report ctlkit.Report
	ctlkit.CheckHost(ctx, a.env, scope, &report)
	if report.Failed() {
		report.Write(a.env.Err, false)
		return errors.New("the host is not ready. Nothing changed")
	}

	store, err := a.openStore(ctx)
	if err != nil {
		return err
	}
	if *passwordStdin {
		if err := a.setSecret(store, "registry-password"); err != nil {
			return err
		}
	}
	if err := a.converge(ctx, store, !*noStart); err != nil {
		return err
	}
	a.steps.Result(a.env.Out)
	return nil
}

// converge makes the host match the settings: secrets, image, unit
// files, and, if start is true, the running service. Each step compares
// before it writes, so a second run changes nothing.
func (a *app) converge(ctx context.Context, store *ctlkit.Store, start bool) error {
	// Image first: a reference that the registry does not have must fail
	// before the first write. Pull only when the reference is new. A
	// moving tag such as "approved" changes on the registry, and only
	// update follows it.
	if img := a.state.Images["app"]; img.Ref != a.set.Image || img.Digest == "" {
		digest, err := a.pull(ctx, store, a.set.Image)
		if err != nil {
			return fmt.Errorf("%w. Nothing changed", err)
		}
		a.state.Pin("app", a.set.Image, digest)
		a.steps.Step(ctlkit.Changed, "image %s pinned at %s", a.set.Image, digest)
	} else {
		a.steps.Step(ctlkit.Kept, "image %s pinned at %s", img.Ref, img.Digest)
	}

	changed, err := ctlkit.SaveYAML(a.settingsPath(), settingsHeader, a.set)
	if err != nil {
		return err
	}
	a.step(changed, "settings %s", a.settingsPath())

	// Secrets: make the generated ones, then give podman the ones that a
	// container reads.
	restart := false
	for _, spec := range secrets {
		if spec.Generated > 0 {
			_, created, err := store.Ensure(spec.Name, spec.Generated)
			if err != nil {
				return err
			}
			if created {
				a.steps.Step(ctlkit.Created, "secret %s", spec.Name)
			}
		}
		if spec.Podman == "" {
			continue
		}
		value, err := store.Get(spec.Name)
		if err != nil {
			return fmt.Errorf("%w. Run: %s secret set %s", err, Prog, spec.Name)
		}
		changed, err := a.podman.PutSecret(ctx, spec.Podman, value)
		if err != nil {
			return err
		}
		a.step(changed, "podman secret %s", spec.Podman)
		restart = restart || changed
	}

	unitsChanged, err := a.writeUnits()
	if err != nil {
		return err
	}
	restart = restart || unitsChanged

	// Save the state before a service starts. If the start fails, the
	// next run and the command status know what the host has.
	a.state.Updated = a.env.Now().UTC()
	if !a.found || a.steps.Changed() {
		if err := ctlkit.SaveState(a.statePath(), a.state); err != nil {
			return err
		}
		a.found = true
	}
	if unitsChanged {
		if err := a.systemd.DaemonReload(ctx); err != nil {
			return err
		}
	}
	if !start {
		a.steps.Step(ctlkit.Note, "service not started. Run: %s up", Prog)
		return nil
	}
	return a.startService(ctx, restart)
}

// step writes "changed" or "kept" for a thing.
func (a *app) step(changed bool, format string, args ...any) {
	state := ctlkit.Kept
	if changed {
		state = ctlkit.Changed
	}
	a.steps.Step(state, format, args...)
}

// pull logs in to the registry if the settings name a user, pulls ref,
// and returns its digest.
func (a *app) pull(ctx context.Context, store *ctlkit.Store, ref string) (string, error) {
	if a.set.Registry.User != "" {
		password, err := store.Get("registry-password")
		if err != nil {
			return "", fmt.Errorf("%w. Run: %s secret set registry-password", err, Prog)
		}
		if err := a.podman.Login(ctx, a.set.Registry.Host, a.set.Registry.User, password); err != nil {
			return "", err
		}
		a.steps.Step(ctlkit.OK, "login to %s as %s", a.set.Registry.Host, a.set.Registry.User)
	}
	if err := a.podman.Pull(ctx, ref); err != nil {
		return "", err
	}
	return a.podman.Digest(ctx, ref)
}

// writeUnits writes the unit files and reports whether one changed.
func (a *app) writeUnits() (bool, error) {
	units, err := a.units()
	if err != nil {
		return false, err
	}
	changed, err := ctlkit.WriteUnits(a.paths.Units, units)
	if err != nil {
		return false, err
	}
	for _, u := range changed {
		a.steps.Step(ctlkit.Changed, "unit %s", u.Name)
	}
	if len(changed) == 0 {
		a.steps.Step(ctlkit.Kept, "%d units in %s", len(units), a.paths.Units)
	}
	return len(changed) > 0, nil
}

// startService starts the service, or restarts it if restart is true
// and it runs. Then it waits for a healthy answer.
func (a *app) startService(ctx context.Context, restart bool) error {
	svc := appService()
	switch active := a.systemd.ActiveState(ctx, svc) == "active"; {
	case !active:
		if err := a.systemd.Start(ctx, svc); err != nil {
			return err
		}
		a.steps.Step(ctlkit.Started, "%s", svc)
	case restart:
		if err := a.systemd.Restart(ctx, svc); err != nil {
			return err
		}
		a.steps.Step(ctlkit.Restarted, "%s", svc)
	default:
		a.steps.Step(ctlkit.Kept, "%s runs", svc)
	}
	if err := ctlkit.WaitHTTP(ctx, a.env, a.healthURL(), healthTimeout); err != nil {
		return fmt.Errorf("%w. See: %s logs", err, Prog)
	}
	a.steps.Step(ctlkit.OK, "%s answers", a.healthURL())
	return nil
}

// setSecret reads one line from standard input and stores it as the
// secret name.
func (a *app) setSecret(store *ctlkit.Store, name string) error {
	line, err := ctlkit.ReadLine(a.env.In)
	if err != nil {
		return err
	}
	if line == "" {
		return ctlkit.Usagef("secret %s: standard input is empty", name)
	}
	if old, err := store.Get(name); err == nil && bytes.Equal(old, []byte(line)) {
		a.steps.Step(ctlkit.Kept, "secret %s", name)
		return nil
	}
	if err := store.Set(name, []byte(line)); err != nil {
		return err
	}
	a.steps.Step(ctlkit.Changed, "secret %s", name)
	return nil
}
