package gtags

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestComplete(t *testing.T) {
	c := newTree(t, map[string]string{
		"a.c": "int foo_a(void){return 0;}\nint foo_b(void){return 0;}\nint FOO_c(void){return 0;}\nint bar(void){return undefined_x;}\n",
	})
	for _, tc := range []struct {
		prefix string
		limit  int
		want   string
	}{
		{"foo", 10, "foo_a,foo_b,FOO_c"},
		{"FOO", 10, "FOO_c,foo_a,foo_b"},
		{"foo", 2, "foo_a,foo_b"},
		{"foo", 1, "foo_a"},
		{"oo", 10, ""},
		{"undefined", 10, ""},
	} {
		got, err := c.Complete(context.Background(), tc.prefix, tc.limit)
		if err != nil || strings.Join(got, ",") != tc.want {
			t.Errorf("%q limit %d: %v, %v; want %s", tc.prefix, tc.limit, got, err, tc.want)
		}
	}
	for _, bad := range []string{"", "-v", "a.*", "a b"} {
		if _, err := c.Complete(context.Background(), bad, 5); !errors.Is(err, ErrBadName) {
			t.Errorf("%q: %v", bad, err)
		}
	}
}

func TestBestPaths(t *testing.T) {
	var list []pathItem
	for _, p := range []string{
		"core.c", "kernel/sched/core.c", "kernel/sched/core.h", "kernel/sched/core_sched.c",
		"net/core/dev.c", "drivers/score.c", "Documentation/Core.rst",
	} {
		list = append(list, pathItem{p, strings.ToLower(p)})
	}
	for _, tc := range []struct {
		query string
		limit int
		want  string
	}{
		{"core.c", 9, "core.c,kernel/sched/core.c,drivers/score.c"},
		{"sched/core.c", 9, "kernel/sched/core.c"},
		{"SCHED core", 9, "kernel/sched/core.c,kernel/sched/core.h,kernel/sched/core_sched.c"},
		{"core", 9, "core.c,kernel/sched/core.c,kernel/sched/core.h,Documentation/Core.rst,kernel/sched/core_sched.c,drivers/score.c,net/core/dev.c"},
		{"core", 2, "core.c,kernel/sched/core.c"},
		{"net/", 9, "net/core/dev.c"},
		{"zzz", 9, ""},
	} {
		got := strings.Join(bestPaths(list, strings.Fields(strings.ToLower(tc.query)), tc.limit), ",")
		if got != tc.want {
			t.Errorf("%q: got %s, want %s", tc.query, got, tc.want)
		}
	}
}

func TestFindPathsFollowsTagUpdates(t *testing.T) {
	c := tree(t)
	find := func(q string) string {
		t.Helper()
		got, err := c.FindPaths(context.Background(), q, 10)
		if err != nil {
			t.Fatal(err)
		}
		return strings.Join(got, ",")
	}
	if got := find("a b.c"); got != "lib/a b.c" {
		t.Errorf("blank in name: %s", got)
	}
	if got := find("notes"); got != "notes.txt" {
		t.Errorf("file without tags: %s", got)
	}
	if got := find(" "); got != "" {
		t.Errorf("empty query: %s", got)
	}
	if err := os.WriteFile(filepath.Join(c.Root(), "lib/added.c"), []byte("int added;\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("gtags", "-i")
	cmd.Dir = c.Root()
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	later := time.Now().Add(time.Second)
	if err := os.Chtimes(filepath.Join(c.Root(), "GTAGS"), later, later); err != nil {
		t.Fatal(err)
	}
	if got := find("added"); got != "lib/added.c" {
		t.Errorf("after update: %s", got)
	}
}
