package forge

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"
)

func (c *Client) githubPulls(ctx context.Context, repo Repo, id string) ([]Pull, error) {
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
	bad, err := c.get(ctx, repo, "/repos/"+repo.Path+"/commits/"+id+"/pulls", map[string]string{
		"Accept": "application/vnd.github+json", "X-GitHub-Api-Version": "2022-11-28",
	}, &items)
	if err != nil {
		return nil, err
	}
	if bad != nil {
		if bad.code == http.StatusUnprocessableEntity && strings.HasPrefix(bad.message, "No commit found") {
			return []Pull{}, nil
		}
		return nil, bad.failure(repo)
	}
	pulls := []Pull{}
	for _, it := range items {
		// For a fork, GitHub answers with the pull requests of the original.
		path := repo.Path
		if it.Base.Repo != nil {
			path = it.Base.Repo.FullName
		}
		p := Pull{Name: fmt.Sprintf("%s#%d", path, it.Number), Title: it.Title, URL: it.HTMLURL, State: it.State, Date: day(it.CreatedAt)}
		if it.User != nil {
			p.Author = it.User.Login
		}
		if it.MergedAt != nil {
			p.State, p.Date = "merged", day(*it.MergedAt)
		}
		pulls = append(pulls, p)
	}
	return pulls, nil
}
