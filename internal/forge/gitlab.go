package forge

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
)

// parents remembers which repository each one was forked from. An empty path
// means that it is not a fork.
type parents struct {
	mu   sync.Mutex
	path map[Repo]string
}

// gitlabPulls asks the original of a fork first, because GitLab keeps merge
// requests only in the repository that they were made for.
func (c *Client) gitlabPulls(ctx context.Context, repo Repo, id string) ([]Pull, error) {
	parent, err := c.gitlabParent(ctx, repo)
	if err != nil {
		return nil, err
	}
	if parent != "" {
		original := repo
		original.Path = parent
		if pulls, err := c.gitlabMerges(ctx, original, id); err != nil || len(pulls) > 0 {
			return pulls, err
		}
	}
	return c.gitlabMerges(ctx, repo, id)
}

func gitlabProject(repo Repo) string { return "/projects/" + url.PathEscape(repo.Path) }

func (c *Client) gitlabParent(ctx context.Context, repo Repo) (string, error) {
	c.parents.mu.Lock()
	path, ok := c.parents.path[repo]
	c.parents.mu.Unlock()
	if ok {
		return path, nil
	}
	var project struct {
		Parent struct {
			Path string `json:"path_with_namespace"`
		} `json:"forked_from_project"`
	}
	bad, err := c.get(ctx, repo, gitlabProject(repo), nil, &project)
	if err != nil {
		return "", err
	}
	if bad != nil {
		return "", bad.failure(repo)
	}
	c.parents.mu.Lock()
	defer c.parents.mu.Unlock()
	if c.parents.path == nil {
		c.parents.path = map[Repo]string{}
	}
	c.parents.path[repo] = project.Parent.Path
	return project.Parent.Path, nil
}

func (c *Client) gitlabMerges(ctx context.Context, repo Repo, id string) ([]Pull, error) {
	var items []struct {
		IID       int
		Title     string
		State     string
		WebURL    string     `json:"web_url"`
		CreatedAt time.Time  `json:"created_at"`
		MergedAt  *time.Time `json:"merged_at"`
		Author    *struct{ Username string }
	}
	bad, err := c.get(ctx, repo, gitlabProject(repo)+"/repository/commits/"+id+"/merge_requests", nil, &items)
	if err != nil {
		return nil, err
	}
	if bad != nil {
		if bad.code == http.StatusNotFound && strings.Contains(bad.message, "Commit") {
			return []Pull{}, nil
		}
		return nil, bad.failure(repo)
	}
	pulls := []Pull{}
	for _, it := range items {
		p := Pull{Name: fmt.Sprintf("%s!%d", repo.Path, it.IID), Title: it.Title, URL: it.WebURL, State: it.State, Date: day(it.CreatedAt)}
		if p.State == "opened" {
			p.State = "open"
		}
		if it.Author != nil {
			p.Author = it.Author.Username
		}
		if it.MergedAt != nil {
			p.State, p.Date = "merged", day(*it.MergedAt)
		}
		pulls = append(pulls, p)
	}
	return pulls, nil
}

var (
	mergeURLRE  = regexp.MustCompile(`https://([a-zA-Z0-9.:-]+)/([A-Za-z0-9_./-]+?)/-/merge_requests/([0-9]+)`)
	mergeNameRE = regexp.MustCompile(`(?m)^See merge request ([A-Za-z0-9_./-]+)!([0-9]+)\s*$`)
)

// FromMerge reads the merge request that the message of a merge commit names.
// This helps when commits got new IDs before the merge, because GitLab does not
// know those.
func FromMerge(repo Repo, message string, merged time.Time) (Pull, bool) {
	if repo.Kind != GitLab {
		return Pull{}, false
	}
	var path, number string
	for _, m := range mergeURLRE.FindAllStringSubmatch(message, -1) {
		if strings.EqualFold(m[1], repo.Host) {
			path, number = m[2], m[3]
			break
		}
	}
	if m := mergeNameRE.FindStringSubmatch(message); path == "" && m != nil {
		path, number = m[1], m[2]
	}
	if path == "" {
		return Pull{}, false
	}
	title, _, _ := strings.Cut(message, "\n")
	return Pull{
		Name: path + "!" + number, Title: title, URL: "https://" + repo.Host + "/" + path + "/-/merge_requests/" + number,
		State: "named in the merge commit of", Date: day(merged),
	}, true
}
