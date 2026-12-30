package source

import (
	"html"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/alecthomas/chroma/v2"

	"github.com/orimanabu/srcnavi/internal/tagger"
)

const (
	// ChunkLines is the number of lines in one block of HTML.
	ChunkLines = 100
	// maxHighlightLine is the longest line, in bytes, that gets highlighted.
	maxHighlightLine = 10_000
	// maxShownLine is the longest line, in bytes, that is shown in full.
	maxShownLine = 10_000
)

var identRE = regexp.MustCompile(`[\p{L}_][\p{L}\p{N}_]*`)

// Render returns the lines as highlighted HTML. Identifiers found in tags
// become links; their class says what a click does.
func Render(name string, lines []string, tags *tagger.FileTags) string {
	lexer := lexerFor(name)
	guessed := tags != nil && tags.Guessed
	if guessed && isProse(lexer) {
		// Ordinary words would become links to anything of the same name.
		tags = &tagger.FileTags{Defs: tags.Defs, Guessed: true}
	}
	r := &renderer{link: tagLinker(tags)}
	long := slices.ContainsFunc(lines, func(l string) bool { return len(l) > maxHighlightLine })
	if lexer == nil || long {
		r.plain(lines, 1)
		return r.b.String()
	}
	text := strings.Join(lines, "\n") + "\n"
	// Keep line endings as they are, so that line numbers match the tags.
	it, err := chroma.Coalesce(lexer).Tokenise(&chroma.TokeniseOptions{State: "root"}, text)
	if err != nil {
		r.plain(lines, 1)
		return r.b.String()
	}
	r.line, r.last = 1, len(lines)
	r.open()
	for tok := it(); tok != chroma.EOF; tok = it() {
		class, linkable := classify(tok.Type)
		if guessed && class == "kw" {
			linkable = false // Some tree has a macro for any keyword.
		}
		for i, part := range strings.Split(tok.Value, "\n") {
			if i > 0 {
				r.newline()
			}
			if part != "" && r.line <= r.last {
				r.span(class, part, linkable)
			}
		}
	}
	for r.line <= r.last {
		r.newline()
	}
	return r.b.String()
}

// RenderPlain returns lines of a large file, where from is the number of the
// first one. Every identifier becomes a link, because checking them against
// the tags would cost too much.
func RenderPlain(lines []string, from int) string {
	r := &renderer{link: func(string, int) string { return "u" }}
	r.plain(lines, from)
	return r.b.String()
}

func tagLinker(t *tagger.FileTags) func(string, int) string {
	if t == nil {
		return func(string, int) string { return "" }
	}
	return func(name string, line int) string {
		switch defs, ok := t.Defs[name]; {
		case slices.Contains(defs, line):
			return "d"
		case ok || t.Refs[name]:
			return "r"
		case t.Syms[name]:
			return "s"
		}
		return ""
	}
}

type renderer struct {
	b    strings.Builder
	link func(name string, line int) string
	line int
	last int
}

func (r *renderer) plain(lines []string, from int) {
	if len(lines) == 0 {
		return
	}
	r.line, r.last = from, from+len(lines)-1
	r.open()
	for _, l := range lines {
		cut := len(l) > maxShownLine
		if cut {
			l = strings.ToValidUTF8(l[:maxShownLine], "")
		}
		r.span("", l, true)
		if cut {
			r.b.WriteString(`<em>… line truncated</em>`)
		}
		r.newline()
	}
}

// open starts the first line. newline ends a line and starts the next one.
func (r *renderer) open() {
	if r.line <= r.last {
		r.b.WriteString(`<div class="c">`)
		r.startLine()
	}
}

func (r *renderer) startLine() {
	n := strconv.Itoa(r.line)
	r.b.WriteString(`<div class="l"><i data-n="` + n + `"></i>`)
}

func (r *renderer) newline() {
	if r.line > r.last {
		return
	}
	r.b.WriteString("\n</div>")
	r.line++
	if r.line > r.last {
		r.b.WriteString("</div>")
		return
	}
	if (r.line-1)%ChunkLines == 0 {
		r.b.WriteString(`</div><div class="c">`)
	}
	r.startLine()
}

func (r *renderer) span(class, text string, linkable bool) {
	if class != "" {
		r.b.WriteString(`<span class="` + class + `">`)
	}
	pos := 0
	if linkable {
		for _, m := range identRE.FindAllStringIndex(text, -1) {
			// Skip suffixes of numbers, such as the "UL" in "10UL".
			if m[0] > 0 && text[m[0]-1] >= '0' && text[m[0]-1] <= '9' {
				continue
			}
			name := text[m[0]:m[1]]
			if kind := r.link(name, r.line); kind != "" {
				r.b.WriteString(html.EscapeString(text[pos:m[0]]))
				r.b.WriteString(`<a class="` + kind + `">` + name + `</a>`)
				pos = m[1]
			}
		}
	}
	r.b.WriteString(html.EscapeString(text[pos:]))
	if class != "" {
		r.b.WriteString(`</span>`)
	}
}

// classify maps a token type to a CSS class, and tells whether identifiers in
// the token can be links.
func classify(t chroma.TokenType) (class string, linkable bool) {
	switch {
	case t == chroma.CommentPreproc:
		return "kp", true
	case t == chroma.CommentPreprocFile:
		return "ks", false
	case t.InCategory(chroma.Comment):
		return "kc", false
	case t == chroma.KeywordType:
		return "kt", true
	case t.InCategory(chroma.Keyword):
		return "kw", true
	case t.InSubCategory(chroma.LiteralString):
		return "ks", false
	case t.InSubCategory(chroma.LiteralNumber):
		return "kn", false
	case t == chroma.NameFunction:
		return "kf", true
	}
	return "", true
}
