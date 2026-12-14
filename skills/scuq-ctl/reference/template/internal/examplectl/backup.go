package examplectl

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"

	"filippo.io/age"

	"examplectl/internal/ctlkit"
)

func (a *app) cmdBackup(ctx context.Context, args []string) error {
	fs := ctlkit.NewFlagSet("backup")
	out := fs.String("out", "", "")
	pos, err := ctlkit.ParseFlags(fs, args)
	if err != nil {
		return err
	}
	keygen := len(pos) == 1 && pos[0] == "keygen"
	if len(pos) > 0 && !keygen {
		return ctlkit.Usagef("backup takes no argument other than keygen: %q", pos[0])
	}
	if keygen && *out == "" {
		return ctlkit.Usagef("backup keygen: --out KEYFILE is necessary")
	}
	release, err := a.open(true)
	if err != nil {
		return err
	}
	defer release()
	if keygen {
		return a.backupKeygen(*out)
	}
	if err := a.needInit(); err != nil {
		return err
	}
	store, err := a.openStore(ctx)
	if err != nil {
		return err
	}
	if *out == "" {
		*out = a.backupPath(Name)
	}
	return a.backup(ctx, store, *out, 0)
}

// backupKeygen makes a key pair for backups. The private key goes to
// the file path, which the operator moves to a different place. The
// public key goes into the settings.
func (a *app) backupKeygen(path string) error {
	id, err := age.GenerateX25519Identity()
	if err != nil {
		return err
	}
	if _, err := os.Stat(path); err == nil {
		return fmt.Errorf("%s exists. Nothing changed", path)
	}
	text := fmt.Sprintf("# Backup key of %s. Public key: %s\n%s\n", Name, id.Recipient(), id)
	if _, err := ctlkit.WriteFile(path, []byte(text), 0o600); err != nil {
		return err
	}
	a.steps.Step(ctlkit.Created, "backup key %s", path)
	a.set.Backup.Recipients = append(a.set.Backup.Recipients, id.Recipient().String())
	if _, err := ctlkit.SaveYAML(a.settingsPath(), settingsHeader, a.set); err != nil {
		return err
	}
	a.steps.Step(ctlkit.Changed, "settings: backup recipient %s", id.Recipient())
	a.steps.Step(ctlkit.Note, "move %s to a safe place that is not this host. Without it, no backup can be loaded", path)
	return nil
}

// The end of a backup filename: a hyphen, the time, and the extension.
const backupSuffix = "-20060102T150405Z.tar.age"

// backupPath returns the path of a new backup file in the state
// directory. The time in the name makes the files sort by age.
func (a *app) backupPath(prefix string) string {
	return filepath.Join(a.paths.State, "backups", prefix+a.env.Now().UTC().Format(backupSuffix))
}

