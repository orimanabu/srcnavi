// Package git finds the commits that changed lines of a file. It only reads
// local repositories and never uses the network.
package git

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/orimanabu/srcnavi/internal/command"
)

const (
	// MaxLines is the largest range that can be blamed at once.
	MaxLines = 500
	// maxText bounds the source text returned for one line.
	maxText = 300
	// maxMessage bounds the lines of a commit message.
	maxMessage = 2000
	// maxPatch bounds the size of a patch that gets an ID.
	maxPatch = 4 << 20
)

var (
	// ErrBadRange is returned for an invalid or too large range of lines.
	ErrBadRange = fmt.Errorf("select between 1 and %d lines", MaxLines)
	// ErrBadCommit is returned when a commit is not given as a full ID.
	ErrBadCommit = errors.New("bad commit ID")
)

// Error is a failure reported by git, such as a file that is not tracked.
type Error struct{ Message string }

func (e *Error) Error() string { return "git: " + e.Message }

// Only full IDs are accepted, so a value is never read as an option or as
// another revision.
var idRE = regexp.MustCompile(`^(?:[0-9a-f]{40}|[0-9a-f]{64})$`)

// Client runs git on the repositories in one source tree.
type Client struct {
	root   string
	env    []string
	runner *command.Runner
}

// New returns a client for files below root.
func New(runner *command.Runner, root string) *Client {
	return &Client{root: root, env: gitEnv(os.Environ()), runner: runner}
}

func gitEnv(env []string) []string {
	var out []string
	for _, kv := range env {
		switch name, _, _ := strings.Cut(kv, "="); name {
		// These would point git at another repository.
		case "GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_COMMON_DIR", "GIT_OBJECT_DIRECTORY",
			"GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_NAMESPACE", "GIT_PREFIX", "PWD", "LC_ALL":
		default:
			out = append(out, kv)
		}
	}
	return append(out,
		"LC_ALL=C.UTF-8",
		"GIT_OPTIONAL_LOCKS=0",     // Do not write to the index.
		"GIT_NO_LAZY_FETCH=1",      // Do not download objects of partial clones.
		"GIT_TERMINAL_PROMPT=0",    // Do not wait for input.
		"GIT_LITERAL_PATHSPECS=1",  // Take file names as they are.
		"GIT_NO_REPLACE_OBJECTS=1") // Show the history as it was recorded.
}

// Commit describes the commit that a line comes from.
type Commit struct {
	ID      string `json:"id"`
	Author  string `json:"author"`
	Date    string `json:"date"`
	Summary string `json:"summary"`
	// Uncommitted is set for changes that exist only in the working tree.
	Uncommitted bool `json:"uncommitted,omitempty"`
	// Boundary is set when the history has nothing older.
	Boundary bool `json:"boundary,omitempty"`
}

// Group is a run of lines that come from one commit.
type Group struct {
	Commit Commit `json:"commit"`
	// Line is the first line in the blamed file.
	Line int      `json:"line"`
	Text []string `json:"text"`
	// Origin says where the lines are in the commit, for a call to Before.
	Origin Origin `json:"origin"`
}

// Origin is a range of lines as a commit left it, and the version of the file
// before that commit. Parent is empty when there is none.
type Origin struct {
	Commit     string `json:"commit"`
	Path       string `json:"path"`
	From       int    `json:"from"`
	To         int    `json:"to"`
	Parent     string `json:"parent,omitempty"`
	ParentPath string `json:"parentPath,omitempty"`
}

// Blame is the result for one range of lines. It has no groups when the lines
// did not exist before.
type Blame struct {
	Commit string  `json:"commit,omitempty"` // Empty for the working tree.
	Path   string  `json:"path"`
	From   int     `json:"from"`
	To     int     `json:"to"`
	Groups []Group `json:"groups"`
}

func checkRange(from, to int) error {
	if from < 1 || to < from || to-from >= MaxLines {
		return ErrBadRange
	}
	return nil
}

func (c *Client) run(ctx context.Context, dir string, fn func([]byte) bool, args ...string) error {
	return c.runInput(ctx, dir, nil, fn, args...)
}

