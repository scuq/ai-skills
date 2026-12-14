package ctlkit

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"
)

// WaitHTTP polls url until it answers with a 2xx status, or until timeout
// ends. A running container is not a working service: a container in a
// restart loop also runs. Only an answer from the service tells.
func WaitHTTP(ctx context.Context, env *Env, url string, timeout time.Duration) error {
	deadline := env.Now().Add(timeout)
	var last error
	for {
		last = probe(ctx, env, url)
		if last == nil {
			return nil
		}
		if !env.Now().Before(deadline) {
			return fmt.Errorf("%s gave no healthy answer in %s: %w", url, timeout, last)
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		env.Sleep(2 * time.Second)
	}
}

func probe(ctx context.Context, env *Env, url string) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	resp, err := env.HTTP.Do(req)
	if err != nil {
		return err
	}
	resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("status %d", resp.StatusCode)
	}
	return nil
}

// Confirm asks the operator to type token before a command destroys
// data. If yes is true, it does not ask. If standard input is not a
// terminal and yes is false, it refuses: a script must say --yes.
func Confirm(env *Env, yes bool, token, consequence string) error {
	if yes {
		return nil
	}
	if !env.IsTerminal() {
		return errors.New("this command destroys data and standard input is not a terminal: give --yes")
	}
	fmt.Fprintf(env.Err, "%s\nType %q to continue: ", consequence, token)
	line, err := ReadLine(env.In)
	if err != nil {
		return err
	}
	if line != token {
		return errors.New("not confirmed. Nothing changed")
	}
	return nil
}