// backup writes one encrypted archive to dest. The archive has:
//
//	ctl/settings.yaml, ctl/state.json  what init needs to build the host again
//	files/PATH                         each file of the list configFiles
//	secrets/NAME                       each secret of the store, as its value
//	db/NAME                            the dump of each database
//
// The archive has the secret values, not the files of the store and not
// the key of the store. That key belongs to this host: systemd-creds
// binds it to the host, so a different host cannot use it. A restore
// encrypts the values again, with the key of the host that it runs on.
// The key that opens a backup is the private backup key, which is not
// on the host.
//
// If keep is not 0, backup then removes all files with the same prefix
// in the same directory other than the newest keep.
func (a *app) backup(ctx context.Context, store *ctlkit.Store, dest string, keep int) error {
	to, err := ctlkit.ParseRecipients(a.set.Backup.Recipients)
	if err != nil {
		return fmt.Errorf("%w. Run: %s backup keygen --out KEYFILE", err, Prog)
	}
	if err := ctlkit.EnsureDir(filepath.Dir(dest), 0o700); err != nil {
		return err
	}
	// The dumps wait in this directory until the archive has them. It
	// lies in the state directory, which only the owner can read.
	spool, err := os.MkdirTemp(a.paths.State, ".spool-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(spool)

	var ar ctlkit.Archive
	m := ctlkit.Manifest{Service: Name, Version: Version, Created: a.env.Now().UTC(), Images: a.state.Images}
	ar.AddFile("ctl/settings.yaml", a.settingsPath())
	ar.AddFile("ctl/state.json", a.statePath())
	for _, rel := range configFiles {
		ar.AddFile("files/"+rel, filepath.Join(a.paths.Config, rel))
	}
	names, err := store.List()
	if err != nil {
		return err
	}
	for _, name := range names {
		value, err := store.Get(name)
		if err != nil {
			return err
		}
		ar.Add("secrets/"+name, value)
	}
	for _, db := range databases {
		version, err := db.Version(ctx, a.env)
		if err != nil {
			return err
		}
		path := filepath.Join(spool, db.Name)
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			return err
		}
		err = db.Dump(ctx, a.env, f)
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return err
		}
		ar.AddFile("db/"+db.Name, path)
		m.Databases = append(m.Databases, ctlkit.DumpInfo{Name: db.Name, Engine: db.Engine, Version: version})
		a.steps.Step(ctlkit.OK, "dump of the database %s, %s %s", db.Name, db.Engine, version)
	}
	if err := ar.Write(dest, to, m); err != nil {
		return err
	}
	a.steps.Step(ctlkit.Created, "backup %s: %d secrets, %d databases, %d config files",
		dest, len(names), len(databases), len(configFiles))

	if keep > 0 {
		// backupPath made dest: PREFIX-TIME.tar.age.
		base := filepath.Base(dest)
		prefix := base[:max(0, len(base)-len(backupSuffix))]
		old, _ := filepath.Glob(filepath.Join(filepath.Dir(dest), prefix+"-*.tar.age"))
		sort.Strings(old)
		for _, f := range old[:max(0, len(old)-keep)] {
			if err := os.Remove(f); err != nil {
				return err
			}
			a.steps.Step(ctlkit.Removed, "old backup %s", f)
		}
	}
	return nil
}

