// Package forge finds the pull or merge requests that brought in a commit, on
// GitHub and on GitLab servers.
package forge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
)

// maxBody bounds the size of an answer.
const maxBody = 8 << 20

// ErrBadCommit is returned when a commit is not given as a full ID.
var ErrBadCommit = errors.New("bad commit ID")

// Error is a failure reported by a server or by the network.
type Error struct {
	Host    string
	Message string
}

func (e *Error) Error() string { return e.Host + ": " + e.Message }

// Kind is the software that a server runs.
type Kind string

// Kinds of servers.
const (
	GitHub Kind = "github"
	GitLab Kind = "gitlab"
)

const (
	githubHost = "github.com"
	gitlabHost = "gitlab.com"
)

var (
	idRE     = regexp.MustCompile(`^(?:[0-9a-f]{40}|[0-9a-f]{64})$`)
	scpRE    = regexp.MustCompile(`^(?:[^@/:]+@)?([A-Za-z0-9.-]+):([^/].*|/[^/].*)$`)
	nameRE   = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)
	hostRE   = regexp.MustCompile(`^[a-z0-9.-]+(?::[0-9]+)?$`)
	gitlabRE = regexp.MustCompile(`^gitlab\d*\.`)
)

// Repo names a repository on a server.
type Repo struct {
	Kind Kind
	Host string // Host of the web pages, with a port if it is unusual.
	Path string // Such as "owner/name". Groups on GitLab can be nested.
}

// URL returns the address of the web page of the repository.
func (r Repo) URL() string { return "https://" + r.Host + "/" + r.Path }

// CommitURL returns the address that shows a commit when its ID is appended.
func (r Repo) CommitURL() string {
	if r.Kind == GitLab {
		return r.URL() + "/-/commit/"
	}
	return r.URL() + "/commit/"
}

// Pull is a pull request or a merge request.
type Pull struct {
	Name   string `json:"name"` // Such as "owner/name#12" or "group/name!12".
	Title  string `json:"title"`
	URL    string `json:"url"`
	Author string `json:"author"`
	State  string `json:"state"` // merged, open or closed
	Date   string `json:"date"`  // Day of the merge, or else of the creation.
}

// ParseRemote reads the URL of a git remote. It reports false when the remote
// is not on GitHub or on a known GitLab server. A server counts as GitLab when
// its name starts with "gitlab", or when it is listed in gitlabHosts.
func ParseRemote(remote string, gitlabHosts []string) (Repo, bool) {
	var host, path string
	overSSH := false
	if u, err := url.Parse(remote); err == nil && u.Scheme != "" && u.Host != "" {
		path = u.Path
		switch u.Scheme {
		case "https":
			host = strings.TrimSuffix(u.Host, ":443")
		case "ssh", "git+ssh":
			host, overSSH = u.Hostname(), true
		default:
			host = u.Hostname()
		}
	} else if m := scpRE.FindStringSubmatch(remote); m != nil {
		host, path, overSSH = m[1], m[2], true
	}
	host = strings.ToLower(host)
	if overSSH {
		// Some servers use another name for SSH than for the web.
		host = strings.TrimPrefix(strings.TrimPrefix(host, "alt"), "ssh.")
	}
	host = strings.TrimPrefix(host, "www.")
	if !hostRE.MatchString(host) {
		return Repo{}, false
	}
	path = strings.TrimSuffix(strings.Trim(path, "/"), ".git")
	parts := strings.Split(path, "/")
	if len(parts) < 2 || slices.ContainsFunc(parts, func(s string) bool {
		return !nameRE.MatchString(s) || s == "." || s == ".." || s == "-"
	}) {
		return Repo{}, false
	}
	switch {
	case host == githubHost:
		return Repo{GitHub, host, path}, len(parts) == 2
	case gitlabRE.MatchString(host), slices.Contains(gitlabHosts, host):
		return Repo{GitLab, host, path}, true
	}
	return Repo{}, false
}

