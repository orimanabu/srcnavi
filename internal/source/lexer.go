package source

import (
	"path"
	"strings"

	"github.com/alecthomas/chroma/v2"
	"github.com/alecthomas/chroma/v2/lexers"
)

// lexerFor returns the lexer for a file, or nil if there is none.
func lexerFor(name string) chroma.Lexer {
	base := path.Base(name)
	switch ext := path.Ext(base); {
	case ext == ".lds" || strings.HasSuffix(base, ".lds.S") || strings.HasSuffix(base, ".lds.h"):
		// Linker scripts have the comments, strings and numbers of C, and
		// often go through its preprocessor.
		return lexers.Get("C")
	case ext == ".S" || ext == ".s":
		return assembly
	}
	return lexers.Match(base)
}

// isProse tells whether a file is text for people, or of an unknown kind.
func isProse(l chroma.Lexer) bool {
	if l == nil {
		return true
	}
	switch l.Config().Name {
	case "markdown", "reStructuredText", "plaintext", "Org Mode", "TeX":
		return true
	}
	return false
}

// assembly is for the GNU assembler with the C preprocessor, on any processor.
// The lexers in chroma do not fit: ArmAsm does not know C comments, and GAS
// takes everything after one of "#@;!|" for a comment, which hides macros and
// the immediate values of arm64.
//
// What starts a comment depends on the processor. Here "#" does at the start
// of a statement, and "#" and "@" do before a space.
var assembly = chroma.MustNewLexer(&chroma.Config{Name: "Assembly"}, func() chroma.Rules {
	return chroma.Rules{
		"common": {
			{Pattern: `/\*[\w\W]*?(?:\*/|\z)`, Type: chroma.CommentMultiline},
			{Pattern: `//[^\n]*`, Type: chroma.CommentSingle},
			{Pattern: `[ \t\r\f\v]+`, Type: chroma.Text},
		},
		// The start of a statement.
		"root": {
			chroma.Include("common"),
			{Pattern: `(#[ \t]*include[ \t]*)(<[^>\n]*>|"[^"\n]*")`, Type: chroma.ByGroups(chroma.CommentPreproc, chroma.CommentPreprocFile)},
			{Pattern: `#[ \t]*(?:define|undef|include|if|ifdef|ifndef|elif|else|endif|error|warning|pragma|line)\b`, Type: chroma.CommentPreproc, Mutator: chroma.Push("arguments")},
			{Pattern: `#[^\n]*`, Type: chroma.CommentSingle},
			{Pattern: `@(?=[ \t])[^\n]*`, Type: chroma.CommentSingle},
			{Pattern: `[\w.$\\@]+(?=[ \t]*:)`, Type: chroma.NameLabel},
			{Pattern: `[A-Za-z_.][\w.$]*(?=[ \t]*=)`, Type: chroma.Name},
			{Pattern: `\.[A-Za-z_]\w*`, Type: chroma.Keyword, Mutator: chroma.Push("arguments")},
			{Pattern: `[A-Za-z_][\w.$]*`, Type: chroma.NameFunction, Mutator: chroma.Push("arguments")},
			{Pattern: `[\n;:]`, Type: chroma.Text},
			chroma.Default(chroma.Push("arguments")),
		},
		"arguments": {
			chroma.Include("common"),
			{Pattern: `[\n;]`, Type: chroma.Text, Mutator: chroma.Pop(1)},
			{Pattern: `"(?:\\.|[^"\\\n])*"`, Type: chroma.LiteralString},
			{Pattern: `'(?:\\.|[^'\\\n])'`, Type: chroma.LiteralStringChar},
			{Pattern: `##`, Type: chroma.Operator},
			{Pattern: `\\(?:@|\w+)`, Type: chroma.NameVariable},
			{Pattern: `[#@](?=[ \t])[^\n]*`, Type: chroma.CommentSingle},
			{Pattern: `[A-Za-z_.][\w.$]*`, Type: chroma.Name},
			{Pattern: `\d+[bf]\b`, Type: chroma.NameLabel},
			{Pattern: `(?:0[xX][0-9a-fA-F]+|\d+)[uUlL]*`, Type: chroma.LiteralNumber},
			{Pattern: `.`, Type: chroma.Punctuation},
		},
	}
})
