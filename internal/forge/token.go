package forge

import (
	"context"
	"os"
	"sync"

	"github.com/orimanabu/srcnavi/internal/command"
)

// TokenSource returns a function that finds the user's GitHub token: in the
// environment, or else from the gh command. It asks gh only once, and only
// when a token is first needed.
func TokenSource(runner *command.Runner) func(context.Context) string {
	var mu sync.Mutex
	var done bool
	var token string
	return func(ctx context.Context) string {
		mu.Lock()
		defer mu.Unlock()
		if done {
			return token
		}
		for _, name := range []string{"GH_TOKEN", "GITHUB_TOKEN"} {
			if token = os.Getenv(name); token != "" {
				done = true
				return token
			}
		}
		// Without gh, or without a login, requests are anonymous.
		err := runner.Lines(ctx, command.Cmd{Name: "gh", Args: []string{"auth", "token", "--hostname", "github.com"}}, func(l []byte) bool {
			token = string(l)
			return false
		})
		if ctx.Err() != nil {
			return ""
		}
		if err != nil {
			token = ""
		}
		done = true
		return token
	}
}
