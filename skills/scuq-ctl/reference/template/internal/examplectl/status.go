package examplectl

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"examplectl/internal/ctlkit"
)

// cmdStatus implements status and doctor. status shows the service.
// doctor also checks the host and the files of the installation.
func (a *app) cmdStatus(ctx context.Context, args []string, doctor bool) error {
	name := "status"
	if doctor {
		name = "doctor"
	}
	fs := ctlkit.NewFlagSet(name)
	asJSON := fs.Bool("json", false, "")
	pos, err := ctlkit.ParseFlags(fs, args)
	if err != nil {
		return err
	}
	if err := ctlkit.NoArgs(name, pos); err != nil {
		return err
	}
	if _, err := a.open(false); err != nil {
		return err
	}
	var r ctlkit.Report
	if doctor {
		ctlkit.CheckHost(ctx, a.env, scope, &r)
		a.checkFiles(&r)
	}
	a.checkService(ctx, &r)
	if err := r.Write(a.env.Out, *asJSON); err != nil {
		return err
	}
	return r.Err()
}

// checkService adds the checks of the running service.
func (a *app) checkService(ctx context.Context, r *ctlkit.Report) {
	r.Add("version", ctlkit.LevelOK, Prog+" "+Version, "")
	if !a.found {
		r.Add("install", ctlkit.LevelFail, Name+" is not installed", Prog+" init")
		return
	}
	img := a.state.Images["app"]
	r.Add("image", ctlkit.LevelOK, fmt.Sprintf("%s at %s", img.Ref, img.Digest), "")

	svc := appService()
	if state := a.systemd.ActiveState(ctx, svc); state != "active" {
		r.Add("service", ctlkit.LevelFail, fmt.Sprintf("%s is %s", svc, state), Prog+" up")
		return
	}
	r.Add("service", ctlkit.LevelOK, svc+" is active", "")

	// One probe, not a wait: status must answer in seconds.
	if err := ctlkit.WaitHTTP(ctx, a.env, a.healthURL(), 0); err != nil {
		r.Add("health", ctlkit.LevelFail, err.Error(), Prog+" logs")
		return
	}
	r.Add("health", ctlkit.LevelOK, a.healthURL()+" answers", "")
}

// checkFiles adds the checks of the files that init writes.
func (a *app) checkFiles(r *ctlkit.Report) {
	if !a.found {
		return
	}
	// A secret file that other users can read is a failure, also when
	// the content is encrypted.
	entries, _ := os.ReadDir(a.paths.Secrets)
	open := 0
	for _, e := range entries {
		if info, err := e.Info(); err == nil && info.Mode().Perm()&0o077 != 0 {
			open++
		}
	}
	if open > 0 {
		r.Add("secrets", ctlkit.LevelFail, fmt.Sprintf("%d files in %s are open to other users", open, a.paths.Secrets),
			"chmod -R go= "+a.paths.Secrets)
	} else {
		r.Add("secrets", ctlkit.LevelOK, fmt.Sprintf("%d files, none open to other users", len(entries)), "")
	}

	// The key of the store as a text file is a warning: a copy of the
	// config directory then has the key and the secrets.
	switch {
	case fileExists(filepath.Join(a.paths.Secrets, "identity.cred")):
		r.Add("secret key", ctlkit.LevelOK, "encrypted by systemd-creds", "")
	case fileExists(filepath.Join(a.paths.Secrets, ".identity")):
		r.Add("secret key", ctlkit.LevelWarn, "a text file next to the secrets", Prog+" secret rekey")
	}
	if len(a.set.Backup.Recipients) == 0 {
		r.Add("backup key", ctlkit.LevelWarn, "none: backup and the backup before an update do not work", Prog+" backup keygen --out KEYFILE")
	} else {
		r.Add("backup key", ctlkit.LevelOK, fmt.Sprintf("%d recipients", len(a.set.Backup.Recipients)), "")
	}

	// A unit file that differs from the settings shows a change by hand,
	// or settings that init did not apply.
	units, err := a.units()
	if err != nil {
		r.Add("units", ctlkit.LevelFail, err.Error(), "")
		return
	}
	for _, u := range units {
		have, err := os.ReadFile(filepath.Join(a.paths.Units, u.Name))
		if err != nil || string(have) != u.Text {
			r.Add("units", ctlkit.LevelWarn, u.Name+" is not as the settings say", Prog+" init")
			return
		}
	}
	r.Add("units", ctlkit.LevelOK, fmt.Sprintf("%d unit files are as the settings say", len(units)), "")
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}
