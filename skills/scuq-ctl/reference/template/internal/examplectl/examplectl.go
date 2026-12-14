// Package examplectl implements the commands of the examplectl binary.
//
// To make a ctl binary for a different project, replace this package and
// keep the package ctlkit.
package examplectl

import (
	"context"
	"embed"
	"errors"
	"flag"
	"fmt"
	"os/signal"
	"path/filepath"
	"syscall"

	"examplectl/internal/ctlkit"
)

// The names of this project.
const (
	Prog    = "examplectl"            // The binary
	Name    = "example"               // The service, and the name of the directories
	dirEnv  = "EXAMPLECTL_CONFIG_DIR" // Replaces the config directory
	scope   = ctlkit.User             // See ctlkit.Scope
	appUnit = "example.container"     // The unit that update restarts
)

// Version is the version of the binary. The command main sets it.
var Version = "dev"

//go:embed templates/*.tmpl
var templates embed.FS

const usage = `examplectl - install, update, and operate the example service

Usage:
  examplectl init [--image REF] [--listen HOST:PORT]
                  [--registry HOST --registry-user USER [--registry-password-stdin]]
                  [--release-forge gitlab|github --release-url URL
                   --release-project PATH [--release-user USER]]
                  [--no-start]
  examplectl up | down | restart
  examplectl status [--json]
  examplectl doctor [--json]
  examplectl logs [-f] [-n LINES]
  examplectl update [--check] [--version vX.Y.Z] [--no-self]
  examplectl rollback
  examplectl secret set NAME | list | delete NAME | rekey
  examplectl backup [--out FILE]
  examplectl backup keygen --out KEYFILE
  examplectl restore FILE --identity-file KEYFILE [--check] [--yes]
  examplectl uninstall [--purge --yes]
  examplectl version
  examplectl help

Commands:
  init       Install the service, or apply changed settings. Safe to run again.
  up         Start the service.
  down       Stop the service.
  restart    Restart the service.
  status     Show the state of the service. Exit status 1 if it does not work.
  doctor     Check the host and the installation. Exit status 1 on a failure.
  logs       Show the journal of the service.
  update     Install the newest release: the binary and the image.
  rollback   Go back to the image before the last update.
  secret     Manage the encrypted secret store. A value comes from standard input.
  backup     Save the settings, the config files, the secrets, and the databases
             in one encrypted file. keygen makes the key for it.
  restore    Load a backup. With --check, only test the file.
  uninstall  Remove the service. With --purge, also remove data and secrets.

Exit status:
  0  Success.
  1  Failure, or status or doctor found a problem.
  2  The command line is not correct.

Environment:
  EXAMPLECTL_CONFIG_DIR  Replaces the config directory ~/.config/example.
`

// Main runs one command and returns the exit status.
func Main(args []string, env *ctlkit.Env) int {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	err := run(ctx, args, env)
	var usageErr *ctlkit.UsageError
	switch {
	case err == nil, errors.Is(err, ctlkit.ErrProblems):
	case errors.Is(err, flag.ErrHelp):
		fmt.Fprint(env.Out, usage)
	case errors.As(err, &usageErr):
		fmt.Fprintf(env.Err, "%s: %v\nRun '%s help' for the usage.\n", Prog, err, Prog)
	default:
		fmt.Fprintf(env.Err, "%s: %v\n", Prog, err)
	}
	return ctlkit.ExitCode(err)
}

