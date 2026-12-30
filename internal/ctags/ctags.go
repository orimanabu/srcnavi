// Package ctags reads tags files, as made by Universal Ctags. They only have
// definitions. The ctags command itself is not needed.
package ctags

import (
	"context"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/orimanabu/srcnavi/internal/source"
	"github.com/orimanabu/srcnavi/internal/tagger"
)

// maxSource bounds how much of a source file is read to find a line.
const maxSource = 64 << 20

// Client queries the tags file of one source tree.
type Client struct {
	root  string
	roots []string // Names of the root that absolute paths can start with.
	file  string
	tree  *source.Tree
	paths tagger.Paths

	mu  sync.Mutex
	idx *index
}

var _ tagger.Backend = (*Client)(nil)

// Open finds a file with the name "tags" in dir or in a directory above it.
// The directory that has it is the root of the source tree.
func Open(dir string) (*Client, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	real, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return nil, err
	}
	for root := real; ; root = filepath.Dir(root) {
		file := filepath.Join(root, "tags")
		// Many trees have a directory with this name.
		if st, err := os.Stat(file); err == nil && st.Mode().IsRegular() {
			x, err := openIndex(file)
			if err != nil {
				return nil, err
			}
			tree, err := source.OpenTree(root)
			if err != nil {
				return nil, err
			}
			roots := []string{root}
			if rel, err := filepath.Rel(real, root); err == nil {
				if other := filepath.Join(abs, rel); other != root {
					roots = append(roots, other)
				}
			}
			return &Client{root: root, roots: roots, file: file, tree: tree, idx: x}, nil
		}
		if root == filepath.Dir(root) {
			return nil, fmt.Errorf("%w for %s (run \"ctags -R --fields=+n\" there first)", tagger.ErrNoTags, dir)
		}
	}
}

// Root returns the root directory of the source tree.
func (c *Client) Root() string { return c.root }

// Version returns the time when the tags were made.
func (c *Client) Version() time.Time {
	st, err := os.Stat(c.file)
	if err != nil {
		return time.Time{}
	}
	return st.ModTime()
}

// Traits describes ctags.
func (c *Client) Traits() tagger.Traits {
	return tagger.Traits{Name: "ctags", Update: `run "ctags" again`}
}

// index returns the index of the current tags file.
func (c *Client) index() (*index, error) {
	st, err := os.Stat(c.file)
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.idx.version.Equal(st.ModTime()) || c.idx.size != st.Size() {
		x, err := openIndex(c.file)
		if err != nil {
			return nil, err
		}
		c.idx = x
	}
	return c.idx, nil
}

var wordRE = regexp.MustCompile(`[\p{L}_][\p{L}\p{N}_]*`)

// File looks up every word of the file, because the tags have no list of the
// references in it.
func (c *Client) File(ctx context.Context, file string) (*tagger.FileTags, error) {
	x, err := c.index()
	if err != nil {
		return nil, err
	}
	src := &sources{tree: c.tree}
	seen := map[string]bool{}
	for _, l := range src.lines(file) {
		for _, w := range wordRE.FindAllString(l, -1) {
			seen[w] = true
		}
	}
	words := make([]string, 0, len(seen))
	for w := range seen {
		words = append(words, w)
	}
	slices.Sort(words)
	t := &tagger.FileTags{Defs: map[string][]int{}, Refs: map[string]bool{}, Syms: map[string]bool{}, Guessed: true}
	for _, w := range words {
		src.restart()
		err := c.each(ctx, x, w, func(raw []byte) string {
			t.Refs[w] = true
			if p := cleanPath(raw, x.escaped, c.roots); p == file {
				return p
			}
			return ""
		}, func(e *entry) bool {
			t.Defs[w] = append(t.Defs[w], src.locate(e))
			return true
		})
		if err != nil {
			return nil, err
		}
	}
	return t, nil
}

// each calls fn for the entries of a name, until fn returns false. The
// function accept gets the file name in the tags, and returns the path to use,
// or an empty string to leave out the entry.
func (c *Client) each(ctx context.Context, x *index, name string, accept func(raw []byte) string, fn func(*entry) bool) error {
	n := 0
	return x.from(name, func(got, line []byte) (bool, error) {
		if string(got) != name {
			return false, nil
		}
		if n++; n%1000 == 0 && ctx.Err() != nil {
			return false, ctx.Err()
		}
		raw, rest, ok := split(line)
		if !ok {
			return true, nil
		}
		p := accept(raw)
		if p == "" {
			return true, nil
		}
		e := &entry{path: p}
		return !e.parse(rest) || fn(e), nil
	})
}

// Find returns one page of definitions. There are no results of other kinds.
func (c *Client) Find(ctx context.Context, q tagger.Query) (*tagger.Page, error) {
	x, err := c.index()
	if err != nil {
		return nil, err
	}
	src := &sources{tree: c.tree}
	return tagger.Collect(q, func(p tagger.Phase, add func(tagger.Location) bool) error {
		if q.Kind != tagger.Definition {
			return nil
		}
		// The entries of one file come together, but not in the order of their
		// lines.
		var found []tagger.Location
		flush := func() bool {
			slices.SortStableFunc(found, func(a, b tagger.Location) int { return a.Line - b.Line })
			for _, loc := range found {
				if !add(loc) {
					return false
				}
			}
			found = found[:0]
			return true
		}
		src.restart()
		stopped := false
		err := c.each(ctx, x, q.Name, func(raw []byte) string {
			if file := cleanPath(raw, x.escaped, c.roots); file != "" && p.Covers(file) {
				return file
			}
			return ""
		}, func(e *entry) bool {
			if len(found) > 0 && found[0].Path != e.path && !flush() {
				stopped = true
				return false
			}
			line := src.locate(e)
			text := e.pattern
			if lines := src.lines(e.path); line <= len(lines) {
				text = lines[line-1]
			}
			found = append(found, tagger.Location{Path: e.path, Line: line, Text: tagger.Clip([]byte(text))})
			return true
		})
		if err == nil && !stopped {
			flush()
		}
		return err
	})
}

