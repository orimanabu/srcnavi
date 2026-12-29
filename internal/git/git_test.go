package git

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

	"github.com/orimanabu/srcnavi/internal/command"
)

type repo struct {
	t   *testing.T
	dir string
	n   int
}

func newRepo(t *testing.T) *repo {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	r := &repo{t: t, dir: t.TempDir()}
	r.git("init", "-q", "-b", "main")
	return r
}

func (r *repo) git(args ...string) string {
	r.t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = r.dir
	day := fmt.Sprintf("2020-01-%02dT23:30:00-0500", r.n+1)
	cmd.Env = append(gitEnv(os.Environ()), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=Ann", "GIT_AUTHOR_EMAIL=a@example.com", "GIT_AUTHOR_DATE="+day,
		"GIT_COMMITTER_NAME=Ann", "GIT_COMMITTER_EMAIL=a@example.com", "GIT_COMMITTER_DATE="+day)
	out, err := cmd.CombinedOutput()
	if err != nil {
		r.t.Fatalf("git %v: %v: %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func (r *repo) write(name, text string) {
	r.t.Helper()
	p := filepath.Join(r.dir, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		r.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
		r.t.Fatal(err)
	}
}

func (r *repo) commit(msg string) string {
	r.t.Helper()
	r.git("add", "-A")
	r.git("commit", "-q", "-m", msg)
	r.n++
	return r.git("rev-parse", "HEAD")
}

func (r *repo) client() *Client { return New(command.NewRunner(2), r.dir) }

// describe shows a result as "first line:summary:line count".
func describe(b *Blame) string {
	var s []string
	for _, g := range b.Groups {
		name := g.Commit.Summary
		if g.Commit.Uncommitted {
			name = "-"
		}
		s = append(s, fmt.Sprintf("%d:%s:%d", g.Line, name, len(g.Text)))
	}
	return strings.Join(s, " ")
}

func TestBlameAndBefore(t *testing.T) {
	ctx := context.Background()
	r := newRepo(t)
	r.write("old name.c", "one\ntwo\nthree\nfour\nfive\nsix\n")
	first := r.commit("first")
	r.write("old name.c", "one\n  two\n  three\nfour\nfive\nsix\n")
	r.commit("indent")
	r.git("mv", "old name.c", "dir.c")
	r.write("dir.c", "one\n  two\n  three\nFOUR\nfive\nsix\nadded\n")
	r.commit("rename\n\nBody text.")
	r.write("dir.c", "one\n  two\n  three\nFOUR!\nfive\nsix\nadded\n")

	c := r.client()
	b, err := c.File(ctx, "dir.c", 1, 7)
	if err != nil {
		t.Fatal(err)
	}
	if got := describe(b); got != "1:first:1 2:indent:2 4:-:1 5:first:2 7:rename:1" {
		t.Fatalf("got %s", got)
	}
	g := b.Groups[0]
	if g.Commit.ID != first || g.Commit.Author != "Ann" || g.Commit.Date != "2020-01-01" || !g.Commit.Boundary || g.Origin.Parent != "" {
		t.Errorf("first commit: %+v", g)
	}
	if g := b.Groups[1]; g.Text[1] != "  three" || g.Origin.Path != "old name.c" {
		t.Errorf("indented lines: %+v", g)
	}

	for _, tc := range []struct {
		name  string
		group int
		want  string
		text  string
	}{
		{"past an indentation change", 1, "2:first:2", "two"},
		{"past an uncommitted change", 2, "4:rename:1", "FOUR"},
		{"an added line has no past", 4, "", ""},
	} {
		got, err := c.Before(ctx, "dir.c", b.Groups[tc.group].Origin)
		if err != nil || describe(got) != tc.want {
			t.Fatalf("%s: %+v, %v", tc.name, got, err)
		}
		if tc.text != "" && got.Groups[0].Text[0] != tc.text {
			t.Errorf("%s: text %q", tc.name, got.Groups[0].Text)
		}
		if tc.group == 2 {
			// One more step, across the rename.
			got, err = c.Before(ctx, "dir.c", got.Groups[0].Origin)
			if err != nil || describe(got) != "4:first:1" || got.Path != "old name.c" {
				t.Errorf("across a rename: %+v, %v", got, err)
			}
		}
	}

	msg, err := c.Message(ctx, "dir.c", b.Groups[4].Commit.ID)
	if err != nil || msg != "rename\n\nBody text." {
		t.Errorf("message %q, %v", msg, err)
	}
}

func TestSubmoduleUsesItsOwnHistory(t *testing.T) {
	r := newRepo(t)
	r.write("a.c", "a\n")
	r.commit("outer")
	inner := newRepo(t)
	inner.dir = filepath.Join(r.dir, "sub")
	if err := os.Mkdir(inner.dir, 0o755); err != nil {
		t.Fatal(err)
	}
	inner.git("init", "-q", "-b", "main")
	inner.write("x/b.c", "b\n")
	inner.commit("inner")
	b, err := r.client().File(context.Background(), "sub/x/b.c", 1, 1)
	if err != nil || describe(b) != "1:inner:1" {
		t.Errorf("%+v, %v", b, err)
	}
}

func TestUnusualNames(t *testing.T) {
	r := newRepo(t)
	for _, name := range []string{"-x.c", "a\tb.c", "日本.c", ":(top)c.c"} {
		r.write(name, "a\n")
	}
	r.commit("first")
	for _, name := range []string{"-x.c", "a\tb.c", "日本.c", ":(top)c.c"} {
		r.write(name, "b\n")
	}
	r.commit("second")
	for _, name := range []string{"-x.c", "a\tb.c", "日本.c", ":(top)c.c"} {
		b, err := r.client().File(context.Background(), name, 1, 1)
		if err != nil || describe(b) != "1:second:1" {
			t.Errorf("%q: %+v, %v", name, b, err)
			continue
		}
		b, err = r.client().Before(context.Background(), name, b.Groups[0].Origin)
		if err != nil || describe(b) != "1:first:1" || b.Path != name {
			t.Errorf("%q before: %+v, %v", name, b, err)
		}
	}
}

func TestRemotes(t *testing.T) {
	r := newRepo(t)
	r.write("a.c", "a\n")
	got, err := r.client().Remotes(context.Background(), "a.c")
	if err != nil || len(got) != 0 {
		t.Errorf("no remotes: %v, %v", got, err)
	}
	for _, name := range []string{"alice", "origin", "upstream"} {
		r.git("remote", "add", name, "https://example.com/"+name)
	}
	r.git("remote", "set-url", "--push", "origin", "https://example.com/push")
	got, err = r.client().Remotes(context.Background(), "a.c")
	if want := "https://example.com/upstream https://example.com/origin https://example.com/alice"; err != nil || strings.Join(got, " ") != want {
		t.Errorf("%v, %v", got, err)
	}
}

func TestDetailsAndPatchID(t *testing.T) {
	ctx := context.Background()
	r := newRepo(t)
	r.write("a.c", "a\n")
	first := r.commit("first")
	r.write("a.c", "b\n")
	id := r.commit("subject\n\nLink: x")
	c := r.client()
	d, err := c.Details(ctx, "a.c", id)
	if err != nil || d.Author != "Ann" || d.Email != "a@example.com" || d.Message != "subject\n\nLink: x" ||
		d.Authored.Unix() != time.Date(2020, 1, 3, 4, 30, 0, 0, time.UTC).Unix() {
		t.Errorf("%+v, %v", d, err)
	}
	one, err := c.PatchID(ctx, "a.c", id)
	if err != nil || !idRE.MatchString(one) {
		t.Fatalf("patch ID %q, %v", one, err)
	}
	// The same change on top of another commit has the same ID.
	r.git("checkout", "-q", first)
	r.write("other.c", "x\n")
	r.commit("other")
	r.git("cherry-pick", id)
	if two, err := c.PatchID(ctx, "a.c", r.git("rev-parse", "HEAD")); err != nil || two != one {
		t.Errorf("patch IDs %q and %q, %v", one, two, err)
	}
	if !c.HasCommit(ctx, "a.c", id) || c.HasCommit(ctx, "a.c", strings.Repeat("1", 40)) {
		t.Error("HasCommit is wrong")
	}
}

func TestMergeOf(t *testing.T) {
	ctx := context.Background()
	r := newRepo(t)
	r.write("a.c", "a\n")
	r.commit("base")
	r.git("checkout", "-q", "-b", "topic")
	r.write("b.c", "b\n")
	topic := r.commit("on topic")
	r.git("checkout", "-q", "main")
	r.write("c.c", "c\n")
	own := r.commit("on main")
	r.git("merge", "-q", "--no-ff", "-m", "merge topic\n\nbody", "topic")
	r.write("d.c", "d\n")
	last := r.commit("last")
	r.git("checkout", "-q", "-b", "other")
	r.write("e.c", "e\n")
	r.commit("on other")
	r.git("checkout", "-q", "main")
	r.git("merge", "-q", "--no-ff", "-m", "merge other", "other")
	c := r.client()
	if m, err := c.MergeOf(ctx, "a.c", topic); err != nil || m == nil || m.Message != "merge topic\n\nbody" {
		t.Errorf("topic: %+v, %v", m, err)
	}
	for _, id := range []string{own, last, r.git("rev-parse", "HEAD")} {
		if m, err := c.MergeOf(ctx, "a.c", id); err != nil || m != nil {
			t.Errorf("%s: %+v, %v", id, m, err)
		}
	}
}

func TestErrors(t *testing.T) {
	ctx := context.Background()
	r := newRepo(t)
	r.write("a.c", "a\n")
	id := r.commit("first")
	r.write("new.c", "a\n")
	c := r.client()
	for _, x := range [][2]int{{0, 1}, {2, 1}, {1, MaxLines + 1}} {
		if _, err := c.File(ctx, "a.c", x[0], x[1]); !errors.Is(err, ErrBadRange) {
			t.Errorf("range %v: %v", x, err)
		}
	}
	var gitErr *Error
	if _, err := c.File(ctx, "new.c", 1, 1); !errors.As(err, &gitErr) {
		t.Errorf("untracked file: %v", err)
	}
	if _, err := c.File(ctx, "a.c", 9, 9); !errors.As(err, &gitErr) {
		t.Errorf("line after the end: %v", err)
	}
	for _, bad := range []string{"", "HEAD", "--output=x", id[:12], id + "\n"} {
		if _, err := c.Message(ctx, "a.c", bad); !errors.Is(err, ErrBadCommit) {
			t.Errorf("message of %q: %v", bad, err)
		}
		for _, o := range []Origin{{Commit: bad, Parent: id}, {Commit: id, Parent: bad}} {
			o.Path, o.ParentPath, o.From, o.To = "a.c", "a.c", 1, 1
			if _, err := c.Before(ctx, "a.c", o); !errors.Is(err, ErrBadCommit) {
				t.Errorf("before %q: %v", bad, err)
			}
		}
	}
}

func TestNoRepository(t *testing.T) {
	r := &repo{t: t, dir: t.TempDir()}
	r.write("a.c", "a\n")
	var gitErr *Error
	if _, err := r.client().File(context.Background(), "a.c", 1, 1); !errors.As(err, &gitErr) || !strings.Contains(err.Error(), "not a git repository") {
		t.Errorf("got %v", err)
	}
}

func TestMapper(t *testing.T) {
	for _, tc := range []struct {
		hunks    string
		from, to int
		want     string
	}{
		{"@@ -5,3 +5,3 @@", 6, 6, "6-6"},
		{"@@ -5,3 +8,3 @@ f()", 8, 10, "5-7"},
		{"@@ -5,2 +5,4 @@", 7, 7, "5-6"},
		{"@@ -5 +5 @@", 5, 5, "5-5"},
		{"@@ -4,0 +5,2 @@", 5, 6, "0-0"},
		{"@@ -5,2 +4,0 @@", 4, 4, "0-0"},
		{"@@ -1 +1 @@\n-@@ -9 +9 @@\n@@ -5,2 +5,2 @@\n@@ -9,2 +9,2 @@\n@@ -20 +20 @@", 6, 9, "6-9"},
	} {
		m := mapper{from: tc.from, to: tc.to}
		for _, l := range strings.Split(tc.hunks, "\n") {
			if !m.line([]byte(l)) {
				break
			}
		}
		if got := fmt.Sprintf("%d-%d", m.oldFrom, m.oldTo); got != tc.want {
			t.Errorf("%s [%d,%d]: got %s, want %s", tc.hunks, tc.from, tc.to, got, tc.want)
		}
	}
}
