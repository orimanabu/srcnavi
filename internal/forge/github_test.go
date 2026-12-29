package forge

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/orimanabu/srcnavi/internal/command"
)

const id = "aa51570d321202e20d39df73cacd63cc66c90c73"

func TestParseRemote(t *testing.T) {
	for remote, want := range map[string]string{
		"https://github.com/containers/crun":           "https://github.com/containers/crun/commit/",
		"https://github.com/containers/crun.git":       "https://github.com/containers/crun/commit/",
		"https://user:secret@github.com/a/b.git/":      "https://github.com/a/b/commit/",
		"git@github.com:containers/crun.git":           "https://github.com/containers/crun/commit/",
		"github.com:a/b":                               "https://github.com/a/b/commit/",
		"ssh://git@github.com/a/b.c.git":               "https://github.com/a/b.c/commit/",
		"ssh://git@ssh.github.com:443/a/b.git":         "https://github.com/a/b/commit/",
		"git://GitHub.com/a/b":                         "https://github.com/a/b/commit/",
		"https://github.com/a/b?x":                     "https://github.com/a/b/commit/",
		"https://gitlab.com/a/b":                       "https://gitlab.com/a/b/-/commit/",
		"ssh://git@altssh.gitlab.com:443/a/b.git":      "https://gitlab.com/a/b/-/commit/",
		"git@gitlab.com:group/sub/name.git":            "https://gitlab.com/group/sub/name/-/commit/",
		"ssh://git@ssh.gitlab.freedesktop.org/o/N.git": "https://gitlab.freedesktop.org/o/N/-/commit/",
		"https://gitlab.example.com:8443/a/b.git":      "https://gitlab.example.com:8443/a/b/-/commit/",
		"ssh://git@gitlab.example.com:2222/a/b.git":    "https://gitlab.example.com/a/b/-/commit/",
		"https://code.example.org/a/b":                 "https://code.example.org/a/b/-/commit/",
		"git@code.example.org:/a/b":                    "https://code.example.org/a/b/-/commit/",
		"https://github.com.evil.example/a/b":          "",
		"https://evil.example/github.com/a/b":          "",
		"git@evil.example:github.com/a/b":              "",
		"https://notgitlab.example/a/b":                "",
		"https://github.com/a":                         "",
		"https://github.com/a/b/c":                     "",
		"https://github.com/a/..":                      "",
		"https://gitlab.com/a/b/-/tree":                "",
		"/srv/git/a/b.git":                             "",
		"file:///srv/git/a/b.git":                      "",
		"../b":                                         "",
		"":                                             "",
	} {
		r, ok := ParseRemote(remote, []string{"code.example.org"})
		if ok != (want != "") || ok && r.CommitURL() != want {
			t.Errorf("%s: got %+v, %v; want %q", remote, r, ok, want)
		}
	}
}

var hub = Repo{GitHub, "github.com", "me/fork"}

func serve(t *testing.T, token string, h http.HandlerFunc) *Client {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	g := New(func(context.Context, string) string { return token })
	g.base = func(Repo) string { return srv.URL }
	return g
}

func TestPulls(t *testing.T) {
	g := serve(t, "tok", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/me/fork/commits/"+id+"/pulls" || r.Header.Get("Authorization") != "Bearer tok" || r.UserAgent() != "srcnavi" {
			t.Errorf("request %s %v", r.URL, r.Header)
		}
		fmt.Fprint(w, `[
			{"number":9,"title":"open one","state":"open","html_url":"https://github.com/o/r/pull/9","created_at":"2019-01-01T00:00:00Z","merged_at":null,"user":null,"base":{"repo":null}},
			{"number":8,"title":"later merge","state":"closed","html_url":"https://github.com/o/r/pull/8","created_at":"2020-01-01T00:00:00Z","merged_at":"2021-01-01T00:00:00Z","user":{"login":"b"},"base":{"repo":{"full_name":"o/r"}}},
			{"number":7,"title":"first merge","state":"closed","html_url":"https://github.com/o/r/pull/7","created_at":"2020-01-01T00:00:00Z","merged_at":"2020-02-01T00:00:00Z","user":{"login":"a"},"base":{"repo":{"full_name":"o/r"}}},
			{"number":6,"title":"bad link","state":"closed","html_url":"javascript:alert(1)","created_at":"2020-01-01T00:00:00Z"}
		]`)
	})
	got, err := g.Pulls(context.Background(), hub, id)
	if err != nil || len(got) != 3 {
		t.Fatalf("%+v, %v", got, err)
	}
	if got[0] != (Pull{"o/r#7", "first merge", "https://github.com/o/r/pull/7", "a", "merged", "2020-02-01"}) ||
		got[1].Name != "o/r#8" || got[2].State != "open" || got[2].Name != "me/fork#9" {
		t.Errorf("%+v", got)
	}
}

