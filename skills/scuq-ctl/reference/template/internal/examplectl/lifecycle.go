package examplectl

import (
	"context"
	"fmt"
	"os"

	"examplectl/internal/ctlkit"
)

func (a *app) cmdService(ctx context.Context, cmd string, args []string) error {
	pos, err := ctlkit.ParseFlags(ctlkit.NewFlagSet(cmd), args)
	if err != nil {
		return err
	}
	if err := ctlkit.NoArgs(cmd, pos); err != nil {
		return err
	}
	release, err := a.open(true)
	if err != nil {
		return err
	}
	defer release()
	if err := a.needInit(); err != nil {
		return err
	}
	svc := appService()
	switch cmd {
	case "up":
		return a.startService(ctx, false)
	case "restart":
		return a.startService(ctx, true)
	}
	if a.systemd.ActiveState(ctx, svc) != "active" {
		a.steps.Step(ctlkit.Kept, "%s does not run", svc)
		return nil
	}
	if err := a.systemd.Stop(ctx, svc); err != nil {
		return err
	}
	a.steps.Step(ctlkit.Stopped, "%s", svc)
	return nil
}

func (a *app) cmdLogs(ctx context.Context, args []string) error {
	fs := ctlkit.NewFlagSet("logs")
	follow := fs.Bool("f", false, "")
	lines := fs.Int("n", 200, "")
	pos, err := ctlkit.ParseFlags(fs, args)
	if err != nil {
		return err
	}
	if err := ctlkit.NoArgs("logs", pos); err != nil {
		return err
	}
	if _, err := a.open(false); err != nil {
		return err
	}
	return a.systemd.Logs(ctx, *lines, *follow, appService())
}

func (a *app) cmdUninstall(ctx context.Context, args []string) error {
	fs := ctlkit.NewFlagSet("uninstall")
	purge := fs.Bool("purge", false, "")
	yes := fs.Bool("yes", false, "")
	pos, err := ctlkit.ParseFlags(fs, args)
	if err != nil {
		return err
	}
	if err := ctlkit.NoArgs("uninstall", pos); err != nil {
		return err
	}
	release, err := a.open(true)
	if err != nil {
		return err
	}
	defer release()
	if *purge {
		err := ctlkit.Confirm(a.env, *yes, Name, fmt.Sprintf(
			"This removes the data volume, the secrets, and the settings of %s. There is no way back.", Name))
		if err != nil {
			return err
		}
	}

	svc := appService()
	if a.systemd.ActiveState(ctx, svc) == "active" {
		if err := a.systemd.Stop(ctx, svc); err != nil {
			return err
		}
		a.steps.Step(ctlkit.Stopped, "%s", svc)
	}
	units, err := ctlkit.RenderUnits(templates, "templates", map[string]string{
		"Prog": Prog, "Image": "", "Listen": "", "WantedBy": "",
	})
	if err != nil {
		return err
	}
	removed, err := ctlkit.RemoveUnits(a.paths.Units, units)
	if err != nil {
		return err
	}
	for _, u := range removed {
		a.steps.Step(ctlkit.Removed, "unit %s", u.Name)
	}
	if len(removed) > 0 {
		if err := a.systemd.DaemonReload(ctx); err != nil {
			return err
		}
	}
	if !*purge {
		a.steps.Step(ctlkit.Note, "kept the data volume, the secrets, and %s. Remove them with --purge", a.paths.Config)
		return nil
	}

	var podSecrets []string
	for _, spec := range secrets {
		if spec.Podman != "" {
			podSecrets = append(podSecrets, spec.Podman)
		}
	}
	for _, object := range []struct {
		kind  string
		names []string
	}{{"secret", podSecrets}, {"volume", []string{"example-data"}}, {"network", []string{"example"}}} {
		removed, err := a.podman.Remove(ctx, object.kind, object.names...)
		if err != nil {
			return err
		}
		for _, n := range removed {
			a.steps.Step(ctlkit.Removed, "%s %s", object.kind, n)
		}
	}
	for _, dir := range []string{a.paths.State, a.paths.Config} {
		if err := os.RemoveAll(dir); err != nil {
			return err
		}
		a.steps.Step(ctlkit.Removed, "%s", dir)
	}
	return nil
}
