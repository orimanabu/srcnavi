package tagger

import (
	"path"
	"slices"
	"strings"
	"sync"
	"time"
)

// Paths keeps the paths of the tree in memory. They are loaded again when the
// tags are updated.
type Paths struct {
	mu      sync.Mutex
	version time.Time
	paths   []pathItem
}

type pathItem struct {
	path  string
	lower string
}

// Find implements Backend.FindPaths. It calls load to list all paths.
func (p *Paths) Find(query string, limit int, version time.Time, load func(add func(path string)) error) ([]string, error) {
	words := strings.Fields(strings.ToLower(query))
	if len(words) == 0 {
		return []string{}, nil
	}
	list, err := p.all(version, load)
	if err != nil {
		return nil, err
	}
	return bestPaths(list, words, limit), nil
}

func (p *Paths) all(version time.Time, load func(add func(string)) error) ([]pathItem, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.paths != nil && p.version.Equal(version) {
		return p.paths, nil
	}
	list := []pathItem{}
	if err := load(func(path string) { list = append(list, pathItem{path, strings.ToLower(path)}) }); err != nil {
		return nil, err
	}
	p.paths, p.version = list, version
	return list, nil
}

func bestPaths(list []pathItem, words []string, limit int) []string {
	type match struct {
		path string
		rank int
	}
	compare := func(a, b match) int {
		if a.rank != b.rank {
			return a.rank - b.rank
		}
		if len(a.path) != len(b.path) {
			return len(a.path) - len(b.path)
		}
		return strings.Compare(a.path, b.path)
	}
	// Only the best matches are kept, in order, because a short word can
	// match almost every path of a large tree.
	var best []match
next:
	for _, item := range list {
		for _, w := range words {
			if !strings.Contains(item.lower, w) {
				continue next
			}
		}
		m := match{item.path, pathRank(item.lower, words)}
		at, _ := slices.BinarySearchFunc(best, m, compare)
		if at >= limit {
			continue
		}
		best = slices.Insert(best, at, m)
		best = best[:min(len(best), limit)]
	}
	out := make([]string, len(best))
	for i, m := range best {
		out[i] = m.path
	}
	return out
}

// pathRank is lower for better matches. The last word decides, since a query
// such as "sched core.c" or "sched/core.c" ends with the file name.
func pathRank(p string, words []string) int {
	word := words[len(words)-1]
	if p == word {
		return 0
	}
	word = word[strings.LastIndexByte(word, '/')+1:]
	base := path.Base(p)
	switch {
	case word == "":
		return 5
	case base == word:
		return 1
	case strings.TrimSuffix(base, path.Ext(base)) == word:
		return 2
	case strings.HasPrefix(base, word):
		return 3
	case strings.Contains(base, word):
		return 4
	}
	return 5
}