func TestFailures(t *testing.T) {
	for _, tc := range []struct {
		status int
		header string
		body   string
		token  string
		want   string // Empty for an empty result.
	}{
		{422, "", `{"message":"No commit found for SHA: x"}`, "", ""},
		{422, "", `{"message":"Other"}`, "", "Other"},
		{401, "", `{"message":"Bad credentials"}`, "t", "token was refused"},
		{403, "X-RateLimit-Remaining", `{}`, "", "gh auth login"},
		{429, "", `{}`, "t", "try again later"},
		{403, "", `{"message":"Blocked"}`, "t", "Blocked"},
		{404, "", `{"message":"Not Found"}`, "", "if it is private"},
		{404, "", `{"message":"Not Found"}`, "t", "cannot read it"},
		{500, "", `<html>`, "", "500"},
		{200, "", `<html>`, "", "unexpected answer"},
	} {
		g := serve(t, tc.token, func(w http.ResponseWriter, r *http.Request) {
			if (r.Header.Get("Authorization") != "") != (tc.token != "") {
				t.Errorf("authorization %q", r.Header.Get("Authorization"))
			}
			if tc.header != "" {
				w.Header().Set(tc.header, "0")
			}
			w.WriteHeader(tc.status)
			fmt.Fprint(w, tc.body)
		})
		got, err := g.Pulls(context.Background(), hub, id)
		var e *Error
		if tc.want == "" && (err != nil || got == nil || len(got) != 0) || tc.want != "" && (!errors.As(err, &e) || !strings.Contains(e.Message, tc.want)) {
			t.Errorf("%d %s: %v, %v", tc.status, tc.body, got, err)
		}
	}
	g := serve(t, "", func(http.ResponseWriter, *http.Request) { t.Error("request was sent") })
	for _, bad := range []string{"", "HEAD", "../../user", id[:12]} {
		if _, err := g.Pulls(context.Background(), hub, bad); !errors.Is(err, ErrBadCommit) {
			t.Errorf("%q: %v", bad, err)
		}
	}
}

func TestTokenIsNotSentToOtherHosts(t *testing.T) {
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Error("token was sent to another host")
		}
		fmt.Fprint(w, "[]")
	}))
	defer other.Close()
	g := serve(t, "secret", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, strings.Replace(other.URL, "127.0.0.1", "localhost", 1), http.StatusFound)
	})
	if _, err := g.Pulls(context.Background(), hub, id); err != nil {
		t.Error(err)
	}
}

func TestTokenSource(t *testing.T) {
	dir := t.TempDir()
	count := filepath.Join(dir, "count")
	script := "#!/bin/sh\necho x >> '" + count + "'\necho from-gh\n"
	if err := os.WriteFile(filepath.Join(dir, "gh"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	t.Setenv("GH_TOKEN", "")
	t.Setenv("GITHUB_TOKEN", "")
	ctx := context.Background()
	src := TokenSource(command.NewRunner(1))
	for range 2 {
		if got := src(ctx, "github.com"); got != "from-gh" {
			t.Errorf("got %q", got)
		}
	}
	if b, _ := os.ReadFile(count); string(b) != "x\n" {
		t.Errorf("gh ran %d times", len(b)/2)
	}
	t.Setenv("GITHUB_TOKEN", "from-env")
	if got := src(ctx, "github.com"); got != "from-env" {
		t.Errorf("got %q", got)
	}
	t.Setenv("GITHUB_TOKEN", "")
	t.Setenv("PATH", t.TempDir())
	if got := TokenSource(command.NewRunner(1))(ctx, "github.com"); got != "" {
		t.Errorf("without gh: %q", got)
	}
}

func TestGitLabTokenStaysWithItsServer(t *testing.T) {
	src := TokenSource(command.NewRunner(1))
	t.Setenv("GITLAB_TOKEN", "secret")
	for _, c := range []struct{ setting, host, want string }{
		{"", "gitlab.com", "secret"},
		{"", "gitlab.example.com", ""},
		{"gitlab.example.com", "gitlab.example.com", "secret"},
		{"https://GitLab.example.com/", "gitlab.example.com", "secret"},
		{"gitlab.example.com", "gitlab.com", ""},
	} {
		t.Setenv("GITLAB_HOST", c.setting)
		if got := src(context.Background(), c.host); got != c.want {
			t.Errorf("GITLAB_HOST=%s, host %s: got %q", c.setting, c.host, got)
		}
	}
}
