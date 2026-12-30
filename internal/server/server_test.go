package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/orimanabu/srcnavi/internal/command"
	"github.com/orimanabu/srcnavi/internal/forge"
	"github.com/orimanabu/srcnavi/internal/git"
	"github.com/orimanabu/srcnavi/internal/gtags"
	"github.com/orimanabu/srcnavi/internal/lore"
	"github.com/orimanabu/srcnavi/internal/tagger"
)

func newServer(t *testing.T) *Server {
	t.Helper()
	if _, err := exec.LookPath("gtags"); err != nil {
		t.Skip("gtags is not installed")
	}
	dir := t.TempDir()
	calls := strings.Repeat("\tfoo();\n", pageSize+50)
	big := strings.Repeat("#define BIG 1\n", 1200)
	for name, text := range map[string]string{
		"src/foo.c":    "void foo(void)\n{\n}\n",
		"src/<b>&.txt": "plain\n",
		"calls.c":      "void calls(void)\n{\n" + calls + "}\n",
		"big.h":        big,
		"data.bin":     "a\x00b",
	} {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.Command("gtags")
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("gtags: %v: %s", err, out)
	}
	tags, err := gtags.Open(context.Background(), command.NewRunner(2), "global", dir, "")
	if err != nil {
		t.Fatal(err)
	}
	s, err := New(tags, git.New(command.NewRunner(2), tags.Root()), nil, []string{"code.example.org"})
	if err != nil {
		t.Fatal(err)
	}
	s.large = 10_000
	return s
}

func request(s *Server, host, target string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("GET", target, nil)
	r.Host = host
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	return w
}

func get(t *testing.T, s *Server, path string, params url.Values, status int, v any) {
	t.Helper()
	w := request(s, "127.0.0.1:8080", path+"?"+params.Encode())
	if w.Code != status {
		t.Fatalf("%s %v: status %d: %s", path, params, w.Code, w.Body)
	}
	if err := json.Unmarshal(w.Body.Bytes(), v); err != nil {
		t.Fatal(err)
	}
}

func TestHostCheck(t *testing.T) {
	s := newServer(t)
	for host, want := range map[string]int{
		"127.0.0.1:8080": 200, "localhost:9": 200, "localhost": 200,
		"evil.example:8080": 403, "127.0.0.1.evil.example": 403, "": 403,
	} {
		if w := request(s, host, "/api/info"); w.Code != want {
			t.Errorf("%q: status %d, want %d", host, w.Code, want)
		}
	}
}

func TestPagesAndAssets(t *testing.T) {
	s := newServer(t)
	for path, typ := range map[string]string{
		"/": "text/html", "/src/src/foo.c": "text/html", "/static/app.js": "text/javascript",
		"/static/theme.js": "text/javascript", "/static/app.css": "text/css", "/static/icon.svg": "image/svg+xml",
	} {
		w := request(s, "localhost", path)
		if w.Code != 200 || !strings.HasPrefix(w.Header().Get("Content-Type"), typ) {
			t.Errorf("%s: %d %s", path, w.Code, w.Header())
		}
		if !strings.Contains(w.Header().Get("Content-Security-Policy"), "default-src 'none'") {
			t.Errorf("%s: no content security policy", path)
		}
	}
	if w := request(s, "localhost", "/nothing"); w.Code != http.StatusNotFound {
		t.Errorf("unknown path: %d", w.Code)
	}
}

