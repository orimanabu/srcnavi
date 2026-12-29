// Package forge finds the pull requests that brought in a commit. It is the
// only package that uses the network.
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

const (
	apiURL = "https://api.github.com"
	webURL = "https://github.com/"
	// maxBody bounds the size of an answer.
	maxBody = 8 << 20
)

// ErrBadCommit is returned when a commit is not given as a full ID.
var ErrBadCommit = errors.New("bad commit ID")

// Error is a failure reported by GitHub or by the network.
type Error struct{ Message string }

func (e *Error) Error() string { return "GitHub: " + e.Message }

var (
	idRE   = regexp.MustCompile(`^(?:[0-9a-f]{40}|[0-9a-f]{64})$`)
	scpRE  = regexp.MustCompile(`^(?:[^@/:]+@)?github\.com:(.+)$`)
	nameRE = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)
)

// Repo names a repository on GitHub.
type Repo struct{ Owner, Name string }

func (r Repo) String() string { return r.Owner + "/" + r.Name }

// ParseRemote reads the URL of a git remote. It reports false when the remote
// is not on github.com.
func ParseRemote(remote string) (Repo, bool) {
	var path string
	if m := scpRE.FindStringSubmatch(remote); m != nil {
		path = m[1]
	} else {
		u, err := url.Parse(remote)
		if err != nil {
			return Repo{}, false
		}
		switch host := strings.ToLower(u.Hostname()); {
		case host == "github.com", host == "www.github.com", host == "ssh.github.com" && u.Scheme == "ssh":
			path = u.Path
		default:
			return Repo{}, false
		}
	}
	path = strings.TrimSuffix(strings.Trim(path, "/"), ".git")
	owner, name, _ := strings.Cut(path, "/")
	for _, s := range []string{owner, name} {
		if !nameRE.MatchString(s) || s == "." || s == ".." {
			return Repo{}, false
		}
	}
	return Repo{owner, name}, true
}

// URL returns the address of the web page of the repository.
func (r Repo) URL() string { return webURL + r.String() }

// Pull is a pull request.
type Pull struct {
	Repo   string `json:"repo"`
	Number int    `json:"number"`
	Title  string `json:"title"`
	URL    string `json:"url"`
	Author string `json:"author"`
	State  string `json:"state"` // merged, open or closed
	Date   string `json:"date"`  // Day of the merge, or else of the creation.
}

// GitHub asks the GitHub API. Token returns the credentials to use, or an
// empty string for anonymous requests.
type GitHub struct {
	Token  func(ctx context.Context) string
	client *http.Client
	api    string
}

// NewGitHub returns a client for github.com.
func NewGitHub(token func(ctx context.Context) string) *GitHub {
	return &GitHub{Token: token, client: &http.Client{Timeout: 20 * time.Second}, api: apiURL}
}

// Pulls returns the pull requests that contain a commit, merged ones first.
// The result is empty when GitHub does not know the commit.
func (g *GitHub) Pulls(ctx context.Context, repo Repo, id string) ([]Pull, error) {
	if !idRE.MatchString(id) {
		return nil, ErrBadCommit
	}
	req, err := http.NewRequestWithContext(ctx, "GET", fmt.Sprintf("%s/repos/%s/%s/commits/%s/pulls", g.api, repo.Owner, repo.Name, id), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", "srcnavi")
	token := g.Token(ctx)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := g.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		var u *url.Error
		if errors.As(err, &u) {
			err = u.Err
		}
		return nil, &Error{err.Error()}
	}
	defer res.Body.Close()
	body := io.LimitReader(res.Body, maxBody)
	if res.StatusCode != http.StatusOK {
		var e struct{ Message string }
		json.NewDecoder(body).Decode(&e) // The status alone is enough if this fails.
		if res.StatusCode == http.StatusUnprocessableEntity && strings.HasPrefix(e.Message, "No commit found") {
			return []Pull{}, nil
		}
		return nil, failure(res, e.Message, repo, token != "")
	}
	var items []struct {
		Number    int
		Title     string
		State     string
		HTMLURL   string     `json:"html_url"`
		CreatedAt time.Time  `json:"created_at"`
		MergedAt  *time.Time `json:"merged_at"`
		User      *struct{ Login string }
		Base      struct {
			Repo *struct {
				FullName string `json:"full_name"`
			}
		}
	}
	if err := json.NewDecoder(body).Decode(&items); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, &Error{"unexpected answer: " + err.Error()}
	}
	pulls := []Pull{}
	for _, it := range items {
		if !strings.HasPrefix(it.HTMLURL, webURL) {
			continue // Never pass on a link to another site.
		}
		p := Pull{
			Repo: repo.String(), Number: it.Number, Title: it.Title, URL: it.HTMLURL,
			State: it.State, Date: it.CreatedAt.UTC().Format(time.DateOnly),
		}
		if it.Base.Repo != nil {
			p.Repo = it.Base.Repo.FullName
		}
		if it.User != nil {
			p.Author = it.User.Login
		}
		if it.MergedAt != nil {
			p.State, p.Date = "merged", it.MergedAt.UTC().Format(time.DateOnly)
		}
		pulls = append(pulls, p)
	}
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

func failure(res *http.Response, message string, repo Repo, signedIn bool) error {
	switch {
	case res.StatusCode == http.StatusUnauthorized:
		return &Error{"the token was refused; run \"gh auth login\""}
	case res.StatusCode == http.StatusTooManyRequests,
		res.StatusCode == http.StatusForbidden && (res.Header.Get("X-RateLimit-Remaining") == "0" || res.Header.Get("Retry-After") != ""):
		if signedIn {
			return &Error{"too many requests; try again later"}
		}
		return &Error{"too many requests without an account; run \"gh auth login\" and restart srcnavi"}
	case res.StatusCode == http.StatusNotFound && signedIn:
		return &Error{fmt.Sprintf("%s was not found, or your account cannot read it", repo)}
	case res.StatusCode == http.StatusNotFound:
		return &Error{fmt.Sprintf("%s was not found; if it is private, run \"gh auth login\" and restart srcnavi", repo)}
	case message != "":
		return &Error{message}
	}
	return &Error{res.Status}
}
