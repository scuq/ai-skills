package examplectl

import (
	"context"
	"fmt"
	"slices"
	"text/tabwriter"

	"examplectl/internal/ctlkit"
)

const secretUsage = "usage: examplectl secret set NAME | list | delete NAME | rekey"

func (a *app) cmdSecret(ctx context.Context, args []string) error {
	pos, err := ctlkit.ParseFlags(ctlkit.NewFlagSet("secret"), args)
	if err != nil {
		return err
	}
	if len(pos) == 0 {
		return ctlkit.Usagef("%s", secretUsage)
	}
	sub, pos := pos[0], pos[1:]
	want := map[string]int{"set": 1, "delete": 1, "list": 0, "rekey": 0}
	if n, ok := want[sub]; !ok || len(pos) != n {
		return ctlkit.Usagef("%s", secretUsage)
	}
	release, err := a.open(true)
	if err != nil {
		return err
	}
	defer release()
	store, err := a.openStore(ctx)
	if err != nil {
		return err
	}

	switch sub {
	case "list":
		have, err := store.List()
		if err != nil {
			return err
		}
		w := tabwriter.NewWriter(a.env.Out, 0, 0, 2, ' ', 0)
		fmt.Fprintln(w, "NAME\tSTATE\tUSE")
		for _, spec := range secrets {
			state := "not set"
			if slices.Contains(have, spec.Name) {
				state = "set"
			}
			fmt.Fprintf(w, "%s\t%s\t%s\n", spec.Name, state, spec.Help)
		}
		return w.Flush()
	case "rekey":
		n, err := store.Rekey(ctx)
		if err != nil {
			return err
		}
		a.steps.Step(ctlkit.Changed, "new identity, %d secrets encrypted again", n)
		return nil
	}

	name := pos[0]
	i := slices.IndexFunc(secrets, func(s secretSpec) bool { return s.Name == name })
	if i < 0 {
		return ctlkit.Usagef("unknown secret %q. See: %s secret list", name, Prog)
	}
	if sub == "delete" {
		removed, err := store.Delete(name)
		if err != nil {
			return err
		}
		if removed {
			a.steps.Step(ctlkit.Removed, "secret %s", name)
		} else {
			a.steps.Step(ctlkit.Kept, "secret %s is not set", name)
		}
		return nil
	}
	if err := a.setSecret(store, name); err != nil {
		return err
	}
	if secrets[i].Podman != "" {
		a.steps.Step(ctlkit.Note, "the service gets the new value at the next: %s init", Prog)
	}
	return nil
}