func (c *Client) runInput(ctx context.Context, dir string, in io.Reader, fn func([]byte) bool, args ...string) error {
	// The first options stop programs that a repository could configure.
	base := []string{"--no-pager", "-c", "core.fsmonitor=false"}
	err := c.runner.Lines(ctx, command.Cmd{Dir: dir, Env: c.env, Name: "git", Args: append(base, args...), Stdin: in}, fn)
	var exit *command.ExitError
	if errors.As(err, &exit) {
		msg, _, _ := strings.Cut(exit.Stderr, "\n")
		return &Error{strings.TrimPrefix(msg, "fatal: ")}
	}
	return err
}

// locate returns the directory and base name of a file. Running git there
// finds the innermost repository, which matters for submodules.
func (c *Client) locate(file string) (dir, base string, err error) {
	p, err := filepath.EvalSymlinks(filepath.Join(c.root, filepath.FromSlash(file)))
	if err != nil {
		return "", "", err
	}
	return filepath.Dir(p), filepath.Base(p), nil
}

func (c *Client) toplevel(ctx context.Context, file string) (string, error) {
	dir, _, err := c.locate(file)
	if err != nil {
		return "", err
	}
	var top string
	err = c.run(ctx, dir, func(l []byte) bool {
		top = string(l)
		return true
	}, "rev-parse", "--show-toplevel")
	return top, err
}

// File blames lines of a file in the working tree.
func (c *Client) File(ctx context.Context, file string, from, to int) (*Blame, error) {
	if err := checkRange(from, to); err != nil {
		return nil, err
	}
	dir, base, err := c.locate(file)
	if err != nil {
		return nil, err
	}
	b := &Blame{Path: file, From: from, To: to}
	return b, c.blame(ctx, dir, b, "--", base)
}

// Before follows lines past the commit that last changed them. It finds the
// lines that the commit replaced, and blames those in the parent. The file
// only selects the repository.
func (c *Client) Before(ctx context.Context, file string, o Origin) (*Blame, error) {
	if err := checkRange(o.From, o.To); err != nil {
		return nil, err
	}
	if !idRE.MatchString(o.Commit) || !idRE.MatchString(o.Parent) {
		return nil, ErrBadCommit
	}
	top, err := c.toplevel(ctx, file)
	if err != nil {
		return nil, err
	}
	args := []string{"diff", "-U0", "--no-color", "--no-ext-diff", "--no-textconv"}
	if isZero(o.Commit) {
		args = append(args, o.Parent, "--", o.ParentPath)
	} else {
		args = append(args, o.Parent+":"+o.ParentPath, o.Commit+":"+o.Path)
	}
	m := mapper{from: o.From, to: o.To}
	if err := c.run(ctx, top, m.line, args...); err != nil {
		return nil, err
	}
	b := &Blame{Commit: o.Parent, Path: o.ParentPath, From: m.oldFrom, To: m.oldTo, Groups: []Group{}}
	if m.oldFrom == 0 {
		return b, nil
	}
	b.To = min(b.To, b.From+MaxLines-1)
	return b, c.blame(ctx, top, b, o.Parent, "--", o.ParentPath)
}

// Message returns the full message of a commit.
func (c *Client) Message(ctx context.Context, file, id string) (string, error) {
	d, err := c.Details(ctx, file, id)
	if err != nil {
		return "", err
	}
	return d.Message, nil
}

// Remotes returns the URLs of the remotes of the repository that holds file.
// A remote called upstream comes first, then origin, then the others.
func (c *Client) Remotes(ctx context.Context, file string) ([]string, error) {
	dir, _, err := c.locate(file)
	if err != nil {
		return nil, err
	}
	var first, second, rest []string
	err = c.run(ctx, dir, func(l []byte) bool {
		// Each line is "name<TAB>URL (fetch)" or "name<TAB>URL (push)".
		name, value, _ := strings.Cut(string(l), "\t")
		value, isFetch := strings.CutSuffix(value, " (fetch)")
		switch {
		case !isFetch:
		case name == "upstream":
			first = append(first, value)
		case name == "origin":
			second = append(second, value)
		default:
			rest = append(rest, value)
		}
		return true
	}, "remote", "-v")
	return slices.Concat(first, second, rest), err
}

// Details holds the facts about a commit that help to find it elsewhere.
type Details struct {
	Author    string
	Email     string
	Authored  time.Time
	Committed time.Time
	Message   string
}

