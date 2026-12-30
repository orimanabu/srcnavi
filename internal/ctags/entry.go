package ctags

import (
	"bytes"
	"path"
	"strconv"
	"strings"
)

// entry is one line of a tags file.
type entry struct {
	path string // Relative to the root.
	line int    // 0 if the tags do not have it.
	// pattern is the text of the source line, or its start if the line does
	// not end there. It is empty if the tags only have the line number.
	pattern string
	whole   bool
}

// split divides a line after the name into the file name and the rest.
func split(line []byte) (file, rest []byte, ok bool) {
	_, l, ok1 := bytes.Cut(line, []byte("\t"))
	file, rest, ok2 := bytes.Cut(l, []byte("\t"))
	return file, rest, ok1 && ok2 && len(file) > 0
}

// parse reads the address and the fields of an entry, as in
//
//	12;/^int f(void)$/;"	f	line:12
//
// where each part of the address can be missing.
func (e *entry) parse(rest []byte) bool {
	digits := 0
	for digits < len(rest) && rest[digits] >= '0' && rest[digits] <= '9' {
		digits++
	}
	e.line, _ = strconv.Atoi(string(rest[:digits]))
	rest = rest[digits:]
	if digits > 0 && len(rest) > 1 && rest[0] == ';' && (rest[1] == '/' || rest[1] == '?') {
		rest = rest[1:]
	}
	if len(rest) > 0 && (rest[0] == '/' || rest[0] == '?') {
		var ok bool
		if rest, ok = e.parsePattern(rest); !ok {
			return false
		}
	} else if digits == 0 {
		return false
	}
	if _, fields, ok := bytes.Cut(rest, []byte(";\"\t")); ok && e.line == 0 {
		for f := range bytes.SplitSeq(fields, []byte("\t")) {
			if n, ok := bytes.CutPrefix(f, []byte("line:")); ok {
				e.line, _ = strconv.Atoi(string(n))
				break
			}
		}
	}
	return true
}

// parsePattern reads a search command, such as /^a \/ b$/, and returns what
// follows it. The pattern is plain text, where only the delimiter, backslashes
// and a dollar sign at the end are escaped.
func (e *entry) parsePattern(s []byte) (rest []byte, ok bool) {
	delimiter := s[0]
	s = bytes.TrimPrefix(s[1:], []byte("^"))
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c == '\\' && i+1 < len(s) && (s[i+1] == '\\' || s[i+1] == '$' || s[i+1] == delimiter):
			i++
			b.WriteByte(s[i])
		case c == '$' && i+1 < len(s) && s[i+1] == delimiter:
			e.whole = true
		case c == delimiter:
			// Source lines are made valid in the same way.
			e.pattern = strings.ToValidUTF8(b.String(), "\uFFFD")
			return s[i+1:], true
		default:
			b.WriteByte(c)
		}
	}
	return nil, false
}

// matches tells whether the entry was made from a source line.
func (e *entry) matches(line string) bool {
	if e.whole {
		return line == e.pattern
	}
	return strings.HasPrefix(line, e.pattern)
}

// cleanPath turns the name of a file in the tags into a path below one of the
// roots. Others give an empty string.
func cleanPath(name []byte, escaped bool, roots []string) string {
	s := string(name)
	if escaped && strings.Contains(s, `\`) {
		s = unescape(s)
	}
	if strings.HasPrefix(s, "/") {
		s = path.Clean(s)
		for _, root := range roots {
			if rel, ok := strings.CutPrefix(s, strings.TrimSuffix(root, "/")+"/"); ok {
				return rel
			}
		}
		return ""
	}
	if s[0] == '.' || strings.Contains(s, "/.") || strings.Contains(s, "//") {
		if s = path.Clean(s); s == ".." || strings.HasPrefix(s, "../") {
			return ""
		}
	}
	return s
}

// unescape undoes the escapes that Universal Ctags uses in file names.
func unescape(s string) string {
	const from, to = `\abtnvfr`, "\\\a\b\t\n\v\f\r"
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) {
			if at := strings.IndexByte(from, s[i+1]); at >= 0 {
				b.WriteByte(to[at])
				i++
				continue
			}
			if s[i+1] == 'x' && i+3 < len(s) {
				if n, err := strconv.ParseUint(s[i+2:i+4], 16, 8); err == nil {
					b.WriteByte(byte(n))
					i += 3
					continue
				}
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}