// sources finds the lines of entries. It keeps the last file, since the
// entries of a name are sorted by file.
type sources struct {
	tree *source.Tree
	path string
	text []string
	used map[int]bool // Lines that earlier entries of the file have.
}

// restart has to be called before the entries of another name.
func (s *sources) restart() { s.used = nil }

// lines returns the lines of a file, or nil if it cannot be read.
func (s *sources) lines(file string) []string {
	if s.path == file {
		return s.text
	}
	s.path, s.text, s.used = file, nil, nil
	f, _, err := s.tree.Open(file)
	if err != nil {
		return nil // The file is gone since the tags were made.
	}
	defer f.Close()
	if b, err := io.ReadAll(io.LimitReader(f, maxSource)); err == nil {
		s.text = source.SplitLines(b)
	}
	return s.text
}

// locate returns the line of an entry. The pattern is better than the number,
// because it still works after changes elsewhere in the file. Several entries
// can have the same pattern, such as members of different structures, and get
// one line each.
func (s *sources) locate(e *entry) int {
	lines := s.lines(e.path)
	best, taken := 0, 0
	if e.pattern != "" {
		for i, l := range lines {
			if !e.matches(l) {
				continue
			}
			if s.used[i+1] {
				taken = i + 1
				continue
			}
			if best == 0 || abs(i+1-e.line) < abs(best-e.line) {
				best = i + 1
			}
			if e.line == 0 {
				break
			}
		}
	}
	if best == 0 && taken > 0 {
		return taken // Twice in one line.
	}
	if best == 0 {
		return max(1, min(e.line, max(len(lines), 1)))
	}
	if s.used == nil {
		s.used = map[int]bool{}
	}
	s.used[best] = true
	return best
}

func abs(n int) int { return max(n, -n) }

// Complete returns up to limit names that start with prefix.
func (c *Client) Complete(ctx context.Context, prefix string, limit int) ([]string, error) {
	if !tagger.IsName(prefix) {
		return nil, tagger.ErrBadName
	}
	x, err := c.index()
	if err != nil {
		return nil, err
	}
	names := []string{}
	if err := x.complete(ctx, prefix, "", limit, &names); err != nil {
		return nil, err
	}
	return names, x.completeAnyCase(ctx, "", []rune(prefix), prefix, limit, &names)
}

// complete adds the names that start with prefix, but not with except.
func (x *index) complete(ctx context.Context, prefix, except string, limit int, names *[]string) error {
	next := prefix
	for len(*names) < limit {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		found, same := "", 0
		done := true
		err := x.from(next, func(got, _ []byte) (bool, error) {
			if string(got) == found {
				// Leave long runs of one name, and search for their end.
				same++
				done = same < 200
				return done, nil
			}
			same = 0
			if !strings.HasPrefix(string(got), prefix) {
				return false, nil
			}
			found = string(got)
			if tagger.IsName(found) && !strings.HasPrefix(found, "__anon") && (except == "" || !strings.HasPrefix(found, except)) {
				*names = append(*names, found)
			}
			return len(*names) < limit, nil
		})
		if err != nil || done {
			return err
		}
		next = found + "\x00"
	}
	return nil
}

// completeAnyCase tries both cases of each letter in rest, as long as there
// are names that start that way.
func (x *index) completeAnyCase(ctx context.Context, start string, rest []rune, except string, limit int, names *[]string) error {
	if len(*names) >= limit {
		return nil
	}
	if len(rest) == 0 {
		if start == except {
			return nil
		}
		return x.complete(ctx, start, except, limit, names)
	}
	any := false
	if err := x.from(start, func(got, _ []byte) (bool, error) {
		any = strings.HasPrefix(string(got), start)
		return false, nil
	}); err != nil || !any {
		return err
	}
	upper, lower := unicode.ToUpper(rest[0]), unicode.ToLower(rest[0])
	for i, r := range []rune{upper, lower} {
		if i == 1 && upper == lower {
			break
		}
		if err := x.completeAnyCase(ctx, start+string(r), rest[1:], except, limit, names); err != nil {
			return err
		}
	}
	return ctx.Err()
}

// FindPaths returns the paths that match query best.
func (c *Client) FindPaths(ctx context.Context, query string, limit int) ([]string, error) {
	return c.paths.Find(query, limit, c.Version(), func(add func(string)) error {
		// The tags would have to be read as a whole, and lack some files.
		return fs.WalkDir(os.DirFS(c.root), ".", func(p string, d fs.DirEntry, err error) error {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			switch {
			case p == ".":
				return err
			case d.IsDir() && strings.HasPrefix(d.Name(), "."):
				return fs.SkipDir
			case d.Type().IsRegular():
				add(p)
			}
			return nil // Leave out directories that cannot be read.
		})
	})
}