// Details reads one commit.
func (c *Client) Details(ctx context.Context, file, id string) (*Details, error) {
	dir, err := c.commitDir(file, id)
	if err != nil {
		return nil, err
	}
	lines, err := c.output(ctx, dir, "show", "-s", "--no-show-signature", "--no-color", "--format=%an%n%ae%n%at%n%ct%n%B", id)
	if err != nil {
		return nil, err
	}
	if len(lines) < 4 {
		return nil, &Error{"unexpected output for commit " + id}
	}
	authored, _ := strconv.ParseInt(lines[2], 10, 64)
	committed, _ := strconv.ParseInt(lines[3], 10, 64)
	return &Details{
		Author: lines[0], Email: lines[1], Authored: time.Unix(authored, 0), Committed: time.Unix(committed, 0),
		Message: strings.TrimSpace(strings.Join(lines[4:], "\n")),
	}, nil
}

// MergeOf returns the merge that brought a commit into the current branch, or
// nil if the commit was made on the branch itself.
func (c *Client) MergeOf(ctx context.Context, file, id string) (*Details, error) {
	dir, err := c.commitDir(file, id)
	if err != nil {
		return nil, err
	}
	var merge, parent string
	err = c.run(ctx, dir, func(l []byte) bool {
		merge, parent, _ = strings.Cut(string(l), " ")
		parent, _, _ = strings.Cut(parent, " ")
		return false
	}, "log", "--merges", "--ancestry-path", "--reverse", "--no-show-signature", "--no-color", "--format=%H %P", id+"..HEAD")
	if err != nil || merge == "" {
		return nil, err
	}
	// The first merge after a commit on the branch itself brought in
	// something else. The commit is then older than its first parent.
	own := false
	err = c.run(ctx, dir, func([]byte) bool {
		own = true
		return false
	}, "rev-list", "--max-count=1", id, "^"+parent)
	if err != nil || !own {
		return nil, err
	}
	return c.Details(ctx, file, merge)
}

// PatchID returns an ID of the content of a commit, as git patch-id does. It is
// empty for merges and for very large commits.
func (c *Client) PatchID(ctx context.Context, file, id string) (string, error) {
	dir, err := c.commitDir(file, id)
	if err != nil {
		return "", err
	}
	var patch bytes.Buffer
	err = c.run(ctx, dir, func(l []byte) bool {
		patch.Write(l)
		patch.WriteByte('\n')
		return patch.Len() <= maxPatch
	}, "diff-tree", "-p", "-M", "--root", "--no-ext-diff", "--no-textconv", id)
	if err != nil || patch.Len() > maxPatch {
		return "", err
	}
	var out string
	err = c.runInput(ctx, dir, &patch, func(l []byte) bool {
		out, _, _ = strings.Cut(string(l), " ")
		return true
	}, "patch-id", "--stable")
	return out, err
}

// HasCommit reports whether the repository that holds file has a commit.
func (c *Client) HasCommit(ctx context.Context, file, id string) bool {
	dir, err := c.commitDir(file, id)
	return err == nil && c.run(ctx, dir, func([]byte) bool { return true }, "cat-file", "-e", id+"^{commit}") == nil
}

func (c *Client) commitDir(file, id string) (string, error) {
	if !idRE.MatchString(id) {
		return "", ErrBadCommit
	}
	dir, _, err := c.locate(file)
	return dir, err
}

// output collects at most maxMessage lines.
func (c *Client) output(ctx context.Context, dir string, args ...string) ([]string, error) {
	var lines []string
	err := c.run(ctx, dir, func(l []byte) bool {
		lines = append(lines, strings.ToValidUTF8(string(l), "\uFFFD"))
		return len(lines) < maxMessage
	}, args...)
	return lines, err
}

func isZero(id string) bool { return strings.Trim(id, "0") == "" }

func (c *Client) blame(ctx context.Context, dir string, b *Blame, target ...string) error {
	p := parser{commits: map[string]*commitInfo{}}
	args := []string{"blame", "--porcelain", "--no-textconv", fmt.Sprintf("-L%d,%d", b.From, b.To)}
	err := c.run(ctx, dir, p.line, append(args, target...)...)
	b.Groups = p.result()
	return err
}

type commitInfo struct {
	Commit
	time       int64
	path       string
	parent     string
	parentPath string
}

