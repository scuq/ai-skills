package ctlkit

import (
	"fmt"
	"io"
)

// StepState is the first word of a step line. It says what the step did.
type StepState string

// The states that change nothing.
const (
	OK   StepState = "ok"   // A check passed.
	Kept StepState = "kept" // The thing exists and is correct.
	Note StepState = "note" // Information for the operator.
	Warn StepState = "warn" // A problem that does not stop the command.
)

// The states that change the host.
const (
	Created   StepState = "created"
	Changed   StepState = "changed"
	Started   StepState = "started"
	Restarted StepState = "restarted"
	Stopped   StepState = "stopped"
	Removed   StepState = "removed"
)

// Steps writes one line for each step of a command and records if a step
// changed the host.
type Steps struct {
	w       io.Writer
	changed bool
}

// NewSteps returns Steps that write to w. Give it Env.Err, so that
// standard output has only data.
func NewSteps(w io.Writer) *Steps { return &Steps{w: w} }

// Step writes one step line.
func (s *Steps) Step(state StepState, format string, args ...any) {
	switch state {
	case OK, Kept, Note, Warn:
	default:
		s.changed = true
	}
	fmt.Fprintf(s.w, "%-9s %s\n", state, fmt.Sprintf(format, args...))
}

// Changed reports whether a step changed the host.
func (s *Steps) Changed() bool { return s.changed }

// Result writes the last line of a command that converges the host:
// "result: changed" or "result: unchanged". An automation tool, for
// example Ansible, reads this line.
func (s *Steps) Result(out io.Writer) {
	if s.changed {
		fmt.Fprintln(out, "result: changed")
		return
	}
	fmt.Fprintln(out, "result: unchanged")
}