// Client asks GitHub and GitLab servers.
type Client struct {
	// HTTP can be replaced in tests.
	HTTP *http.Client
	// token returns the credentials for a host, or an empty string for
	// anonymous requests.
	token func(ctx context.Context, host string) string
	// base returns the address of the API of a repository's server.
	base    func(Repo) string
	parents parents
}

// New returns a client that takes credentials from token.
func New(token func(ctx context.Context, host string) string) *Client {
	return &Client{HTTP: &http.Client{Timeout: 20 * time.Second}, token: token, base: apiURL}
}

func apiURL(r Repo) string {
	if r.Kind == GitLab {
		return "https://" + r.Host + "/api/v4"
	}
	return "https://api.github.com"
}

// Pulls returns the pull or merge requests that contain a commit, merged ones
// first. The result is empty when the server does not know the commit.
func (c *Client) Pulls(ctx context.Context, repo Repo, id string) ([]Pull, error) {
	if !idRE.MatchString(id) {
		return nil, ErrBadCommit
	}
	find := c.githubPulls
	if repo.Kind == GitLab {
		find = c.gitlabPulls
	}
	found, err := find(ctx, repo, id)
	if err != nil {
		return nil, err
	}
	// Never pass on a link to another site.
	pulls := slices.DeleteFunc(found, func(p Pull) bool { return !strings.HasPrefix(p.URL, "https://"+repo.Host+"/") })
	// The first merge is the one that brought the commit in.
	slices.SortStableFunc(pulls, func(a, b Pull) int {
		if am, bm := a.State == "merged", b.State == "merged"; am != bm {
			if am {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Date, b.Date)
	})
	return pulls, nil
}

// status is an answer other than 200.
type status struct {
	code     int
	text     string
	message  string
	limited  bool // Too many requests.
	signedIn bool
}

// get reads JSON into v. A status other than 200 is returned as such, because
// its meaning depends on the server.
func (c *Client) get(ctx context.Context, repo Repo, path string, header map[string]string, v any) (*status, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", c.base(repo)+path, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "srcnavi")
	for k, v := range header {
		req.Header.Set(k, v)
	}
	token := c.token(ctx, repo.Host)
	if token != "" {
		// The HTTP client drops this header when it is sent to another host.
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := c.HTTP.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		var u *url.Error
		if errors.As(err, &u) {
			err = u.Err
		}
		return nil, &Error{repo.Host, err.Error()}
	}
	defer res.Body.Close()
	body := io.LimitReader(res.Body, maxBody)
	if res.StatusCode != http.StatusOK {
		var e struct{ Message any }
		json.NewDecoder(body).Decode(&e) // The status alone is enough if this fails.
		message, _ := e.Message.(string)
		return &status{
			code: res.StatusCode, text: res.Status, message: message, signedIn: token != "",
			limited: res.StatusCode == http.StatusTooManyRequests || res.StatusCode == http.StatusForbidden &&
				(res.Header.Get("X-RateLimit-Remaining") == "0" || res.Header.Get("Retry-After") != ""),
		}, nil
	}
	if err := json.NewDecoder(body).Decode(v); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, &Error{repo.Host, "unexpected answer: " + err.Error()}
	}
	return nil, nil
}

// failure turns a status into a message that says what to do.
func (s *status) failure(repo Repo) error {
	signIn := `run "gh auth login" and restart srcnavi`
	if repo.Kind == GitLab {
		signIn = fmt.Sprintf("restart srcnavi with GITLAB_HOST=%s and a token in GITLAB_TOKEN", repo.Host)
	}
	msg := s.text
	switch {
	case s.code == http.StatusUnauthorized:
		msg = "the token was refused; " + signIn
	case s.limited && s.signedIn:
		msg = "too many requests; try again later"
	case s.limited:
		msg = "too many requests without an account; " + signIn
	case s.code == http.StatusNotFound && s.signedIn:
		msg = repo.Path + " was not found, or your account cannot read it"
	case s.code == http.StatusNotFound:
		msg = repo.Path + " was not found; if it is private, " + signIn
	case s.message != "":
		msg = s.message
	}
	return &Error{repo.Host, msg}
}

func day(t time.Time) string { return t.UTC().Format(time.DateOnly) }
