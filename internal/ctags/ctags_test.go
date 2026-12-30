package ctags

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/orimanabu/srcnavi/internal/tagger"
)

var ctx = context.Background()

func write(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, text := range files {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func open(t *testing.T, dir string) *Client {
	t.Helper()
	c, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

const header = "!_TAG_FILE_SORTED\t1\t//\n!_TAG_OUTPUT_MODE\tu-ctags\t//\n"

func places(p *tagger.Page) string {
	var s []string
	for _, l := range p.Results {
		s = append(s, fmt.Sprintf("%s:%d", l.Path, l.Line))
	}
	return strings.Join(s, " ")
}

func TestParse(t *testing.T) {
	for line, want := range map[string]string{
		"/^int f(void) { return 0; } \\/\\/ \\$$/;\"\tf\ttyperef:typename:int": `0 "int f(void) { return 0; } // $" true`,
		"/^#define M(/;\"\td\tfile:":      `0 "#define M(" false`,
		"/^a\\\\\\\\b\tc$/;\"\tf\tline:7": `7 "a\\\\b\tc" true`,
		"?^a\\?b$?":                       `0 "a?b" true`,
		"12;/^x;\"\t$/;\"\tm\tline:13":    `12 "x;\"\t" true`,
		"12;\"\td\tline:12":               `12 "" false`,
		"12":                              `12 "" false`,
		"/^cost $5 {$/;\"\tf":             `0 "cost $5 {" true`,
		"/^\xe3\x81 x$/;\"\tf":            `0 "` + "\uFFFD" + ` x" true`,
		"/^open":                          "bad", "": "bad", "x": "bad",
	} {
		var e entry
		got := "bad"
		if e.parse([]byte(line)) {
			got = fmt.Sprintf("%d %q %v", e.line, e.pattern, e.whole)
		}
		if got != want {
			t.Errorf("%q:\n got %s\nwant %s", line, got, want)
		}
	}
}

func TestCleanPath(t *testing.T) {
	for in, want := range map[string]string{
		"a/b.c": "a/b.c", "./a.c": "a.c", "a//b.c": "a/b.c", "a/../b.c": "b.c", ".x/a.c": ".x/a.c",
		"../a.c": "", "a/../../b.c": "", "/root/a.c": "a.c", "/link/x/a.c": "x/a.c", "/rootless/a.c": "",
		"/etc/passwd": "", "/root/../etc/passwd": "", `a\tb.c`: "a\tb.c", `a\x20\\b.c`: `a \b.c`,
	} {
		if got := cleanPath([]byte(in), true, []string{"/root", "/link"}); got != want {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
	if got := cleanPath([]byte(`a\tb.c`), false, nil); got != `a\tb.c` {
		t.Errorf("without escapes: %q", got)
	}
}

func TestOpen(t *testing.T) {
	dir := t.TempDir()
	if _, err := Open(dir); !errors.Is(err, tagger.ErrNoTags) {
		t.Errorf("no tags: %v", err)
	}
	write(t, dir, map[string]string{"tags": header, "sub/tags/x.c": "", "no/tags": "hello\n", "unsorted/tags": "!_TAG_FILE_SORTED\t0\t//\n", "fold/tags": "!_TAG_FILE_SORTED\t2\t//\n", "empty/tags": ""})
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	// A directory with the name "tags" does not count.
	if c := open(t, filepath.Join(dir, "sub/tags")); c.Root() != real {
		t.Errorf("root %s, want %s", c.Root(), real)
	}
	for sub, want := range map[string]string{"no": "not a tags file", "empty": "not a tags file", "unsorted": "--sort=yes", "fold": "--sort=yes"} {
		if _, err := Open(filepath.Join(dir, sub)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", sub, err)
		}
	}
}

// TestSearch checks every name in a file with many blocks.
func TestSearch(t *testing.T) {
	var b strings.Builder
	b.WriteString(header)
	count := map[string]int{}
	var names []string
	for i := range 3000 {
		n := fmt.Sprintf("n%05d", i*2)
		names = append(names, n)
		count[n] = 1
		switch {
		case i%500 == 7:
			count[n] = 400 // Longer than a block.
		case i%7 == 0:
			count[n] = 3
		}
		for j := range count[n] {
			long := ""
			if i%900 == 5 {
				long = strings.Repeat("x", 3*blockSize)
			}
			fmt.Fprintf(&b, "%s\tf%04d.c\t%d;\"\tv\t%s\n", n, j, i+1, long)
		}
	}
	dir := t.TempDir()
	write(t, dir, map[string]string{"tags": b.String()})
	c := open(t, dir)
	for i, n := range names {
		p, err := c.Find(ctx, tagger.Query{Kind: tagger.Definition, Name: n, Limit: 1000})
		if err != nil || len(p.Results) != count[n] {
			t.Fatalf("%s: %d results, want %d, %v", n, len(p.Results), count[n], err)
		}
		missing := fmt.Sprintf("n%05d", i*2+1)
		if p, err := c.Find(ctx, tagger.Query{Kind: tagger.Definition, Name: missing, Limit: 1}); err != nil || len(p.Results) != 0 {
			t.Fatalf("%s: %v, %v", missing, p, err)
		}
	}
	got, err := c.Complete(ctx, "n", 5000)
	if err != nil || strings.Join(got, " ") != strings.Join(names, " ") {
		t.Errorf("completed %d names, want %d, %v", len(got), len(names), err)
	}
}

func TestFind(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, map[string]string{
		"a.c":     "// New line\nstruct a { int x; };\nstruct b {\n\tint x;\n};\nstruct c {\n\tint x;\n};\n",
		"lib/b.c": "int x;\nint x_used = x;\n",
		"lib/c.c": "int moved;\n",
		"tags": header +
			"moved\tlib/c.c\t/^int moved(void)$/;\"\tf\tline:9\n" +
			"x\t../../../../etc/passwd\t1;\"\tv\n" +
			"x\ta.c\t/^\tint x;$/;\"\tm\tstruct:b\n" +
			"x\ta.c\t/^\tint x;$/;\"\tm\tstruct:c\n" +
			"x\ta.c\t/^struct a { int x; };$/;\"\tm\tstruct:a\n" +
			"x\tgone.c\t/^int x;$/;\"\tv\n" +
			"x\tlib/b.c\t/^int x;$/;\"\tv\n",
	})
	c := open(t, dir)
	for _, tc := range []struct {
		q    tagger.Query
		want string
	}{
		{tagger.Query{Name: "x"}, "a.c:2 a.c:4 a.c:7 gone.c:1 lib/b.c:1"},
		{tagger.Query{Name: "x", File: "lib/b.c"}, "lib/b.c:1 a.c:2 a.c:4 a.c:7 gone.c:1"},
		{tagger.Query{Name: "x", Dir: "lib"}, "lib/b.c:1"},
		{tagger.Query{Name: "moved"}, "lib/c.c:1"},
		{tagger.Query{Name: "x_used"}, ""},
	} {
		for limit := 1; limit <= 6; limit++ {
			tc.q.Kind, tc.q.Limit, tc.q.Cursor = tagger.Definition, limit, ""
			var got []string
			for {
				p, err := c.Find(ctx, tc.q)
				if err != nil || len(p.Results) > limit || len(got) > 9 {
					t.Fatalf("%+v: %v", tc.q, err)
				}
				if s := places(p); s != "" {
					got = append(got, s)
				}
				if tc.q.Cursor = p.Next; p.Next == "" {
					break
				}
			}
			if s := strings.Join(got, " "); s != tc.want {
				t.Errorf("%+v: got %s, want %s", tc.q, s, tc.want)
			}
		}
	}
	if p, err := c.Find(ctx, tagger.Query{Kind: tagger.Reference, Name: "x", Limit: 9}); err != nil || len(p.Results) != 0 {
		t.Errorf("references: %v, %v", p, err)
	}
	if _, err := c.Find(ctx, tagger.Query{Kind: tagger.Definition, Name: "x y"}); !errors.Is(err, tagger.ErrBadName) {
		t.Errorf("bad name: %v", err)
	}
}

func TestFileAndUpdate(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, map[string]string{
		"a.c":  "int f(void) { return g(); }\nint h;\n",
		"tags": header + "f\ta.c\t/^int f(void) { return g(); }$/;\"\tf\ng\tb.c\t1;\"\tf\n",
	})
	c := open(t, dir)
	ft, err := c.File(ctx, "a.c")
	if err != nil || fmt.Sprint(ft.Defs, ft.Refs, ft.Syms) != "map[f:[1]] map[f:true g:true] map[]" {
		t.Errorf("%+v, %v", ft, err)
	}
	write(t, dir, map[string]string{"tags": header + "h\ta.c\t2;\"\tv\n"})
	later := time.Now().Add(time.Minute)
	if err := os.Chtimes(filepath.Join(dir, "tags"), later, later); err != nil {
		t.Fatal(err)
	}
	ft, err = c.File(ctx, "a.c")
	if err != nil || fmt.Sprint(ft.Defs, ft.Refs) != "map[h:[2]] map[h:true]" {
		t.Errorf("after update: %+v, %v", ft, err)
	}
}

func TestComplete(t *testing.T) {
	dir := t.TempDir()
	tags := header
	for _, n := range []string{"FOO_c", "Foo", "__anon12", "foo bar", "foo_a", "foo_a", "foo_b", "fox"} {
		tags += n + "\ta.c\t1;\"\tv\n"
	}
	write(t, dir, map[string]string{"tags": tags, "lib/Foo.c": "", ".git/foo.c": "", ".x/foo.c": ""})
	c := open(t, dir)
	for _, tc := range []struct {
		prefix string
		limit  int
		want   string
	}{
		{"foo", 9, "foo_a foo_b FOO_c Foo"}, {"FOO", 9, "FOO_c Foo foo_a foo_b"}, {"foo", 1, "foo_a"}, {"foo", 3, "foo_a foo_b FOO_c"},
		{"oo", 9, ""}, {"__anon", 9, ""}, {"zzz", 9, ""},
	} {
		got, err := c.Complete(ctx, tc.prefix, tc.limit)
		if err != nil || strings.Join(got, " ") != tc.want {
			t.Errorf("%s %d: %v, %v; want %s", tc.prefix, tc.limit, got, err, tc.want)
		}
	}
	if got, err := c.FindPaths(ctx, "foo", 9); err != nil || strings.Join(got, " ") != "lib/Foo.c" {
		t.Errorf("paths: %v, %v", got, err)
	}
}

// TestRealCtags compares the lines found from patterns with those of ctags.
func TestRealCtags(t *testing.T) {
	out, err := exec.Command("ctags", "--version").Output()
	if err != nil || !strings.Contains(string(out), "Universal Ctags") {
		t.Skip("Universal Ctags is not installed")
	}
	dir := t.TempDir()
	write(t, dir, map[string]string{
		"a.c":       "#define M(a) \"a/b\\\\\" $\nstruct a { int x; };\nstruct b {\n\tint x;\n};\nint f(void) { return 0; } // $\n",
		"sub/a b.c": "int f2(int a,\n\tint b)\n{\n\treturn a;\n}\n" + "int crlf;\r\n",
		"p.py":      "class K:\n    def m(self):\n        pass\n    def f(self): pass\n",
	})
	run := func(args ...string) string {
		cmd := exec.Command("ctags", append([]string{"--options=NONE"}, args...)...)
		cmd.Dir = dir
		out, err := cmd.Output()
		if err != nil {
			t.Fatal(err)
		}
		return string(out)
	}
	truth := run("-R", "-x", "--_xformat=%N\t%F:%n", "a.c", "sub", "p.py")
	for _, args := range [][]string{{}, {"-n"}, {"--fields=+n"}, {"--excmd=combine"}, {"--excmd=pattern"}, {"--output-format=e-ctags"}, {"--tag-relative=always"}} {
		run(append(args, "-R", ".")...)
		c := open(t, dir)
		n := 0
		for l := range strings.Lines(truth) {
			name, place, _ := strings.Cut(strings.TrimSpace(l), "\t")
			p, err := c.Find(ctx, tagger.Query{Kind: tagger.Definition, Name: name, Limit: 99})
			if err != nil || !strings.Contains(" "+places(p)+" ", " "+place+" ") {
				t.Errorf("%v: %s is at %s, but got %q, %v", args, name, place, places(p), err)
			}
			n++
		}
		if n < 10 {
			t.Errorf("only %d names: %s", n, truth)
		}
	}
}
