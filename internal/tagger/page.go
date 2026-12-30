package tagger

import (
	"fmt"
	"path"
	"strconv"
	"strings"
)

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

// Phase is one step of the nearest-first ordering.
type Phase struct {
	File string // Search this file only.
	Dir  string // Otherwise search below this directory; empty means all.
}

// Covers tells whether a file belongs to the phase.
func (p Phase) Covers(file string) bool {
	if p.File != "" {
		return p.File == file
	}
	return within(p.Dir, file)
}

func within(dir, file string) bool {
	return dir == "" || strings.HasPrefix(file, dir+"/")
}

func phases(file, dir string) []Phase {
	var ps []Phase
	if file != "" && within(dir, file) {
		ps = append(ps, Phase{File: file})
		if d := path.Dir(file); d != "." && d != dir {
			ps = append(ps, Phase{Dir: d})
		}
	}
	return append(ps, Phase{Dir: dir})
}

// Collect builds one page. It calls run for each phase, which passes the
// results of that phase to add, always in the same order and with those of one
// line together. When add returns false, run has to stop and return nil. So no
// more is read than the page needs, because common names have hundreds of
// thousands of references.
func Collect(q Query, run func(p Phase, add func(Location) bool) error) (*Page, error) {
	if !IsName(q.Name) {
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
				if done.Covers(loc.Path) {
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
		if err := run(ps[i], add); err != nil {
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

// maxText bounds the source text returned with one location.
const maxText = 300

// Clip prepares a source line for Location.Text.
func Clip(text []byte) string {
	s := strings.TrimSpace(string(text[:min(len(text), 64*maxText)]))
	return strings.ToValidUTF8(s[:min(len(s), maxText)], "")
}
