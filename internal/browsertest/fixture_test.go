// Package browsertest tests the web interface in Chrome. The tests are skipped
// if a program they need is missing, unless SRCNAVI_BROWSER_TEST=required.
package browsertest

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/orimanabu/srcnavi/internal/command"
	"github.com/orimanabu/srcnavi/internal/forge"
	"github.com/orimanabu/srcnavi/internal/git"
	"github.com/orimanabu/srcnavi/internal/gtags"
	"github.com/orimanabu/srcnavi/internal/lore"
	"github.com/orimanabu/srcnavi/internal/server"
	"github.com/orimanabu/srcnavi/internal/tagger"
)

var shared struct {
	once   sync.Once
	chrome *chrome
	err    error
}

func TestMain(m *testing.M) {
	code := m.Run()
	if shared.chrome != nil {
		shared.chrome.stop()
	}
	os.Exit(code)
}

// need skips the test, or fails it where the tests are required.
func need(t *testing.T, ok bool, what string) {
	t.Helper()
	if ok {
		return
	}
	if os.Getenv("SRCNAVI_BROWSER_TEST") == "required" {
		t.Fatalf("%s is missing", what)
	}
	t.Skipf("%s is missing", what)
}

// browser starts Chrome for the first test. All tests share it.
func browser(t *testing.T) *chrome {
	t.Helper()
	path := findChrome()
	need(t, path != "", "Chrome")
	shared.once.Do(func() { shared.chrome, shared.err = startChrome(path) })
	must(t, shared.err)
	return shared.chrome
}

type files map[string]string

// tree is a source tree in a temporary directory.
type tree struct {
	t   *testing.T
	dir string
	day int
}

func newTree(t *testing.T, content files) *tree {
	t.Helper()
	if testing.Short() {
		t.Skip("browser tests are slow")
	}
	need(t, findChrome() != "", "Chrome")
	for _, name := range []string{"gtags", "global", "git"} {
		_, err := exec.LookPath(name)
		need(t, err == nil, name)
	}
	tr := &tree{t: t, dir: t.TempDir()}
	tr.write(content)
	return tr
}

func (tr *tree) write(content files) {
	tr.t.Helper()
	for name, text := range content {
		p := filepath.Join(tr.dir, name)
		must(tr.t, os.MkdirAll(filepath.Dir(p), 0o755))
		must(tr.t, os.WriteFile(p, []byte(text), 0o644))
	}
}

func (tr *tree) run(name string, args ...string) {
	tr.t.Helper()
	tr.day++
	date := time.Date(2026, 3, tr.day, 12, 0, 0, 0, time.UTC).Format(time.RFC3339)
	cmd := exec.Command(name, args...)
	cmd.Dir = tr.dir
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=Ann", "GIT_AUTHOR_EMAIL=ann@example.com", "GIT_AUTHOR_DATE="+date,
		"GIT_COMMITTER_NAME=Ann", "GIT_COMMITTER_EMAIL=ann@example.com", "GIT_COMMITTER_DATE="+date)
	if out, err := cmd.CombinedOutput(); err != nil {
		tr.t.Fatalf("%s %v: %v: %s", name, args, err, out)
	}
}

func (tr *tree) commit(message string) {
	tr.t.Helper()
	tr.run("git", "add", "-A")
	tr.run("git", "commit", "-q", "-m", message)
}

// serve makes the tags and starts the server. A nil network means offline.
func (tr *tree) serve(network http.RoundTripper) string {
	tr.t.Helper()
	tr.run("gtags")
	return tr.start(network, "")
}

// start starts the server with the tags that are there.
func (tr *tree) start(network http.RoundTripper, label string) string {
	tr.t.Helper()
	tags, err := gtags.Open(context.Background(), command.NewRunner(4), "global", tr.dir, label)
	must(tr.t, err)
	return tr.startWith(tags, network)
}

func (tr *tree) startWith(tags tagger.Backend, network http.RoundTripper) string {
	tr.t.Helper()
	var online *server.Online
	if network != nil {
		online = &server.Online{Forge: forge.New(func(context.Context, string) string { return "" }), Lore: lore.New()}
		online.Forge.HTTP = &http.Client{Transport: network}
		online.Lore.HTTP = &http.Client{Transport: network}
	}
	s, err := server.New(tags, git.New(command.NewRunner(4), tags.Root()), online, nil)
	must(tr.t, err)
	srv := httptest.NewServer(s.Handler())
	tr.t.Cleanup(srv.Close)
	return srv.URL
}

// network answers requests to other sites in place of the internet.
type network func(url string) (status int, body string)

func (n network) RoundTrip(r *http.Request) (*http.Response, error) {
	status, body := n(r.URL.String())
	return &http.Response{
		StatusCode: status, Status: http.StatusText(status), Request: r, Header: http.Header{},
		Body: io.NopCloser(strings.NewReader(body)),
	}, nil
}