func run(ctx context.Context, args []string, env *ctlkit.Env) error {
	if len(args) == 0 {
		return ctlkit.Usagef("no command")
	}
	a := &app{env: env, steps: ctlkit.NewSteps(env.Err)}
	cmd, args := args[0], args[1:]
	switch cmd {
	case "init":
		return a.cmdInit(ctx, args)
	case "up", "down", "restart":
		return a.cmdService(ctx, cmd, args)
	case "status":
		return a.cmdStatus(ctx, args, false)
	case "doctor":
		return a.cmdStatus(ctx, args, true)
	case "logs":
		return a.cmdLogs(ctx, args)
	case "update":
		return a.cmdUpdate(ctx, args)
	case "rollback":
		return a.cmdRollback(ctx, args)
	case "secret":
		return a.cmdSecret(ctx, args)
	case "backup":
		return a.cmdBackup(ctx, args)
	case "restore":
		return a.cmdRestore(ctx, args)
	case "uninstall":
		return a.cmdUninstall(ctx, args)
	case "version", "--version":
		fmt.Fprintln(env.Out, Version)
		return nil
	case "help", "-h", "--help":
		return flag.ErrHelp
	}
	return ctlkit.Usagef("unknown command %q", cmd)
}

// app is the state of one command.
type app struct {
	env     *ctlkit.Env
	steps   *ctlkit.Steps
	paths   ctlkit.Paths
	podman  *ctlkit.Podman
	systemd *ctlkit.Systemd
	set     Settings
	state   ctlkit.State
	found   bool // state.json exists: init ran on this host.
}

// open finds the directories and loads the settings and the state. If
// write is true, the command changes the host: open checks the user,
// makes the directories, and takes the lock. The caller must call the
// returned function at the end.
func (a *app) open(write bool) (func(), error) {
	var err error
	if a.paths, err = scope.Paths(a.env, Name, dirEnv); err != nil {
		return nil, err
	}
	a.podman = &ctlkit.Podman{Env: a.env, AuthFile: filepath.Join(a.paths.Config, "registry-auth.json")}
	a.systemd = &ctlkit.Systemd{Env: a.env, Scope: scope}
	release := func() {}
	if write {
		if err := scope.Check(a.env); err != nil {
			return nil, err
		}
		for _, dir := range []string{a.paths.Config, a.paths.State} {
			if err := ctlkit.EnsureDir(dir, 0o700); err != nil {
				return nil, err
			}
		}
		if release, err = ctlkit.Lock(filepath.Join(a.paths.Config, ".lock")); err != nil {
			return nil, err
		}
	}
	a.set = Defaults()
	_, warning, err := ctlkit.LoadYAML(a.settingsPath(), &a.set)
	if err != nil {
		release()
		return nil, err
	}
	if warning != "" {
		a.steps.Step(ctlkit.Warn, "%s", warning)
	}
	if a.state, a.found, err = ctlkit.LoadState(a.statePath()); err != nil {
		release()
		return nil, err
	}
	return release, nil
}

// openStore opens the secret store. If it made a new key and
// systemd-creds could not encrypt it, openStore writes a warning.
func (a *app) openStore(ctx context.Context) (*ctlkit.Store, error) {
	store, err := ctlkit.OpenStore(ctx, a.env, scope, a.paths.Secrets, Prog)
	if err != nil {
		return nil, err
	}
	if store.SealError != nil {
		a.steps.Step(ctlkit.Warn, "the key of the secret store is a text file, because systemd-creds failed: %v", store.SealError)
	}
	return store, nil
}

// needInit returns an error if init did not run on this host.
func (a *app) needInit() error {
	if !a.found {
		return fmt.Errorf("%s is not installed. Run: %s init", Name, Prog)
	}
	return nil
}

// units renders the unit files from the settings and the state.
func (a *app) units() ([]ctlkit.Unit, error) {
	img := a.state.Images["app"]
	return ctlkit.RenderUnits(templates, "templates", map[string]string{
		"Prog":     Prog,
		"Image":    ctlkit.PinnedRef(img.Ref, img.Digest),
		"Listen":   a.set.Listen,
		"WantedBy": scope.WantedBy(),
	})
}

// appService returns the systemd service of the application container.
func appService() string { return ctlkit.Unit{Name: appUnit}.Service() }

func (a *app) healthURL() string { return "http://" + a.set.Listen + "/healthz" }