// parser reads the output of git blame --porcelain. Details of a commit come
// only with its first line.
type parser struct {
	commits map[string]*commitInfo
	cur     *commitInfo
	groups  []Group
}

func (p *parser) line(l []byte) bool {
	if len(l) > 0 && l[0] == '\t' {
		if n := len(p.groups); n > 0 {
			g := &p.groups[n-1]
			g.Text = append(g.Text, clip(l[1:]))
		}
		return true
	}
	key, value, _ := strings.Cut(string(l), " ")
	if idRE.MatchString(key) {
		p.start(key, strings.Fields(value))
		return true
	}
	if p.cur == nil {
		return true
	}
	value = strings.ToValidUTF8(value, "\uFFFD")
	switch key {
	case "author":
		p.cur.Author = value
	case "author-time":
		p.cur.time, _ = strconv.ParseInt(value, 10, 64)
	case "author-tz":
		p.cur.Date = date(p.cur.time, value)
	case "summary":
		p.cur.Summary = value
	case "boundary":
		p.cur.Boundary = true
	case "previous":
		id, name, _ := strings.Cut(value, " ")
		p.cur.parent, p.cur.parentPath = id, unquote(name)
	case "filename":
		p.cur.path = unquote(value)
	}
	return true
}

// start handles "ID original-line final-line [count]". The count is there only
// at the start of a group.
func (p *parser) start(id string, f []string) {
	p.cur = p.commits[id]
	if p.cur == nil {
		p.cur = &commitInfo{Commit: Commit{ID: id, Uncommitted: isZero(id)}}
		p.commits[id] = p.cur
	}
	if len(f) != 3 {
		return
	}
	from, _ := strconv.Atoi(f[0])
	line, _ := strconv.Atoi(f[1])
	count, _ := strconv.Atoi(f[2])
	p.groups = append(p.groups, Group{Line: line, Origin: Origin{Commit: id, From: from, To: from + count - 1}})
}

func (p *parser) result() []Group {
	for i := range p.groups {
		g := &p.groups[i]
		c := p.commits[g.Origin.Commit]
		g.Commit = c.Commit
		g.Origin.Path, g.Origin.Parent, g.Origin.ParentPath = c.path, c.parent, c.parentPath
	}
	if p.groups == nil {
		return []Group{}
	}
	return p.groups
}

// date formats the day in the time zone of the author, such as "+0900".
func date(sec int64, zone string) string {
	t := time.Unix(sec, 0).UTC()
	if z, err := time.Parse("-0700", zone); err == nil {
		t = t.In(z.Location())
	}
	return t.Format(time.DateOnly)
}

// unquote undoes the quoting that git applies to unusual file names.
func unquote(name string) string {
	if len(name) < 2 || name[0] != '"' || name[len(name)-1] != '"' {
		return name
	}
	if s, err := strconv.Unquote(name); err == nil {
		return s
	}
	return name
}

func clip(l []byte) string {
	l = bytes.TrimSuffix(l, []byte("\r"))
	if len(l) > maxText {
		l = l[:maxText]
	}
	return strings.ToValidUTF8(string(l), "\uFFFD")
}

var hunkRE = regexp.MustCompile(`^@@ -(\d+)(?:,(\d+))? \+(\d+)(?:,(\d+))? @@`)

// mapper finds the old lines that a diff replaced with the lines from..to.
// oldFrom stays 0 when all of them were added.
type mapper struct {
	from, to       int
	oldFrom, oldTo int
}

func (m *mapper) line(l []byte) bool {
	f := hunkRE.FindSubmatch(l)
	if f == nil {
		return true
	}
	num := func(b []byte) int {
		if len(b) == 0 {
			return 1 // A missing count means one line.
		}
		n, _ := strconv.Atoi(string(b))
		return n
	}
	old, oldCount, now, count := num(f[1]), num(f[2]), num(f[3]), num(f[4])
	if now > m.to {
		return false
	}
	if count == 0 || oldCount == 0 || now+count <= m.from {
		return true
	}
	first, last := old, old+oldCount-1
	if count == oldCount {
		// Most likely each line was edited in place.
		first = old + max(m.from-now, 0)
		last = old + min(m.to-now, count-1)
	}
	if m.oldFrom == 0 {
		m.oldFrom = first
	}
	m.oldTo = last
	return true
}
