package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/orimanabu/srcnavi/internal/command"
)

func TestOpenTags(t *testing.T) {
	if _, err := exec.LookPath("gtags"); err != nil {
		t.Skip("gtags is not installed")
	}
	both, only, none := t.TempDir(), t.TempDir(), t.TempDir()
	for _, dir := range []string{both, only} {
		if err := os.WriteFile(filepath.Join(dir, "tags"), []byte("!_TAG_FILE_SORTED\t1\t//\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.Command("gtags")
	cmd.Dir = both
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	for _, c := range []struct{ dir, tool, global, label, want string }{
		{both, "", "global", "", "GNU Global"},
		{both, "ctags", "global", "", "ctags"},
		{both, "global", "global", "", "GNU Global"},
		{only, "", "global", "", "ctags"},
		{only, "", "no-such-global", "", "ctags"},
		{only, "global", "global", "", "error: no tags found"},
		{only, "", "global", "nope", "error: "}, // A label asks for GNU Global.
		{only, "ctags", "global", "x", "error: -gtagslabel does not work"},
		{none, "", "global", "", "error: no tags found"},
		{none, "etags", "global", "", "error: unknown tagger"},
	} {
		tags, err := openTags(context.Background(), command.NewRunner(1), c.dir, c.tool, c.global, c.label)
		got := ""
		if err != nil {
			got = "error: " + err.Error()
			if tags != nil {
				t.Errorf("%+v: tags together with an error", c)
			}
		} else {
			got = tags.Traits().Name
		}
		if !strings.HasPrefix(got, c.want) {
			t.Errorf("%+v: got %s", c, got)
		}
	}
}
