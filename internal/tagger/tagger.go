// Package tagger defines what srcnavi needs from a tool that indexes a source
// tree, and has the parts that do not depend on the tool.
package tagger

import (
	"context"
	"errors"
	"regexp"
	"time"
)

// Backend answers questions from the tags of one source tree. Its methods can
// be called at the same time. Paths are relative to the root, with slashes.
type Backend interface {
	// Root returns the root directory of the source tree.
	Root() string
	// Version returns a value that changes when the tags are updated. It is
	// the time when they were made.
	Version() time.Time
	// Traits describes the tool.
	Traits() Traits
	// File lists the names in one file. A file that is not in the tags gives
	// nil.
	File(ctx context.Context, file string) (*FileTags, error)
	// Find returns one page of the places that have a name.
	Find(ctx context.Context, q Query) (*Page, error)
	// Complete returns up to limit defined names that start with prefix.
	// Names that match its case come first.
	Complete(ctx context.Context, prefix string, limit int) ([]string, error)
	// FindPaths returns up to limit paths that contain every word of query,
	// ignoring case. The best matches come first.
	FindPaths(ctx context.Context, query string, limit int) ([]string, error)
}

// Traits tells the interface how a tool differs from others.
type Traits struct {
	// Name is the name of the tool.
	Name string `json:"tagger"`
	// References is false if only definitions can be found.
	References bool `json:"references"`
	// Update tells the user how to update the tags.
	Update string `json:"update"`
	// NoNames, if set, is advice for a file in the tags without any names.
	NoNames string `json:"noNames,omitempty"`
}

var (
	// ErrNoTags is returned when there are no tags for a directory.
	ErrNoTags = errors.New("no tags found")
	// ErrBadName is returned for names that do not have the form of an
	// identifier.
	ErrBadName = errors.New("not an identifier")
	// ErrBadCursor is returned for a malformed Query.Cursor.
	ErrBadCursor = errors.New("bad cursor")
)

var nameRE = regexp.MustCompile(`^[\p{L}_][\p{L}\p{N}_]*$`)

// IsName tells whether s has the form of an identifier.
func IsName(s string) bool { return len(s) <= 512 && nameRE.MatchString(s) }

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

// FileTags holds the names in one file that can become links.
type FileTags struct {
	// Defs maps a defined name to the lines that define it.
	Defs map[string][]int
	// Refs has names that are defined somewhere in the tree.
	Refs map[string]bool
	// Syms has names that are not defined in the tree.
	Syms map[string]bool
	// Guessed means that Refs has every word that is defined somewhere, and
	// not only those that a parser took for a reference.
	Guessed bool
}

// Empty tells whether there are no names at all.
func (t *FileTags) Empty() bool { return len(t.Defs)+len(t.Refs)+len(t.Syms) == 0 }
