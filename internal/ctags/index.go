package ctags

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"sync"
	"time"
)

// blockSize is the distance between the places where the search looks.
const blockSize = 8 << 10

// index finds names in one version of a sorted tags file without reading all
// of it: the tags of the Linux kernel have 1.5 GB. It keeps the names that it
// saw at the start of blocks, at most one for each block.
type index struct {
	f       *os.File
	size    int64
	version time.Time
	// escaped is set if file names have escape sequences.
	escaped bool

	mu   sync.Mutex
	keys map[int64]key
}

// key is the first line that starts in a block.
type key struct {
	name string
	at   int64
}

// openIndex opens a tags file, and checks that it can be searched. Closing the
// file is left to the garbage collector, since searches may still use it.
func openIndex(name string) (*index, error) {
	f, err := os.Open(name)
	if err != nil {
		return nil, err
	}
	x := &index{f: f, keys: map[int64]key{}}
	if err := x.readHeader(); err != nil {
		f.Close()
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	return x, nil
}

var errNoHeader = errors.New("not a tags file that ctags made")

func (x *index) readHeader() error {
	st, err := x.f.Stat()
	if err != nil {
		return err
	}
	if !st.Mode().IsRegular() {
		return errNoHeader
	}
	x.size, x.version = st.Size(), st.ModTime()
	sorted := ""
	r := x.lines(0)
	for {
		l, err := r.next()
		if err != nil && err != io.EOF {
			return err
		}
		if err == io.EOF || !bytes.HasPrefix(l, []byte("!_TAG_")) {
			break
		}
		f := strings.SplitN(string(l), "\t", 3)
		if len(f) < 2 {
			continue
		}
		switch f[0] {
		case "!_TAG_FILE_SORTED":
			sorted = f[1]
		case "!_TAG_OUTPUT_MODE":
			x.escaped = f[1] == "u-ctags"
		}
	}
	switch sorted {
	case "1":
		return nil
	case "":
		return errNoHeader
	}
	return errors.New("the tags are not sorted by byte value; run ctags with --sort=yes")
}

// lineReader reads the lines from one place on.
type lineReader struct {
	r   *bufio.Reader
	at  int64 // Where the next line starts.
	buf []byte
}

func (x *index) lines(at int64) *lineReader {
	return &lineReader{r: bufio.NewReaderSize(io.NewSectionReader(x.f, at, x.size-at), blockSize), at: at}
}

// next returns a line without its end. It is valid until the next call.
func (r *lineReader) next() ([]byte, error) {
	l, err := r.r.ReadSlice('\n')
	if err == bufio.ErrBufferFull {
		r.buf = append(r.buf[:0], l...)
		for err == bufio.ErrBufferFull {
			l, err = r.r.ReadSlice('\n')
			r.buf = append(r.buf, l...)
		}
		l = r.buf
	}
	r.at += int64(len(l))
	if err == io.EOF && len(l) > 0 {
		err = nil
	}
	return bytes.TrimRight(l, "\r\n"), err
}

func nameOf(line []byte) []byte {
	name, _, _ := bytes.Cut(line, []byte("\t"))
	return name
}

// key returns the first line that starts in a block or, for lines longer than
// a block, in a later one.
func (x *index) key(block int64) (key, error) {
	x.mu.Lock()
	k, ok := x.keys[block]
	x.mu.Unlock()
	if ok {
		return k, nil
	}
	r := x.lines(0)
	if block > 0 {
		// Start one byte early, to see whether a line starts exactly here.
		r = x.lines(block*blockSize - 1)
		if _, err := r.next(); err != nil && err != io.EOF {
			return key{}, err
		}
	}
	k.at = r.at
	l, err := r.next()
	switch err {
	case nil:
		k.name = string(nameOf(l))
	case io.EOF:
		k.name = "\xff\xff" // After every name.
	default:
		return key{}, err
	}
	x.mu.Lock()
	x.keys[block] = k
	x.mu.Unlock()
	return k, nil
}

// from calls fn for the lines with name and those after it, until fn returns
// false. The slices are valid during the call.
func (x *index) from(name string, fn func(name, line []byte) (bool, error)) error {
	var failed error
	blocks := int((x.size + blockSize - 1) / blockSize)
	n := sort.Search(blocks, func(i int) bool {
		k, err := x.key(int64(i))
		if err != nil {
			failed = err
		}
		return failed != nil || k.name >= name
	})
	if failed != nil {
		return failed
	}
	start := key{}
	if n > 0 {
		// Lines with the name can start in the block before.
		if start, failed = x.key(int64(n - 1)); failed != nil {
			return failed
		}
	}
	r := x.lines(start.at)
	target := []byte(name)
	for {
		l, err := r.next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		got := nameOf(l)
		if bytes.Compare(got, target) < 0 {
			continue
		}
		if more, err := fn(got, l); err != nil || !more {
			return err
		}
	}
}
