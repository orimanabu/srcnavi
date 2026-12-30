package tagger

import (
	"fmt"
	"strings"
	"testing"
)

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
