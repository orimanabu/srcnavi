// Package source reads files below a root directory and renders them as HTML.
package source

import (
	"bytes"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"
)

var (
	// ErrNotFile is returned when a path is not a regular file.
	ErrNotFile = errors.New("not a regular file")
	// ErrBadPath is returned for paths that are not relative to the root.
	ErrBadPath = errors.New("bad path")
)

// Tree gives read-only access to a source tree. It refuses paths and symbolic
// links that lead outside the root.
type Tree struct {
	root *os.Root
}

// OpenTree opens the tree rooted at dir.
func OpenTree(dir string) (*Tree, error) {
	r, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	return &Tree{root: r}, nil
}

func valid(name string) bool {
	return fs.ValidPath(name) && !strings.ContainsRune(name, 0) && !hidden(name)
}

// hidden reports whether name is in a .git directory, which can hold
// credentials and is not source code.
func hidden(name string) bool {
	return slices.Contains(strings.Split(name, "/"), ".git")
}

// Entry is one item in a directory.
type Entry struct {
	Name string `json:"name"`
	Dir  bool   `json:"dir,omitempty"`
}

// List returns the entries of one directory, directories first.
func (t *Tree) List(dir string) ([]Entry, error) {
	if !valid(dir) {
		return nil, ErrBadPath
	}
	f, err := t.root.Open(dir)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	des, err := f.ReadDir(-1)
	if err != nil {
		return nil, err
	}
	out := []Entry{}
	for _, de := range des {
		mode := de.Type()
		if mode&fs.ModeSymlink != 0 {
			st, err := t.root.Stat(path.Join(dir, de.Name()))
			if err != nil {
				continue // Broken, or outside the root.
			}
			mode = st.Mode()
		}
		if de.Name() == ".git" || !mode.IsDir() && !mode.IsRegular() {
			continue
		}
		out = append(out, Entry{Name: de.Name(), Dir: mode.IsDir()})
	}
	slices.SortFunc(out, func(a, b Entry) int {
		if a.Dir != b.Dir {
			if a.Dir {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Name, b.Name)
	})
	return out, nil
}

// IsDir reports whether name is a directory in the tree.
func (t *Tree) IsDir(name string) bool {
	if !valid(name) {
		return false
	}
	st, err := t.root.Stat(name)
	return err == nil && st.IsDir()
}

// Open opens a regular file. The caller must close it.
func (t *Tree) Open(name string) (*os.File, fs.FileInfo, error) {
	if !valid(name) {
		return nil, nil, ErrBadPath
	}
	// Check the type first, because opening a named pipe would block.
	st, err := t.root.Stat(name)
	if err != nil {
		return nil, nil, err
	}
	if !st.Mode().IsRegular() {
		return nil, nil, ErrNotFile
	}
	f, err := t.root.Open(name)
	if err != nil {
		return nil, nil, err
	}
	if st, err = f.Stat(); err != nil {
		f.Close()
		return nil, nil, err
	}
	return f, st, nil
}

// IsBinary reports whether the start of the file has a NUL byte.
func IsBinary(r io.ReaderAt) (bool, error) {
	buf := make([]byte, 8000)
	n, err := r.ReadAt(buf, 0)
	if err != nil && err != io.EOF {
		return false, err
	}
	return bytes.IndexByte(buf[:n], 0) >= 0, nil
}

// indexStep is the number of lines between recorded offsets.
const indexStep = 100

// LineIndex finds lines in a large file without keeping the file in memory.
type LineIndex struct {
	Lines   int
	offsets []int64 // Start of lines 1, 1+indexStep, 1+2*indexStep, ...
	size    int64
}

// Size returns the approximate memory use in bytes.
func (x *LineIndex) Size() int { return 8*len(x.offsets) + 64 }

// NewLineIndex reads r once and records line positions.
func NewLineIndex(r io.Reader) (*LineIndex, error) {
	x := &LineIndex{offsets: []int64{0}}
	buf := make([]byte, 256<<10)
	last := byte('\n')
	for {
		n, err := r.Read(buf)
		for p := 0; p < n; {
			i := bytes.IndexByte(buf[p:n], '\n')
			if i < 0 {
				break
			}
			p += i + 1
			x.Lines++
			if x.Lines%indexStep == 0 {
				x.offsets = append(x.offsets, x.size+int64(p))
			}
		}
		if n > 0 {
			last = buf[n-1]
			x.size += int64(n)
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
	}
	if last != '\n' {
		x.Lines++
	}
	return x, nil
}

// Read returns count lines starting at line from, which counts from 1.
func (x *LineIndex) Read(r io.ReaderAt, from, count int) ([]string, error) {
	if from < 1 || from > x.Lines || count < 1 {
		return nil, nil
	}
	to := min(from+count-1, x.Lines)
	first := (from - 1) / indexStep
	start, end := x.offsets[first], x.size
	if i := (to-1)/indexStep + 1; i < len(x.offsets) {
		end = x.offsets[i]
	}
	buf := make([]byte, end-start)
	if _, err := r.ReadAt(buf, start); err != nil && err != io.EOF {
		return nil, err
	}
	lines := SplitLines(buf)
	skip := from - 1 - first*indexStep
	if skip >= len(lines) {
		return nil, nil // The file shrank after it was indexed.
	}
	return lines[skip:min(skip+to-from+1, len(lines))], nil
}

// SplitLines splits text into valid UTF-8 lines without line endings.
func SplitLines(text []byte) []string {
	if len(text) == 0 {
		return nil
	}
	s := strings.ToValidUTF8(string(text), "\uFFFD")
	lines := strings.Split(strings.TrimSuffix(s, "\n"), "\n")
	for i, l := range lines {
		lines[i] = strings.TrimSuffix(l, "\r")
	}
	return lines
}
