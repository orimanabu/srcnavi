// Package gtags queries GNU Global tag files by running the global command.
package gtags

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/orimanabu/srcnavi/internal/command"
	"github.com/orimanabu/srcnavi/internal/tagger"
)

// Client queries the tags of one source tree.
type Client struct {
	root   string
	dbpath string
	bin    string
	label  string
	env    []string
	runner *command.Runner
	paths  tagger.Paths
}

// Open finds the tags that cover dir. The label chooses the parser in the
// configuration of GNU Global, and has to be the one that gtags ran with. If it
// is empty, GTAGSLABEL applies.
func Open(ctx context.Context, runner *command.Runner, bin, dir, label string) (*Client, error) {
	bin, err := exec.LookPath(bin)
	if err != nil {
		return nil, fmt.Errorf("GNU Global is required: %w", err)
	}
	if bin, err = filepath.Abs(bin); err != nil {
		return nil, err
	}
	c := &Client{bin: bin, runner: runner, env: cleanEnv(os.Environ()), label: os.Getenv("GTAGSLABEL")}
	if label != "" {
		// The last value of a variable counts.
		c.label, c.env = label, append(c.env, "GTAGSLABEL="+label)
	}
	ask := func(flag string) (string, error) {
		var out string
		err := runner.Lines(ctx, command.Cmd{Dir: dir, Env: c.env, Name: bin, Args: []string{flag}}, func(l []byte) bool {
			out = string(l)
			return true
		})
		if err == nil && out == "" {
			err = errors.New("global printed no path")
		}
		return out, err
	}
	if c.root, err = ask("-pr"); err != nil {
		var exit *command.ExitError
		if errors.As(err, &exit) && strings.Contains(exit.Stderr, "label '") {
			return nil, err
		}
		return nil, fmt.Errorf("%w for %s (run gtags there first): %w", tagger.ErrNoTags, dir, err)
	}
	if c.dbpath, err = ask("-p"); err != nil {
		return nil, err
	}
	c.env = append(c.env, "GTAGSROOT="+c.root, "GTAGSDBPATH="+c.dbpath)
	return c, nil
}

// cleanEnv drops variables that would point global at other trees.
func cleanEnv(env []string) []string {
	var out []string
	for _, kv := range env {
		switch name, _, _ := strings.Cut(kv, "="); name {
		case "GTAGSROOT", "GTAGSDBPATH", "GTAGSLIBPATH", "GTAGSTHROUGH", "GTAGSBLANKENCODE", "GTAGSLOGGING", "PWD":
		default:
			out = append(out, kv)
		}
	}
	return out
}

// Root returns the root directory of the source tree.
func (c *Client) Root() string { return c.root }

// Traits describes GNU Global.
func (c *Client) Traits() tagger.Traits {
	t := tagger.Traits{Name: "GNU Global", References: true, Update: `run "global -u"`}
	if c.label == "" {
		t.NoNames = "No symbols found. If gtags ran with a label, start srcnavi with -gtagslabel"
	} else {
		// Without the label, global would skip the files of other parsers.
		t.Update = fmt.Sprintf(`run "global -u --gtagslabel=%s"`, c.label)
	}
	return t
}

// Version returns a value that changes when the tags are updated.
func (c *Client) Version() time.Time {
	st, err := os.Stat(filepath.Join(c.dbpath, "GTAGS"))
	if err != nil {
		return time.Time{}
	}
	return st.ModTime()
}

func (c *Client) lines(ctx context.Context, fn func([]byte) bool, args ...string) error {
	return c.runner.Lines(ctx, command.Cmd{
		Dir: c.root, Env: c.env, Name: c.bin,
		Args: append([]string{"--color=never"}, args...),
	}, fn)
}

// File lists the names in one file. For this, global parses the file again,
// so without the right label it finds nothing, and reports no error. A file that
// is not in the tags gives nil.
func (c *Client) File(ctx context.Context, file string) (*tagger.FileTags, error) {
	t := &tagger.FileTags{Defs: map[string][]int{}, Refs: map[string]bool{}, Syms: map[string]bool{}}
	for _, kind := range []tagger.Kind{tagger.Definition, tagger.Reference, tagger.Symbol} {
		err := c.lines(ctx, func(l []byte) bool {
			name, line, _, ok := parseCxref(l)
			if !ok {
				return true
			}
			switch kind {
			case tagger.Definition:
				t.Defs[string(name)] = append(t.Defs[string(name)], line)
			case tagger.Reference:
				t.Refs[string(name)] = true
			case tagger.Symbol:
				t.Syms[string(name)] = true
			}
			return true
		}, fileArgs(kind, file)...)
		var exit *command.ExitError
		if errors.As(err, &exit) && notIndexed(exit) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
	}
	return t, nil
}

