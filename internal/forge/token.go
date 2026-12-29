package forge

import (
	"cmp"
	"context"
	"os"
	"strings"
	"sync"

	"github.com/orimanabu/srcnavi/internal/command"
)

// TokenSource returns a function that finds the user's token for a host. Each
// token goes only to the host that it belongs to. For GitHub it comes from the
// environment, or else from the gh command. For GitLab it comes from
// GITLAB_TOKEN, which belongs to the server in GITLAB_HOST, or else gitlab.com.
func TokenSource(runner *command.Runner) func(ctx context.Context, host string) string {
	var github ghToken
	return func(ctx context.Context, host string) string {
		if host == githubHost {
			return github.get(ctx, runner)
		}
		own := cmp.Or(os.Getenv("GITLAB_HOST"), gitlabHost)
		own = strings.ToLower(strings.TrimSuffix(strings.TrimPrefix(own, "https://"), "/"))
		if host == own {
			return os.Getenv("GITLAB_TOKEN")
		}
		return ""
	}
}

// ghToken asks gh only once, and only when a token is first needed.
type ghToken struct {
	mu    sync.Mutex
	done  bool
	token string
}

func (t *ghToken) get(ctx context.Context, runner *command.Runner) string {
	for _, name := range []string{"GH_TOKEN", "GITHUB_TOKEN"} {
		if token := os.Getenv(name); token != "" {
			return token
		}
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.done {
		return t.token
	}
	// Without gh, or without a login, requests are anonymous.
	var token string
	err := runner.Lines(ctx, command.Cmd{Name: "gh", Args: []string{"auth", "token", "--hostname", githubHost}}, func(l []byte) bool {
		token = string(l)
		return false
	})
	if ctx.Err() != nil {
		return ""
	}
	if err == nil {
		t.token = token
	}
	t.done = true
	return t.token
}
