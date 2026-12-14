// Package ctlkit holds the parts that all ctl binaries share: the command
// line rules, the host abstraction, the step output, the secret store, the
// podman and systemd calls, the release source, and the doctor report.
package ctlkit

import (
	"errors"
	"flag"
	"fmt"
	"io"
)

// The exit codes of a ctl binary.
const (
	ExitOK    = 0 // The command did its work, or found nothing to do.
	ExitError = 1 // The command failed, or status and doctor found a problem.
	ExitUsage = 2 // The command line is not correct.
)

// UsageError is an error in the command line. Main exits with ExitUsage.
type UsageError struct{ Msg string }

func (e *UsageError) Error() string { return e.Msg }

// Usagef returns a UsageError with a formatted message.
func Usagef(format string, args ...any) error {
	return &UsageError{Msg: fmt.Sprintf(format, args...)}
}

// ErrProblems is the error of status and doctor when a check failed. The
// report is already on standard output, so Main prints no second message.
var ErrProblems = errors.New("problems found")

// ExitCode returns the exit code for err.
func ExitCode(err error) int {
	var usage *UsageError
	switch {
	case err == nil, errors.Is(err, flag.ErrHelp):
		return ExitOK
	case errors.As(err, &usage):
		return ExitUsage
	default:
		return ExitError
	}
}

// NewFlagSet returns a flag set that reports errors to the caller and
// prints nothing itself.
func NewFlagSet(name string) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	return fs
}

// ParseFlags parses args and returns the positional arguments. A flag can
// stand before or after a positional argument. All arguments after "--"
// are positional.
func ParseFlags(fs *flag.FlagSet, args []string) ([]string, error) {
	var tail []string
	for i, a := range args {
		if a == "--" {
			args, tail = args[:i], args[i+1:]
			break
		}
	}
	var pos []string
	for {
		if err := fs.Parse(args); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return nil, err
			}
			return nil, Usagef("%v", err)
		}
		rest := fs.Args()
		if len(rest) == 0 {
			return append(pos, tail...), nil
		}
		pos = append(pos, rest[0])
		args = rest[1:]
	}
}

// Given returns the names of the flags that the command line set.
// Use it to change only the settings that the operator typed.
func Given(fs *flag.FlagSet) map[string]bool {
	given := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { given[f.Name] = true })
	return given
}

// NoArgs returns a UsageError if pos is not empty.
func NoArgs(command string, pos []string) error {
	if len(pos) > 0 {
		return Usagef("%s takes no argument: %q", command, pos[0])
	}
	return nil
}
