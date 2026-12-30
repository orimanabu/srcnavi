package source

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"testing"

	"github.com/orimanabu/srcnavi/internal/tagger"
)

func TestTreeStaysInsideRoot(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "root")
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.MkdirAll(filepath.Join(root, "sub"), 0o755))
	must(os.MkdirAll(filepath.Join(root, ".git"), 0o755))
	must(os.WriteFile(filepath.Join(base, "secret"), []byte("x"), 0o644))
	must(os.WriteFile(filepath.Join(root, ".git/config"), []byte("x"), 0o644))
	must(os.WriteFile(filepath.Join(root, "sub/a.c"), []byte("x"), 0o644))
	must(os.Symlink("../secret", filepath.Join(root, "out")))
	must(os.Symlink(base, filepath.Join(root, "outdir")))
	must(os.Symlink("sub/a.c", filepath.Join(root, "in")))
	must(syscall.Mkfifo(filepath.Join(root, "pipe"), 0o644))

	tree, err := OpenTree(root)
	must(err)
	for _, name := range []string{"../secret", "/etc/passwd", "out", "outdir/secret", "sub/../../secret", "", "sub", "pipe", ".git/config", "none", "a\x00b"} {
		if f, _, err := tree.Open(name); err == nil {
			f.Close()
			t.Errorf("opened %q", name)
		}
	}
	for _, name := range []string{"sub/a.c", "in"} {
		f, _, err := tree.Open(name)
		must(err)
		f.Close()
	}
	got, err := tree.List(".")
	must(err)
	if fmt.Sprint(got) != "[{sub true} {in false}]" {
		t.Errorf("list: %v", got)
	}
	for _, dir := range []string{"..", "outdir", ".git"} {
		if _, err := tree.List(dir); err == nil || tree.IsDir(dir) {
			t.Errorf("listed %q", dir)
		}
	}
	if _, err := tree.List("../root"); !errors.Is(err, ErrBadPath) {
		t.Errorf("got %v", err)
	}
}

func TestLineIndex(t *testing.T) {
	for _, n := range []int{0, 1, 99, 100, 101, 1234} {
		for _, end := range []string{"\n", ""} {
			var want []string
			for i := 1; i <= n; i++ {
				want = append(want, fmt.Sprintf("line %d", i))
			}
			text := strings.Join(want, "\n")
			if n > 0 {
				text += end
			}
			r := strings.NewReader(text)
			x, err := NewLineIndex(r)
			if err != nil || x.Lines != n {
				t.Fatalf("n=%d: %d lines, %v", n, x.Lines, err)
			}
			for _, from := range []int{1, 2, 100, 101, n - 1, n, n + 1} {
				for _, count := range []int{1, 100, 250} {
					got, err := x.Read(r, from, count)
					var exp []string
					if from >= 1 && from <= n {
						exp = want[from-1 : min(from-1+count, n)]
					}
					if err != nil || strings.Join(got, "|") != strings.Join(exp, "|") {
						t.Fatalf("n=%d from=%d count=%d: %v, %v", n, from, count, got, err)
					}
				}
			}
		}
	}
}

func TestRender(t *testing.T) {
	src := "/* foo <b>\n * foo */\n#define MAX(x) foo(x)\nint foo(int a)\n{\n\treturn bar(\"foo\") + a < 10UL;\n}\n"
	tags := &tagger.FileTags{
		Defs: map[string][]int{"foo": {4}, "MAX": {3}},
		Refs: map[string]bool{"bar": true},
		Syms: map[string]bool{"a": true, "UL": true},
	}
	out := Render("x.c", SplitLines([]byte(src)), tags)
	for _, want := range []string{
		`<a class="d">foo</a>`, `<a class="r">foo</a>`, `<a class="d">MAX</a>`,
		`<a class="r">bar</a>`, `<a class="s">a</a>`, `foo &lt;b&gt;`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %s in\n%s", want, out)
		}
	}
	if n := strings.Count(out, ">foo</a>"); n != 2 {
		t.Errorf("%d links to foo, want 2: comments and strings must not link", n)
	}
	if strings.Contains(out, ">UL</a>") {
		t.Error("number suffix became a link")
	}
	checkText(t, out, src)
}

var tagRE = regexp.MustCompile(`<[^>]*>`)

// checkText verifies that removing the markup gives the source back, and that
// blocks are balanced.
func checkText(t *testing.T, out, src string) {
	t.Helper()
	text := strings.NewReplacer("&lt;", "<", "&gt;", ">", "&#34;", `"`, "&#39;", "'", "&amp;", "&").Replace(tagRE.ReplaceAllString(out, ""))
	if text != src {
		t.Errorf("text changed:\n%q\n%q", text, src)
	}
	if a, b := strings.Count(out, "<div"), strings.Count(out, "</div>"); a != b {
		t.Errorf("%d <div> but %d </div>", a, b)
	}
}

func TestRenderKeepsText(t *testing.T) {
	long := strings.Repeat("int x;\n", 250)
	for name, src := range map[string]string{
		"a.c": long, "b.txt": long, "c.c": "\n\n\n", "d.c": "int a;\n\n\n", "e.py": "x = 'a'\n",
		"f.c": "/* unterminated\n\n", "g.c": "int a\r;\nint b;\n", "Makefile": "a: b\n\techo $<\n", "h.c": "日本語 x;\n",
	} {
		out := Render(name, SplitLines([]byte(src)), nil)
		checkText(t, out, src)
		if n := strings.Count(out, `class="l"`); n != strings.Count(src, "\n") {
			t.Errorf("%s: %d lines", name, n)
		}
	}
	if out := Render("a.c", nil, nil); out != "" {
		t.Errorf("empty file: %q", out)
	}
}

func TestRenderPlain(t *testing.T) {
	out := RenderPlain([]string{"#define A <1>", strings.Repeat("x", 20000)}, 101)
	if !strings.Contains(out, `data-n="102"`) || !strings.Contains(out, `<a class="u">A</a> &lt;1&gt;`) || len(out) > 11000 {
		t.Errorf("got %d bytes: %.200s", len(out), out)
	}
}
