package gtags

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/orimanabu/srcnavi/internal/command"
	"github.com/orimanabu/srcnavi/internal/tagger"
)

func TestParse(t *testing.T) {
	name, line, rest, ok := parseCxref([]byte("foo                 2 a b.c            int x = foo();"))
	if !ok || string(name) != "foo" || line != 2 || !strings.HasPrefix(string(rest), "a b.c ") {
		t.Errorf("cxref: %q %d %q %v", name, line, rest, ok)
	}
	loc, ok := parseCtagsMod([]byte("a b.c\t12\t\tx\ty"))
	if !ok || loc != (tagger.Location{Path: "a b.c", Line: 12, Text: "x\ty"}) {
		t.Errorf("ctags-mod: %+v %v", loc, ok)
	}
	for _, bad := range []string{"", "foo", "foo x y", "a\tb\tc", "a\t1"} {
		if _, _, _, ok := parseCxref([]byte(bad)); ok {
			t.Errorf("cxref accepted %q", bad)
		}
		if _, ok := parseCtagsMod([]byte(bad)); ok {
			t.Errorf("ctags-mod accepted %q", bad)
		}
	}
}

// newTree indexes a small C tree in a temporary directory.
func newTree(t *testing.T, files map[string]string) *Client {
	t.Helper()
	if _, err := exec.LookPath("gtags"); err != nil {
		t.Skip("gtags is not installed")
	}
	dir := t.TempDir()
	for name, text := range files {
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
	cmd.Env = cleanEnv(os.Environ())
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("gtags: %v: %s", err, out)
	}
	c, err := Open(context.Background(), command.NewRunner(2), "global", dir, "")
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func tree(t *testing.T) *Client {
	return newTree(t, map[string]string{
		"a/first.c":   "int use1(void)\n{\n\treturn foo();\n}\n",
		"lib/foo.c":   "int foo(void)\n{\n\treturn local;\n}\nint again(void)\n{\n\treturn foo() + foo();\n}\n",
		"lib/a b.c":   "int use2(void)\n{\n\treturn foo();\n}\n",
		"lib/-dash.c": "int use3(void)\n{\n\treturn foo();\n}\n",
		"notes.txt":   "foo\n",
	})
}

func paths(p *tagger.Page) string {
	var s []string
	for _, l := range p.Results {
		s = append(s, fmt.Sprintf("%s:%d", l.Path, l.Line))
	}
	return strings.Join(s, ",")
}

func TestFind(t *testing.T) {
	c := tree(t)
	for _, tc := range []struct {
		q    tagger.Query
		want string
	}{
		{tagger.Query{Kind: tagger.Definition, Name: "foo"}, "lib/foo.c:1"},
		{tagger.Query{Kind: tagger.Reference, Name: "foo"}, "a/first.c:3,lib/-dash.c:3,lib/a b.c:3,lib/foo.c:7"},
		{tagger.Query{Kind: tagger.Reference, Name: "foo", File: "lib/foo.c"}, "lib/foo.c:7,lib/-dash.c:3,lib/a b.c:3,a/first.c:3"},
		{tagger.Query{Kind: tagger.Reference, Name: "foo", File: "lib/a b.c"}, "lib/a b.c:3,lib/-dash.c:3,lib/foo.c:7,a/first.c:3"},
		{tagger.Query{Kind: tagger.Reference, Name: "foo", File: "lib/-dash.c", Dir: "a"}, "a/first.c:3"},
		{tagger.Query{Kind: tagger.Reference, Name: "foo", File: "notes.txt", Dir: "lib"}, "lib/-dash.c:3,lib/a b.c:3,lib/foo.c:7"},
		{tagger.Query{Kind: tagger.Symbol, Name: "local"}, "lib/foo.c:3"},
		{tagger.Query{Kind: tagger.Symbol, Name: "foo"}, ""},
		{tagger.Query{Kind: tagger.Definition, Name: "fo"}, ""},
	} {
		tc.q.Limit = 100
		p, err := c.Find(context.Background(), tc.q)
		if err != nil || p.Next != "" || paths(p) != tc.want {
			t.Errorf("%+v: got %s, next %q, err %v; want %s", tc.q, paths(p), p.Next, err, tc.want)
		}
	}
}

func TestFindPagesCoverEveryResultOnce(t *testing.T) {
	c := tree(t)
	for limit := 1; limit <= 4; limit++ {
		var got []string
		q := tagger.Query{Kind: tagger.Reference, Name: "foo", File: "lib/foo.c", Limit: limit}
		for n := 0; ; n++ {
			p, err := c.Find(context.Background(), q)
			if err != nil || n > 4 || len(p.Results) > limit {
				t.Fatalf("limit %d page %d: %v", limit, n, err)
			}
			got = append(got, paths(p))
			if p.Next == "" {
				break
			}
			q.Cursor = p.Next
		}
		if s := strings.Join(got, ","); s != "lib/foo.c:7,lib/-dash.c:3,lib/a b.c:3,a/first.c:3" {
			t.Errorf("limit %d: %s", limit, s)
		}
	}
}

func TestFindRejectsBadInput(t *testing.T) {
	c := &Client{runner: command.NewRunner(1), bin: "false"}
	for _, name := range []string{"", ".*", "a b", "-v", "a;b", "1a", "a.b", "a\n"} {
		if _, err := c.Find(context.Background(), tagger.Query{Kind: tagger.Definition, Name: name}); !errors.Is(err, tagger.ErrBadName) {
			t.Errorf("%q: %v", name, err)
		}
	}
	for _, cur := range []string{"x", "1:0", "-1:0", "0:-1", "0"} {
		if _, err := c.Find(context.Background(), tagger.Query{Kind: tagger.Definition, Name: "a", Cursor: cur}); !errors.Is(err, tagger.ErrBadCursor) {
			t.Errorf("%q: %v", cur, err)
		}
	}
}

func TestFile(t *testing.T) {
	c := tree(t)
	tags, err := c.File(context.Background(), "lib/foo.c")
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(tags.Defs) != "map[again:[5] foo:[1]]" || !tags.Refs["foo"] || !tags.Syms["local"] {
		t.Errorf("got %+v", tags)
	}
	if tags, err := c.File(context.Background(), "notes.txt"); tags != nil || err != nil {
		t.Errorf("untagged file: %v, %v", tags, err)
	}
}

// labelConfig has a label that also reads files ending in .zz as C.
const labelConfig = "default:\\\n\t:langmap=c\\:.c.h:\nextra:\\\n\t:langmap=c\\:.c.h.zz:\n"

func TestLabel(t *testing.T) {
	t.Setenv("GTAGSLABEL", "extra") // For gtags.
	root := newTree(t, map[string]string{"gtags.conf": labelConfig, "a.zz": "int zz(void)\n{\n\treturn 0;\n}\n"}).Root()
	for _, tc := range []struct{ env, label, used string }{
		{"", "", ""}, {"", "extra", "extra"}, {"extra", "", "extra"}, {"default", "extra", "extra"},
	} {
		t.Setenv("GTAGSLABEL", tc.env)
		if tc.env == "" {
			os.Unsetenv("GTAGSLABEL")
		}
		c, err := Open(context.Background(), command.NewRunner(2), "global", root, tc.label)
		if err != nil {
			t.Fatal(err)
		}
		tags, err := c.File(context.Background(), "a.zz")
		if err != nil || tags == nil {
			t.Fatalf("%+v: %v, %v", tc, tags, err)
		}
		if !strings.Contains(c.Traits().Update, tc.used) || tags.Empty() != (tc.used == "") {
			t.Errorf("%+v: %+v, tags %+v", tc, c.Traits(), tags)
		}
	}
	_, err := Open(context.Background(), command.NewRunner(2), "global", root, "nope")
	if err == nil || !strings.Contains(err.Error(), "label 'nope' not found") || strings.Contains(err.Error(), "run gtags") {
		t.Errorf("unknown label: %v", err)
	}
}

func TestOpenWithoutTags(t *testing.T) {
	if _, err := Open(context.Background(), command.NewRunner(1), "global", t.TempDir(), ""); !errors.Is(err, tagger.ErrNoTags) {
		t.Errorf("tree without tags: %v", err)
	}
}
