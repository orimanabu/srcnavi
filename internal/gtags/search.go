package gtags

import (
	"context"
	"path"
	"slices"
	"strings"
	"sync"
	"time"
)

// Complete returns up to limit defined names that start with prefix. Names
// that match its case come first.
func (c *Client) Complete(ctx context.Context, prefix string, limit int) ([]string, error) {
	if !nameRE.MatchString(prefix) || len(prefix) > 512 {
		return nil, ErrBadName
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

// pathList keeps the paths of the tree in memory. It is reloaded when the tags
// are updated.
type pathList struct {
	mu      sync.Mutex
	version time.Time
	paths   []pathItem
}

type pathItem struct {
	path  string
	lower string
}

func (c *Client) allPaths(ctx context.Context) ([]pathItem, error) {
	c.paths.mu.Lock()
	defer c.paths.mu.Unlock()
	version := c.Version()
	if c.paths.paths != nil && c.paths.version.Equal(version) {
		return c.paths.paths, nil
	}
	list := []pathItem{}
	err := c.lines(ctx, func(l []byte) bool {
		p := string(l)
		list = append(list, pathItem{p, strings.ToLower(p)})
		return true
	}, "-P", "-o") // -o adds files without tags, such as documents.
	if err != nil {
		return nil, err
	}
	c.paths.paths, c.paths.version = list, version
	return list, nil
}

// FindPaths returns up to limit paths that contain every word of query,
// ignoring case. Matches in the file name come before matches in directories.
func (c *Client) FindPaths(ctx context.Context, query string, limit int) ([]string, error) {
	words := strings.Fields(strings.ToLower(query))
	if len(words) == 0 {
		return []string{}, nil
	}
	list, err := c.allPaths(ctx)
	if err != nil {
		return nil, err
	}
	return bestPaths(list, words, limit), nil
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
