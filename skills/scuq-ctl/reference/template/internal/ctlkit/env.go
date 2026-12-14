package ctlkit

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"time"
)

// Env is the host as a ctl binary sees it. Every call that leaves the
// process goes through Env, so a test replaces the host with a fake.
type Env struct {
	In  io.Reader // Secret values and confirmations
	Out io.Writer // Data: tables, JSON, a generated password
	Err io.Writer // Progress: step lines and error messages

	// Run starts a command, gives it stdin, and returns its standard
	// output. Never put a secret in args: all local users can read them.
	Run func(ctx context.Context, stdin []byte, name string, args ...string) ([]byte, error)
	// Stream starts a command that writes to Out and Err directly.
	Stream func(ctx context.Context, name string, args ...string) error
	// Pipe starts a command that reads stdin and writes stdout. Use it
	// for data that does not fit in memory, for example a database dump.
	Pipe func(ctx context.Context, stdin io.Reader, stdout io.Writer, name string, args ...string) error

	Now        func() time.Time
	Sleep      func(time.Duration)
	Euid       func() int
	Getenv     func(string) string
	HomeDir    func() (string, error)
	Executable func() (string, error)
	IsTerminal func() bool // True if In is a terminal
	HTTP       *http.Client
}

// DefaultEnv returns the Env of the real host.
func DefaultEnv() *Env {
	return &Env{
		In:  os.Stdin,
		Out: os.Stdout,
		Err: os.Stderr,
		Run: func(ctx context.Context, stdin []byte, name string, args ...string) ([]byte, error) {
			cmd := exec.CommandContext(ctx, name, args...)
			if stdin != nil {
				cmd.Stdin = bytes.NewReader(stdin)
			}
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			out, err := cmd.Output()
			if err != nil {
				return out, fmt.Errorf("%w: %s", err, lastLines(stderr.String(), 5))
			}
			return out, nil
		},
		Stream: func(ctx context.Context, name string, args ...string) error {
			cmd := exec.CommandContext(ctx, name, args...)
			cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
			return cmd.Run()
		},
		Pipe: func(ctx context.Context, stdin io.Reader, stdout io.Writer, name string, args ...string) error {
			cmd := exec.CommandContext(ctx, name, args...)
			cmd.Stdin, cmd.Stdout = stdin, stdout
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			if err := cmd.Run(); err != nil {
				return fmt.Errorf("%w: %s", err, lastLines(stderr.String(), 5))
			}
			return nil
		},
		Now:        time.Now,
		Sleep:      time.Sleep,
		Euid:       os.Geteuid,
		Getenv:     os.Getenv,
		HomeDir:    os.UserHomeDir,
		Executable: os.Executable,
		IsTerminal: func() bool {
			st, err := os.Stdin.Stat()
			return err == nil && st.Mode()&os.ModeCharDevice != 0
		},
		// A release binary is larger than a default timeout permits on a
		// slow link, so the limit is on the response header only.
		HTTP: &http.Client{Transport: &http.Transport{
			Proxy:                 http.ProxyFromEnvironment,
			ResponseHeaderTimeout: 30 * time.Second,
		}},
	}
}

// ReadLine returns the first line of r without the line break, or "" if
// r is empty. It is the only way a secret value enters a ctl binary.
func ReadLine(r io.Reader) (string, error) {
	line, err := bufio.NewReader(r).ReadString('\n')
	if err != nil && err != io.EOF {
		return "", fmt.Errorf("read standard input: %w", err)
	}
	return strings.TrimRight(line, "\r\n"), nil
}

// lastLines returns the last n lines of s that are not empty.
func lastLines(s string, n int) string {
	var lines []string
	for _, l := range strings.Split(strings.TrimSpace(s), "\n") {
		if strings.TrimSpace(l) != "" {
			lines = append(lines, strings.TrimSpace(l))
		}
	}
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, " / ")
}
