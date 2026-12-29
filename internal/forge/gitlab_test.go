package forge

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

var lab = Repo{GitLab, "gitlab.example.com", "me/fork"}

func TestGitLabAsksTheOriginalOfAFork(t *testing.T) {
	var asked []string
	merges := `[{"iid":5,"title":"open one","state":"opened","web_url":"https://gitlab.example.com/top/sub/name/-/merge_requests/5","created_at":"2020-01-02T00:00:00.000Z","merged_at":null,"author":null},
		{"iid":3,"title":"the one","state":"merged","web_url":"https://gitlab.example.com/top/sub/name/-/merge_requests/3","created_at":"2020-01-01T00:00:00.000Z","merged_at":"2020-02-01T23:00:00.000+00:00","author":{"username":"ann"}},
		{"iid":4,"title":"elsewhere","state":"merged","web_url":"https://evil.example/x","created_at":"2020-01-01T00:00:00.000Z"}]`
	c := serve(t, "tok", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok" {
			t.Errorf("authorization %q", r.Header.Get("Authorization"))
		}
		asked = append(asked, r.URL.EscapedPath())
		switch r.URL.EscapedPath() {
		case "/projects/me%2Ffork":
			fmt.Fprint(w, `{"forked_from_project":{"path_with_namespace":"top/sub/name"}}`)
		case "/projects/top%2Fsub%2Fname/repository/commits/" + id + "/merge_requests":
			fmt.Fprint(w, merges)
		case "/projects/me%2Ffork/repository/commits/" + id + "/merge_requests":
			fmt.Fprint(w, `[]`)
		default:
			t.Errorf("request %s", r.URL)
		}
	})
	got, err := c.Pulls(context.Background(), lab, id)
	if err != nil || len(got) != 2 || got[0] != (Pull{"top/sub/name!3", "the one", "https://gitlab.example.com/top/sub/name/-/merge_requests/3", "ann", "merged", "2020-02-01"}) || got[1].State != "open" {
		t.Fatalf("%+v, %v", got, err)
	}
	if len(asked) != 2 {
		t.Errorf("asked %v", asked)
	}
	// Without a result there, the fork itself is asked. Its parent is known.
	merges, asked = "[]", nil
	if got, err := c.Pulls(context.Background(), lab, id); err != nil || len(got) != 0 || len(asked) != 2 {
		t.Errorf("%+v, %v after %v", got, err, asked)
	}
}

func TestGitLabFailures(t *testing.T) {
	for _, tc := range []struct {
		status  int
		project string // Answer for the project; empty when it can be read.
		merges  string
		want    string // Empty for an empty result.
	}{
		{404, "", `{"message":"404 Commit Not Found"}`, ""},
		{404, `{"message":"404 Project Not Found"}`, "", "GITLAB_HOST=gitlab.example.com"},
		{401, `{"message":"401 Unauthorized"}`, "", "GITLAB_TOKEN"},
		{429, "", `Retry later`, "too many requests"},
		{400, "", `{"message":{"base":["x"]}}`, "400"},
	} {
		c := serve(t, "", func(w http.ResponseWriter, r *http.Request) {
			answer := tc.project
			if strings.HasSuffix(r.URL.Path, "/merge_requests") {
				answer = tc.merges
			} else if answer == "" {
				fmt.Fprint(w, "{}")
				return
			}
			w.WriteHeader(tc.status)
			fmt.Fprint(w, answer)
		})
		got, err := c.Pulls(context.Background(), lab, id)
		var e *Error
		if tc.want == "" && (err != nil || len(got) != 0) || tc.want != "" && (!errors.As(err, &e) || !strings.Contains(e.Message, tc.want)) {
			t.Errorf("%+v: got %v, %v", tc, got, err)
		}
	}
}

func TestFromMerge(t *testing.T) {
	when := time.Date(2023, 5, 3, 12, 0, 0, 0, time.UTC)
	for message, want := range map[string]string{
		"merge: branch 'x'\n\nhttps://gitlab.example.com/top/name/-/merge_requests/12\n": "top/name!12 https://gitlab.example.com/top/name/-/merge_requests/12",
		"Merge branch 'x' into 'main'\n\nText\n\nSee merge request top/sub/name!7":       "top/sub/name!7 https://gitlab.example.com/top/sub/name/-/merge_requests/7",
		"a\n\nhttps://other.example/a/b/-/merge_requests/1":                              "",
		"a\n\nIt does not see merge request a/b!1 here":                                  "",
		"": "",
	} {
		p, ok := FromMerge(lab, message, when)
		if got := strings.TrimSpace(p.Name + " " + p.URL); got != want || ok != (want != "") || ok && p.Date != "2023-05-03" {
			t.Errorf("%q: got %+v, %v", message, p, ok)
		}
	}
	if _, ok := FromMerge(hub, "See merge request a/b!1", when); ok {
		t.Error("used for GitHub")
	}
}