func notIndexed(e *command.ExitError) bool {
	return strings.Contains(e.Stderr, "is not a source file") ||
		strings.Contains(e.Stderr, "is out of the source project")
}

func fileArgs(kind tagger.Kind, file string) []string {
	args := []string{"-f"}
	if kind != tagger.Definition {
		args = append(args, "-"+string(kind))
	}
	// The prefix keeps a leading dash from being read as an option.
	return append(args, "./"+file)
}

// Find returns one page of results.
func (c *Client) Find(ctx context.Context, q tagger.Query) (*tagger.Page, error) {
	return tagger.Collect(q, func(p tagger.Phase, add func(tagger.Location) bool) error {
		return c.run(ctx, q, p, add)
	})
}

func (c *Client) run(ctx context.Context, q tagger.Query, p tagger.Phase, add func(tagger.Location) bool) error {
	if p.File != "" {
		err := c.lines(ctx, func(l []byte) bool {
			name, line, rest, ok := parseCxref(l)
			if !ok || string(name) != q.Name {
				return true
			}
			text := bytes.TrimPrefix(rest, []byte(p.File))
			return add(tagger.Location{Path: p.File, Line: line, Text: tagger.Clip(text)})
		}, fileArgs(q.Kind, p.File)...)
		var exit *command.ExitError
		if errors.As(err, &exit) && notIndexed(exit) {
			return nil
		}
		return err
	}
	args := []string{"--result=ctags-mod", "-" + string(q.Kind)}
	if p.Dir != "" {
		args = append(args, "-S", "./"+p.Dir)
	}
	return c.lines(ctx, func(l []byte) bool {
		loc, ok := parseCtagsMod(l)
		return !ok || add(loc)
	}, append(args, "-e", q.Name)...)
}

// parseCxref splits "name  line path  text". The path can contain blanks, so
// it stays in rest together with the text.
func parseCxref(l []byte) (name []byte, line int, rest []byte, ok bool) {
	i := bytes.IndexByte(l, ' ')
	if i <= 0 {
		return nil, 0, nil, false
	}
	name = l[:i]
	l = bytes.TrimLeft(l[i:], " ")
	if i = bytes.IndexByte(l, ' '); i <= 0 {
		return nil, 0, nil, false
	}
	line, err := strconv.Atoi(string(l[:i]))
	return name, line, l[i+1:], err == nil
}

// parseCtagsMod splits "path<TAB>line<TAB>text".
func parseCtagsMod(l []byte) (tagger.Location, bool) {
	f := bytes.SplitN(l, []byte("\t"), 3)
	if len(f) != 3 {
		return tagger.Location{}, false
	}
	line, err := strconv.Atoi(string(f[1]))
	if err != nil {
		return tagger.Location{}, false
	}
	return tagger.Location{Path: string(f[0]), Line: line, Text: tagger.Clip(f[2])}, true
}

// Complete returns up to limit defined names that start with prefix. Names
// that match its case come first.
func (c *Client) Complete(ctx context.Context, prefix string, limit int) ([]string, error) {
	if !tagger.IsName(prefix) {
		return nil, tagger.ErrBadName
	}
	names := []string{}
	exact := 0
	for _, flags := range []string{"-c", "-ci"} {
		if len(names) >= limit {
			break
		}
		err := c.lines(ctx, func(l []byte) bool {
			if name := string(l); !slices.Contains(names[:exact], name) {
				names = append(names, name)
			}
			return len(names) < limit
		}, flags, prefix)
		if err != nil {
			return nil, err
		}
		exact = len(names)
	}
	return names, nil
}

// FindPaths returns the paths that match query best.
func (c *Client) FindPaths(ctx context.Context, query string, limit int) ([]string, error) {
	return c.paths.Find(query, limit, c.Version(), func(add func(string)) error {
		return c.lines(ctx, func(l []byte) bool {
			add(string(l))
			return true
		}, "-P", "-o") // -o adds files without tags, such as documents.
	})
}