func (a *app) cmdRestore(ctx context.Context, args []string) error {
	fs := ctlkit.NewFlagSet("restore")
	keyFile := fs.String("identity-file", "", "")
	check := fs.Bool("check", false, "")
	yes := fs.Bool("yes", false, "")
	pos, err := ctlkit.ParseFlags(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 1 || *keyFile == "" {
		return ctlkit.Usagef("usage: %s restore FILE --identity-file KEYFILE [--check] [--yes]", Prog)
	}
	release, err := a.open(true)
	if err != nil {
		return err
	}
	defer release()
	// A restore loads into the databases of an installation that runs.
	// To build a lost host again, run init first, then restore.
	if err := a.needInit(); err != nil {
		return err
	}
	ids, err := ctlkit.ReadIdentities(*keyFile)
	if err != nil {
		return err
	}

	// Decrypt and check the complete archive before the first change.
	spool, err := os.MkdirTemp(a.paths.State, ".spool-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(spool)
	m, err := ctlkit.Extract(pos[0], ids, spool)
	if err != nil {
		return fmt.Errorf("%w. Nothing changed", err)
	}
	if err := a.checkManifest(ctx, m); err != nil {
		return fmt.Errorf("%w. Nothing changed", err)
	}
	a.steps.Step(ctlkit.OK, "archive of %s from %s, made by %s %s: %d files, all complete",
		m.Service, m.Created.Format("2006-01-02 15:04 MST"), Prog, m.Version, len(m.Entries))
	if img := m.Images["app"]; img.Digest != a.state.Images["app"].Digest {
		a.steps.Step(ctlkit.Note, "the archive comes from the image %s, and the host has %s", img.Digest, a.state.Images["app"].Digest)
	}
	if *check {
		a.steps.Step(ctlkit.Note, "--check: nothing changed")
		return nil
	}
	err = ctlkit.Confirm(a.env, *yes, Name, fmt.Sprintf(
		"This replaces the databases, the config files, and the secrets of %s with the archive from %s.",
		Name, m.Created.Format("2006-01-02 15:04 MST")))
	if err != nil {
		return err
	}
	store, err := a.openStore(ctx)
	if err != nil {
		return err
	}

	// Save what the host has now. Only PostgreSQL loads in one
	// transaction. A failed load of a different engine leaves a part of
	// the new data, and this file is then the way back.
	before := ""
	if len(a.set.Backup.Recipients) > 0 {
		before = a.backupPath("pre-restore")
		if err := a.backup(ctx, store, before, 3); err != nil {
			return fmt.Errorf("%w. Nothing changed", err)
		}
	} else {
		a.steps.Step(ctlkit.Warn, "no backup of the data from before: there is no backup key")
	}

	// The service must not write while the data changes.
	svc := appService()
	if a.systemd.ActiveState(ctx, svc) == "active" {
		if err := a.systemd.Stop(ctx, svc); err != nil {
			return err
		}
		a.steps.Step(ctlkit.Stopped, "%s", svc)
	}
	if err := a.restoreFiles(store, spool); err != nil {
		return err
	}
	for _, db := range databases {
		f, err := os.Open(filepath.Join(spool, "db", db.Name))
		if err != nil {
			return err
		}
		err = db.Load(ctx, a.env, f)
		f.Close()
		if err != nil {
			hint := "The database has its data from before"
			if !db.Transactional() {
				hint = "The database possibly has a part of the new data"
			}
			if before != "" {
				hint += ". The backup from before is " + before
			}
			return fmt.Errorf("%w. %s. The service is stopped", err, hint)
		}
		a.steps.Step(ctlkit.Changed, "database %s loaded", db.Name)
	}

	// converge gives podman the loaded secrets and starts the service.
	if err := a.converge(ctx, store, true); err != nil {
		return err
	}
	a.steps.Result(a.env.Out)
	return nil
}

// checkManifest returns an error if the archive does not fit this
// installation.
func (a *app) checkManifest(ctx context.Context, m ctlkit.Manifest) error {
	if m.Service != Name {
		return fmt.Errorf("the archive is from the service %q, not %q", m.Service, Name)
	}
	var errs []error
	for _, db := range databases {
		i := slices.IndexFunc(m.Databases, func(d ctlkit.DumpInfo) bool { return d.Name == db.Name })
		if i < 0 {
			errs = append(errs, fmt.Errorf("the archive has no dump of the database %s", db.Name))
			continue
		}
		dump := m.Databases[i]
		if dump.Engine != db.Engine {
			errs = append(errs, fmt.Errorf("database %s: the dump is from %s, and the server is %s", db.Name, dump.Engine, db.Engine))
			continue
		}
		server, err := db.Version(ctx, a.env)
		if err == nil {
			err = db.CanLoad(dump.Version, server)
		}
		if err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// restoreFiles loads the secrets and the config files from the
// extracted archive in the directory spool.
func (a *app) restoreFiles(store *ctlkit.Store, spool string) error {
	for _, spec := range secrets {
		value, err := os.ReadFile(filepath.Join(spool, "secrets", spec.Name))
		switch {
		case errors.Is(err, os.ErrNotExist):
			continue
		case err != nil:
			return err
		case spec.HostBound:
			a.steps.Step(ctlkit.Kept, "secret %s belongs to this host", spec.Name)
			continue
		}
		if old, err := store.Get(spec.Name); err == nil && bytes.Equal(old, value) {
			a.steps.Step(ctlkit.Kept, "secret %s", spec.Name)
			continue
		}
		if err := store.Set(spec.Name, value); err != nil {
			return err
		}
		a.steps.Step(ctlkit.Changed, "secret %s", spec.Name)
	}
	for _, rel := range configFiles {
		data, err := os.ReadFile(filepath.Join(spool, "files", rel))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		dest := filepath.Join(a.paths.Config, rel)
		if err := os.MkdirAll(filepath.Dir(dest), 0o700); err != nil {
			return err
		}
		changed, err := ctlkit.WriteFile(dest, data, 0o600)
		if err != nil {
			return err
		}
		a.step(changed, "config file %s", dest)
	}
	return nil
}