func TestFileAPI(t *testing.T) {
	s := newServer(t)
	for range 2 { // The second answer comes from the cache.
		var v fileView
		get(t, s, "/api/file", url.Values{"path": {"src/foo.c"}}, 200, &v)
		if v.Lines != 3 || !v.Tagged || !strings.Contains(v.HTML, `<a class="d">foo</a>`) {
			t.Fatalf("%+v", v)
		}
	}
	// A changed file must not be served from the cache.
	if err := os.WriteFile(filepath.Join(s.tags.Root(), "src/foo.c"), []byte("int x;\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var changed, text, bin, big fileView
	get(t, s, "/api/file", url.Values{"path": {"src/foo.c"}}, 200, &changed)
	if changed.Lines != 1 {
		t.Errorf("stale: %+v", changed)
	}
	get(t, s, "/api/file", url.Values{"path": {"src/<b>&.txt"}}, 200, &text)
	if text.Tagged || text.Lines != 1 {
		t.Errorf("%+v", text)
	}
	get(t, s, "/api/file", url.Values{"path": {"data.bin"}}, 200, &bin)
	if !bin.Binary || bin.HTML != "" {
		t.Errorf("%+v", bin)
	}
	get(t, s, "/api/file", url.Values{"path": {"big.h"}}, 200, &big)
	if !big.Large || big.Lines != 1200 || big.HTML != "" {
		t.Errorf("%+v", big)
	}
	var part map[string]string
	get(t, s, "/api/lines", url.Values{"path": {"big.h"}, "from": {"1101"}, "count": {"500"}}, 200, &part)
	if n := strings.Count(part["html"], `class="l"`); n != 100 {
		t.Errorf("%d lines in the last part", n)
	}
}

func TestSearchAPI(t *testing.T) {
	s := newServer(t)
	var p tagger.Page
	get(t, s, "/api/def", url.Values{"name": {"foo"}, "file": {"calls.c"}}, 200, &p)
	if fmt.Sprint(p) != "{[{src/foo.c 1 void foo(void)}] }" {
		t.Errorf("%v", p)
	}
	q := url.Values{"name": {"foo"}, "file": {"calls.c"}}
	get(t, s, "/api/ref", q, 200, &p)
	if len(p.Results) != pageSize || p.Next == "" {
		t.Fatalf("%d results, next %q", len(p.Results), p.Next)
	}
	q.Set("cursor", p.Next)
	var rest tagger.Page
	get(t, s, "/api/ref", q, 200, &rest)
	if len(rest.Results) != 50 || rest.Next != "" || rest.Results[0].Line != 3+pageSize {
		t.Errorf("%d results, next %q", len(rest.Results), rest.Next)
	}
}

func TestStale(t *testing.T) {
	s := newServer(t)
	file := filepath.Join(s.tags.Root(), "src/foo.c")
	made := s.tags.Version()
	for _, c := range []struct {
		mtime time.Time
		want  bool
	}{
		{made.Add(-time.Hour), false},
		{made.Truncate(time.Second), false},
		{made.Add(2 * time.Second), true},
	} {
		if err := os.Chtimes(file, c.mtime, c.mtime); err != nil {
			t.Fatal(err)
		}
		var v fileView
		get(t, s, "/api/file", url.Values{"path": {"src/foo.c"}}, 200, &v)
		if v.Stale != c.want {
			t.Errorf("file %v after tags: stale %v", c.mtime.Sub(made), v.Stale)
		}
	}
}

func TestSuggestAPI(t *testing.T) {
	s := newServer(t)
	var names, files []string
	get(t, s, "/api/complete", url.Values{"prefix": {"fo"}}, 200, &names)
	get(t, s, "/api/files", url.Values{"q": {"src foo"}}, 200, &files)
	if fmt.Sprint(names, files) != "[foo] [src/foo.c]" {
		t.Errorf("%v %v", names, files)
	}
}

func TestBlameAPI(t *testing.T) {
	s := newServer(t)
	var failure map[string]string
	get(t, s, "/api/blame", url.Values{"path": {"calls.c"}, "from": {"1"}, "to": {"2"}}, 422, &failure)
	if !strings.Contains(failure["error"], "not a git repository") {
		t.Errorf("without a repository: %v", failure)
	}
	commit := func(msg string) {
		t.Helper()
		for _, args := range [][]string{{"init", "-q"}, {"add", "calls.c"}, {"commit", "-q", "-m", msg}} {
			cmd := exec.Command("git", append([]string{"-c", "user.name=Ann", "-c", "user.email=a@example.com", "-c", "commit.gpgsign=false"}, args...)...)
			cmd.Dir = s.tags.Root()
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("git %v: %v: %s", args, err, out)
			}
		}
	}
	commit("first")
	if err := os.WriteFile(filepath.Join(s.tags.Root(), "calls.c"), []byte("void calls(int x)\n{\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	commit("second\n\nWhy.")
	var b git.Blame
	get(t, s, "/api/blame", url.Values{"path": {"calls.c"}, "from": {"1"}, "to": {"1"}}, 200, &b)
	if len(b.Groups) != 1 || b.Groups[0].Commit.Summary != "second" {
		t.Fatalf("%+v", b)
	}
	var v blameView
	params := url.Values{"path": {"calls.c"}, "from": {"1"}, "to": {"1"}}
	get(t, s, "/api/blame", params, 200, &v)
	if v.Web != "" || v.Lookup != "" {
		t.Errorf("without a remote: %q %q", v.Web, v.Lookup)
	}
	cmd := exec.Command("git", "remote", "add", "origin", "git@github.com:o/r.git")
	cmd.Dir = s.tags.Root()
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	for _, c := range []struct {
		net    *Online
		remote string
		want   string
	}{
		{nil, "git@github.com:o/r.git", "https://github.com/o/r/commit/ "},
		{&Online{}, "git@github.com:o/r.git", "https://github.com/o/r/commit/ pulls"},
		{&Online{AlwaysLore: true}, "git@github.com:o/r.git", "https://github.com/o/r/commit/ mails"},
		{&Online{}, "https://github.com/torvalds/linux", "https://github.com/torvalds/linux/commit/ mails"},
		{&Online{}, "https://git.kernel.org/pub/scm/linux/kernel/git/stable/linux.git", " mails"},
		{&Online{}, "https://git.kernel.org/pub/scm/git/git.git", " "},
		{&Online{}, "https://example.com/r", " "},
		{&Online{}, "ssh://git@ssh.gitlab.example.com/g/r.git", "https://gitlab.example.com/g/r/-/commit/ merges"},
		{nil, "https://code.example.org/g/r", "https://code.example.org/g/r/-/commit/ "},
	} {
		cmd := exec.Command("git", "remote", "set-url", "origin", c.remote)
		cmd.Dir = s.tags.Root()
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		s.net = c.net
		v = blameView{}
		get(t, s, "/api/blame", params, 200, &v)
		if got := v.Web + " " + v.Lookup; got != c.want {
			t.Errorf("%s: got %q, want %q", c.remote, got, c.want)
		}
	}
	o := b.Groups[0].Origin
	var msg map[string]string
	get(t, s, "/api/commit", url.Values{"file": {"calls.c"}, "id": {o.Commit}}, 200, &msg)
	if msg["message"] != "second\n\nWhy." {
		t.Errorf("%v", msg)
	}
	get(t, s, "/api/blame/before", url.Values{
		"file": {"calls.c"}, "commit": {o.Commit}, "path": {o.Path}, "from": {"1"}, "to": {"1"},
		"parent": {o.Parent}, "parentPath": {o.ParentPath},
	}, 200, &b)
	if len(b.Groups) != 1 || b.Groups[0].Commit.Summary != "first" || b.Groups[0].Text[0] != "void calls(void)" {
		t.Errorf("%+v", b)
	}
}

func TestLookupsNeedPermission(t *testing.T) {
	s := newServer(t)
	post := func(api, site string) int {
		r := httptest.NewRequest("POST", "/api/"+api+"?file=calls.c&id=HEAD", nil)
		r.Host = "localhost"
		r.Header.Set("Sec-Fetch-Site", site)
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, r)
		return w.Code
	}
	for _, api := range []string{"pulls", "mails"} {
		if code := post(api, "same-origin"); code != 404 && code != 405 {
			t.Errorf("%s offline: status %d", api, code)
		}
	}
	cmd := exec.Command("git", "init", "-q")
	cmd.Dir = s.tags.Root()
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	cmd = exec.Command("git", "remote", "add", "origin", "https://github.com/o/r")
	cmd.Dir = s.tags.Root()
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	s.net = &Online{Forge: forge.New(func(context.Context, string) string { return "" }), Lore: lore.New()}
	for _, api := range []string{"pulls", "mails"} {
		if code := post(api, "cross-site"); code != 403 {
			t.Errorf("%s from another site: status %d", api, code)
		}
		// The bad commit ID is refused before anything is sent.
		if code := post(api, "same-origin"); code != 400 {
			t.Errorf("%s with a bad commit: status %d", api, code)
		}
		if w := request(s, "localhost", "/api/"+api+"?file=calls.c&id=HEAD"); w.Code == 200 {
			t.Errorf("GET %s was accepted", api)
		}
	}
}

func TestBadRequests(t *testing.T) {
	s := newServer(t)
	for target, status := range map[string]int{
		"/api/file?path=../x":                        400,
		"/api/file?path=/etc/passwd":                 400,
		"/api/file?path=src":                         400,
		"/api/file?path=none.c":                      404,
		"/api/tree?dir=..":                           400,
		"/api/def?name=.*":                           400,
		"/api/complete?prefix=-v":                    400,
		"/api/blame?path=../x&from=1&to=1":           400,
		"/api/blame?path=calls.c&from=1":             400,
		"/api/blame?path=big.h&from=1&to=900":        400,
		"/api/blame/before?file=../x&from=1&to=1":    400,
		"/api/blame/before?file=calls.c&from=1&to=1": 400,
		"/api/commit?file=calls.c&id=HEAD":           400,
		"/api/commit?file=/etc/passwd&id=HEAD":       400,
		"/api/def?name=foo&dir=none":                 400,
		"/api/def?name=foo&dir=../..":                400,
		"/api/ref?name=foo&file=../a.c":              400,
		"/api/ref?name=foo&cursor=9:9":               400,
		"/api/lines?path=big.h&from=0":               400,
		"/api/lines?path=x&from=1&count=9e":          400,
	} {
		if w := request(s, "localhost", target); w.Code != status {
			t.Errorf("%s: status %d, want %d: %s", target, w.Code, status, w.Body)
		}
	}
}

func TestCacheIsBounded(t *testing.T) {
	c := newCache(10)
	c.add("a", 1, 4)
	c.add("b", 2, 4)
	c.get("a")
	c.add("c", 3, 4) // Evicts b, the least recently used.
	c.add("huge", 4, 11)
	c.add("a", 5, 6)
	if _, ok := c.get("b"); ok || c.size != 10 || len(c.items) != 2 {
		t.Errorf("size %d, items %v", c.size, c.items)
	}
	if v, _ := c.get("a"); v != 5 {
		t.Errorf("a = %v", v)
	}
}
