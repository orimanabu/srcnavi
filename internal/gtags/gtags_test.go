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
)

func TestParse(t *testing.T) {
	name, line, rest, ok := parseCxref([]byte("foo                 2 a b.c            int x = foo();"))
	if !ok || string(name) != "foo" || line != 2 || !strings.HasPrefix(string(rest), "a b.c ") {
		t.Errorf("cxref: %q %d %q %v", name, line, rest, ok)
	}
	loc, ok := parseCtagsMod([]byte("a b.c\t12\t\tx\ty"))
	if !ok || loc != (Location{"a b.c", 12, "x\ty"}) {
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

func TestPhases(t *testing.T) {
	for _, c := range []struct{ file, dir, want string }{
		{"", "", "[{ }]"},
		{"a.c", "", "[{a.c } { }]"},
		{"x/a.c", "", "[{x/a.c } { x} { }]"},
		{"x/a.c", "x", "[{x/a.c } { x}]"},
		{"x/y/a.c", "x", "[{x/y/a.c } { x/y} { x}]"},
		{"x/a.c", "z", "[{ z}]"},
	} {
		if got := fmt.Sprint(phases(c.file, c.dir)); got != c.want {
			t.Errorf("phases(%q, %q) = %s, want %s", c.file, c.dir, got, c.want)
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

func paths(p *Page) string {
	var s []string
	for _, l := range p.Results {
		s = append(s, fmt.Sprintf("%s:%d", l.Path, l.Line))
	}
	return strings.Join(s, ",")
}

func TestFind(t *testing.T) {
	c := tree(t)
	for _, tc := range []struct {
		q    Query
		want string
	}{
		{Query{Kind: Definition, Name: "foo"}, "lib/foo.c:1"},
		{Query{Kind: Reference, Name: "foo"}, "a/first.c:3,lib/-dash.c:3,lib/a b.c:3,lib/foo.c:7"},
		{Query{Kind: Reference, Name: "foo", File: "lib/foo.c"}, "lib/foo.c:7,lib/-dash.c:3,lib/a b.c:3,a/first.c:3"},
		{Query{Kind: Reference, Name: "foo", File: "lib/a b.c"}, "lib/a b.c:3,lib/-dash.c:3,lib/foo.c:7,a/first.c:3"},
		{Query{Kind: Reference, Name: "foo", File: "lib/-dash.c", Dir: "a"}, "a/first.c:3"},
		{Query{Kind: Reference, Name: "foo", File: "notes.txt", Dir: "lib"}, "lib/-dash.c:3,lib/a b.c:3,lib/foo.c:7"},
		{Query{Kind: Symbol, Name: "local"}, "lib/foo.c:3"},
		{Query{Kind: Symbol, Name: "foo"}, ""},
		{Query{Kind: Definition, Name: "fo"}, ""},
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
		q := Query{Kind: Reference, Name: "foo", File: "lib/foo.c", Limit: limit}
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
		if _, err := c.Find(context.Background(), Query{Kind: Definition, Name: name}); !errors.Is(err, ErrBadName) {
			t.Errorf("%q: %v", name, err)
		}
	}
	for _, cur := range []string{"x", "1:0", "-1:0", "0:-1", "0"} {
		if _, err := c.Find(context.Background(), Query{Kind: Definition, Name: "a", Cursor: cur}); !errors.Is(err, ErrBadCursor) {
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
		if c.Label() != tc.used || tags.Empty() != (tc.used == "") {
			t.Errorf("%+v: label %q, tags %+v", tc, c.Label(), tags)
		}
	}
	_, err := Open(context.Background(), command.NewRunner(2), "global", root, "nope")
	if err == nil || !strings.Contains(err.Error(), "label 'nope' not found") || strings.Contains(err.Error(), "run gtags") {
		t.Errorf("unknown label: %v", err)
	}
}

func TestOpenWithoutTags(t *testing.T) {
	if _, err := Open(context.Background(), command.NewRunner(1), "global", t.TempDir(), ""); err == nil {
		t.Error("no error for a tree without tags")
	}
}
