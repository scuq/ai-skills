package examplectl

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"examplectl/internal/ctlkit"
)

// The image label that holds the version of a release image.
const versionLabel = "org.opencontainers.image.version"

func (a *app) cmdUpdate(ctx context.Context, args []string) error {
	fs := ctlkit.NewFlagSet("update")
	check := fs.Bool("check", false, "")
	version := fs.String("version", "", "")
	noSelf := fs.Bool("no-self", false, "")
	// The old binary gives --handoff to the new binary. It is not in the
	// usage text.
	handoff := fs.Bool("handoff", false, "")
	pos, err := ctlkit.ParseFlags(fs, args)
	if err != nil {
		return err
	}
	if err := ctlkit.NoArgs("update", pos); err != nil {
		return err
	}
	if *version != "" && !ctlkit.IsVersion(*version) {
		return ctlkit.Usagef("--version %q: write vX.Y.Z", *version)
	}
	release, err := a.open(true)
	if err != nil {
		return err
	}
	defer release()
	if err := a.needInit(); err != nil {
		return err
	}
	store, err := a.openStore(ctx)
	if err != nil {
		return err
	}
	src, err := a.source(store)
	if err != nil {
		return err
	}
	tag := *version
	if tag == "" && src != nil {
		tags, err := src.Tags(ctx)
		if err != nil {
			return fmt.Errorf("list the releases: %w", err)
		}
		if tag, err = ctlkit.Newest(tags); err != nil {
			return err
		}
	}
	if *check {
		fmt.Fprintf(a.env.Out, "installed  %s %s, image %s\n", Prog, Version, a.state.Images["app"].Ref)
		if tag == "" {
			fmt.Fprintf(a.env.Out, "available  no release source: update pulls %s again\n", a.set.Image)
		} else {
			fmt.Fprintf(a.env.Out, "available  %s\n", tag)
		}
		return nil
	}

	// Replace the binary first, then let the new binary do the rest. The
	// service then gets the unit files of the version that it runs, not
	// of the version before.
	if *handoff {
		a.steps.Step(ctlkit.Changed, "%s is now %s", Prog, Version)
	} else if src != nil && tag != Version && !*noSelf {
		exe, err := ctlkit.SelfUpdate(ctx, a.env, src, Prog, tag)
		if err != nil {
			return err
		}
		release()
		return a.env.Stream(ctx, exe, "update", "--version", tag, "--handoff")
	}

	// Follow the release only if the configured tag is a version. A
	// moving tag such as "approved" stays, and update pulls it again.
	ref := a.set.Image
	_, current := ctlkit.SplitRef(ref)
	follows := tag != "" && ctlkit.IsVersion(current)
	if follows {
		ref = ctlkit.WithTag(ref, tag)
	}
	digest, err := a.pull(ctx, store, ref)
	if err != nil {
		return fmt.Errorf("%w. Nothing changed", err)
	}
	if follows {
		// A tag that the pipeline did not finish, or that points to a
		// different build, must not start.
		label, err := a.podman.Label(ctx, ref, versionLabel)
		if err != nil {
			return fmt.Errorf("%w. Nothing changed", err)
		}
		if strings.TrimPrefix(label, "v") != strings.TrimPrefix(tag, "v") {
			return fmt.Errorf("image %s has the label %s=%q, not %q. Nothing changed", ref, versionLabel, label, tag)
		}
	}
	// Save the data before the image changes. A new image can change
	// the schema, and then the image from before cannot read the data.
	if img := a.state.Images["app"]; len(databases) > 0 && (img.Ref != ref || img.Digest != digest) {
		if len(a.set.Backup.Recipients) == 0 {
			a.steps.Step(ctlkit.Warn, "no backup before the update: there is no backup key. Run: %s backup keygen --out KEYFILE", Prog)
		} else if err := a.backup(ctx, store, a.backupPath("pre-update"), 3); err != nil {
			return fmt.Errorf("%w. Nothing changed", err)
		}
	}
	if err := a.switchImage(ctx, ref, digest); err != nil {
		return err
	}
	a.steps.Result(a.env.Out)
	return nil
}

func (a *app) cmdRollback(ctx context.Context, args []string) error {
	pos, err := ctlkit.ParseFlags(ctlkit.NewFlagSet("rollback"), args)
	if err != nil {
		return err
	}
	if err := ctlkit.NoArgs("rollback", pos); err != nil {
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
	img := a.state.Images["app"]
	if img.Previous == "" {
		return errors.New("there is no image from before an update. Nothing changed")
	}
	store, err := a.openStore(ctx)
	if err != nil {
		return err
	}
	// The old image is possibly no longer in the local store.
	if _, err := a.pull(ctx, store, ctlkit.PinnedRef(img.PreviousRef, img.Previous)); err != nil {
		return fmt.Errorf("%w. Nothing changed", err)
	}
	if err := a.switchImage(ctx, img.PreviousRef, img.Previous); err != nil {
		return err
	}
	a.steps.Result(a.env.Out)
	return nil
}

// source returns the release source of the settings, or nil if the
// settings have none.
func (a *app) source(store *ctlkit.Store) (ctlkit.Source, error) {
	r := a.set.Release
	if r.Forge == "" {
		return nil, nil
	}
	token, err := store.Get("release-token")
	if err != nil && !errors.Is(err, ctlkit.ErrNoSecret) {
		return nil, err
	}
	if r.Forge == "github" {
		return &ctlkit.GitHub{HTTP: a.env.HTTP, URL: r.URL, Repo: r.Project, Token: token}, nil
	}
	if token == nil {
		return nil, fmt.Errorf("the release token is not set. Run: %s secret set release-token", Prog)
	}
	return &ctlkit.GitLab{HTTP: a.env.HTTP, URL: r.URL, Project: r.Project, Package: Name, User: r.User, Token: token}, nil
}

// switchImage makes the service run the image ref at digest. If the
// service does not answer after the restart, switchImage puts the image
// from before back and returns an error.
func (a *app) switchImage(ctx context.Context, ref, digest string) error {
	old, oldSet := a.state.Images["app"], a.set
	if old.Ref == ref && old.Digest == digest {
		a.steps.Step(ctlkit.Kept, "image %s at %s is the newest", ref, digest)
		return nil
	}
	a.state.Pin("app", ref, digest)
	a.set.Image = ref
	a.steps.Step(ctlkit.Changed, "image %s pinned at %s", ref, digest)
	err := a.apply(ctx)
	if err == nil {
		return nil
	}
	a.steps.Step(ctlkit.Warn, "the new image does not work: %v", err)
	images := a.state.Images
	images["app"] = old
	a.set = oldSet
	if rbErr := a.apply(ctx); rbErr != nil {
		return fmt.Errorf("update failed: %w. The rollback to %s also failed: %v", err, old.Digest, rbErr)
	}
	return fmt.Errorf("update failed: %w. The service runs the image from before, %s", err, old.Digest)
}

// apply writes the settings, the unit files, and the state, and restarts
// the service.
func (a *app) apply(ctx context.Context) error {
	if _, err := ctlkit.SaveYAML(a.settingsPath(), settingsHeader, a.set); err != nil {
		return err
	}
	if _, err := a.writeUnits(); err != nil {
		return err
	}
	a.state.Updated = a.env.Now().UTC()
	if err := ctlkit.SaveState(a.statePath(), a.state); err != nil {
		return err
	}
	if err := a.systemd.DaemonReload(ctx); err != nil {
		return err
	}
	return a.startService(ctx, true)
}
