// Package gtags queries GNU Global tag files by running the global command.
package gtags

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/orimanabu/srcnavi/internal/command"
)

// maxText bounds the source text returned with one location.
const maxText = 300

// ErrBadName is returned for names that do not have the form of an identifier.
var ErrBadName = errors.New("not an identifier")

// Patterns given to global are regular expressions, so only plain identifiers
// are accepted.
var nameRE = regexp.MustCompile(`^[\p{L}_][\p{L}\p{N}_]*$`)

// Kind selects which tags to search.
type Kind string

// Kinds of tags. A Symbol is a name that has no definition in the tags.
const (
	Definition Kind = "d"
	Reference  Kind = "r"
	Symbol     Kind = "s"
)

// Location is one line that contains a tag.
type Location struct {
	Path string `json:"path"`
	Line int    `json:"line"`
	Text string `json:"text"`
}

// Client queries the tags of one source tree.
type Client struct {
	root   string
	dbpath string
	bin    string
	label  string
	env    []string
	runner *command.Runner
	paths  pathList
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
		return nil, fmt.Errorf("no tags found for %s (run gtags there first): %w", dir, err)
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

// Label returns the configuration label in use, or an empty string.
func (c *Client) Label() string { return c.label }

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

// FileTags holds the names that global knows in one file.
type FileTags struct {
	// Defs maps a defined name to the lines that define it.
	Defs map[string][]int
	// Refs has names that are defined somewhere in the tree.
	Refs map[string]bool
	// Syms has names that are not defined in the tree.
	Syms map[string]bool
}

// Empty tells whether there are no names at all.
func (t *FileTags) Empty() bool { return len(t.Defs)+len(t.Refs)+len(t.Syms) == 0 }

// File lists the names in one file. For this, global parses the file again,
// so without the right label it finds nothing, and reports no error. A file that is not in the tags gives nil.
func (c *Client) File(ctx context.Context, file string) (*FileTags, error) {
	t := &FileTags{Defs: map[string][]int{}, Refs: map[string]bool{}, Syms: map[string]bool{}}
	for _, kind := range []Kind{Definition, Reference, Symbol} {
		err := c.lines(ctx, func(l []byte) bool {
			name, line, _, ok := parseCxref(l)
			if !ok {
				return true
			}
			switch kind {
			case Definition:
				t.Defs[string(name)] = append(t.Defs[string(name)], line)
			case Reference:
				t.Refs[string(name)] = true
			case Symbol:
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

func fileArgs(kind Kind, file string) []string {
	args := []string{"-f"}
	if kind != Definition {
		args = append(args, "-"+string(kind))
	}
	// The prefix keeps a leading dash from being read as an option.
	return append(args, "./"+file)
}

// Query is one search. File, when set, puts the results from that file first,
// then those from its directory. Dir limits the search to a directory.
type Query struct {
	Kind   Kind
	Name   string
	File   string
	Dir    string
	Cursor string
	Limit  int
}

// Page is one part of a result list. Next is empty on the last page.
type Page struct {
	Results []Location `json:"results"`
	Next    string     `json:"next,omitempty"`
}

// ErrBadCursor is returned for a malformed Query.Cursor.
var ErrBadCursor = errors.New("bad cursor")

// phase is one step of the nearest-first ordering.
type phase struct {
	file string // search this file only
	dir  string // otherwise search below this directory; empty means all
}

func (p phase) covers(file string) bool {
	if p.file != "" {
		return p.file == file
	}
	return within(p.dir, file)
}

func within(dir, file string) bool {
	return dir == "" || strings.HasPrefix(file, dir+"/")
}

func phases(file, dir string) []phase {
	var ps []phase
	if file != "" && within(dir, file) {
		ps = append(ps, phase{file: file})
		if d := path.Dir(file); d != "." && d != dir {
			ps = append(ps, phase{dir: d})
		}
	}
	return append(ps, phase{dir: dir})
}

// Find returns one page of results. It never reads more of the output than the
// page needs, because common names have hundreds of thousands of references.
func (c *Client) Find(ctx context.Context, q Query) (*Page, error) {
	if !nameRE.MatchString(q.Name) || len(q.Name) > 512 {
		return nil, ErrBadName
	}
	ps := phases(q.File, q.Dir)
	first, skip, err := parseCursor(q.Cursor, len(ps))
	if err != nil {
		return nil, err
	}
	page := &Page{Results: []Location{}}
	for i := first; i < len(ps); i++ {
		seen := 0
		full := false
		var last Location
		add := func(loc Location) bool {
			if loc.Path == last.Path && loc.Line == last.Line {
				return true
			}
			last = loc
			for _, done := range ps[:i] {
				if done.covers(loc.Path) {
					return true
				}
			}
			seen++
			if seen <= skip {
				return true
			}
			if len(page.Results) == q.Limit {
				full = true
				return false
			}
			page.Results = append(page.Results, loc)
			return true
		}
		if err := c.run(ctx, q, ps[i], add); err != nil {
			return nil, err
		}
		if full {
			page.Next = fmt.Sprintf("%d:%d", i, seen-1)
			return page, nil
		}
		skip = 0
	}
	return page, nil
}

func parseCursor(s string, phases int) (phase, skip int, err error) {
	if s == "" {
		return 0, 0, nil
	}
	a, b, ok := strings.Cut(s, ":")
	phase, err1 := strconv.Atoi(a)
	skip, err2 := strconv.Atoi(b)
	if !ok || err1 != nil || err2 != nil || phase < 0 || phase >= phases || skip < 0 {
		return 0, 0, ErrBadCursor
	}
	return phase, skip, nil
}

func (c *Client) run(ctx context.Context, q Query, p phase, add func(Location) bool) error {
	if p.file != "" {
		err := c.lines(ctx, func(l []byte) bool {
			name, line, rest, ok := parseCxref(l)
			if !ok || string(name) != q.Name {
				return true
			}
			text := bytes.TrimPrefix(rest, []byte(p.file))
			return add(Location{Path: p.file, Line: line, Text: clip(text)})
		}, fileArgs(q.Kind, p.file)...)
		var exit *command.ExitError
		if errors.As(err, &exit) && notIndexed(exit) {
			return nil
		}
		return err
	}
	args := []string{"--result=ctags-mod", "-" + string(q.Kind)}
	if p.dir != "" {
		args = append(args, "-S", "./"+p.dir)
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
func parseCtagsMod(l []byte) (Location, bool) {
	f := bytes.SplitN(l, []byte("\t"), 3)
	if len(f) != 3 {
		return Location{}, false
	}
	line, err := strconv.Atoi(string(f[1]))
	if err != nil {
		return Location{}, false
	}
	return Location{Path: string(f[0]), Line: line, Text: clip(f[2])}, true
}

func clip(text []byte) string {
	text = bytes.TrimSpace(text)
	if len(text) > maxText {
		text = text[:maxText]
	}
	return strings.ToValidUTF8(string(text), "")
}
