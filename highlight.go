package main

import (
	"path/filepath"
	"strings"

	"github.com/alecthomas/chroma/v2"
	"github.com/alecthomas/chroma/v2/lexers"
)

// duetLexer highlights Duet (and its older names, .flx and .cdsl):
// Widget(...) calls, key: arguments, Enum.member tokens, strings with
// ${…} and {{…}} interpolation, numbers, booleans and // comments.
var duetLexer = lexers.Register(chroma.MustNewLexer(
	&chroma.Config{Name: "Duet", Aliases: []string{"duet", "flux"}, Filenames: []string{"*.duet", "*.flx", "*.cdsl"}},
	func() chroma.Rules {
		return chroma.Rules{
			"root": {
				{Pattern: `//[^\n]*`, Type: chroma.CommentSingle},
				{Pattern: `/\*[\s\S]*?\*/`, Type: chroma.CommentMultiline},
				{Pattern: `"`, Type: chroma.LiteralString, Mutator: chroma.Push("string")},
				{Pattern: `\b(true|false|null)\b`, Type: chroma.KeywordConstant},
				{Pattern: `\b(state|props|item|index|data|route|query|user|tenant|theme|event|value)\b(?=\.)`, Type: chroma.NameBuiltin},
				{Pattern: `\b[A-Z][A-Za-z0-9_]*(?=\.)`, Type: chroma.NameClass},
				{Pattern: `\b[A-Z][A-Za-z0-9_]*(?=\s*\()`, Type: chroma.NameFunction},
				{Pattern: `\b[A-Z][A-Za-z0-9_]*\b`, Type: chroma.NameClass},
				{Pattern: `\b[a-z_][A-Za-z0-9_]*(?=\s*:)`, Type: chroma.NameAttribute},
				{Pattern: `\.[a-zA-Z_][A-Za-z0-9_]*`, Type: chroma.NameConstant},
				{Pattern: `-?\b[0-9]+(\.[0-9]+)?\b`, Type: chroma.LiteralNumber},
				{Pattern: `[-+*/%=!<>&|?]+`, Type: chroma.Operator},
				{Pattern: `[()\[\]{},:]`, Type: chroma.Punctuation},
				{Pattern: `[a-z_][A-Za-z0-9_]*`, Type: chroma.Name},
				{Pattern: `\s+`, Type: chroma.TextWhitespace},
				{Pattern: `.`, Type: chroma.Text},
			},
			"string": {
				{Pattern: `\\.`, Type: chroma.LiteralStringEscape},
				{Pattern: `\$\{[^}]*\}|\{\{[^}]*\}\}`, Type: chroma.LiteralStringInterpol},
				{Pattern: `"`, Type: chroma.LiteralString, Mutator: chroma.Pop(1)},
				{Pattern: `[^"\\$\{]+|[$\{]`, Type: chroma.LiteralString},
			},
		}
	},
))

// lexerFor picks a lexer from the file name, then from the content.
func lexerFor(path, text string) chroma.Lexer {
	l := lexers.Match(filepath.Base(path))
	if l == nil {
		l = lexers.Analyse(text)
	}
	if l == nil {
		return nil
	}
	return chroma.Coalesce(l)
}

func langName(path, text string) string {
	if l := lexerFor(path, text); l != nil {
		return l.Config().Name
	}
	return "plain text"
}

// upskaleToken maps a token type onto the app's own palette (the "Upskale" theme).
func upskaleToken(t chroma.TokenType) cst {
	switch {
	case t.InCategory(chroma.Comment):
		return cst{fg: cSteel, italic: true}
	case t == chroma.KeywordConstant || t == chroma.NameConstant || t == chroma.NameBuiltinPseudo:
		return cst{fg: cAmber}
	case t == chroma.KeywordType:
		return cst{fg: cAccent}
	case t.InCategory(chroma.Keyword):
		return cst{fg: cViolet, bold: true}
	case t == chroma.LiteralStringInterpol || t == chroma.LiteralStringEscape:
		return cst{fg: cClaude, bold: true}
	case t.InSubCategory(chroma.LiteralString):
		return cst{fg: cGreen}
	case t.InSubCategory(chroma.LiteralNumber):
		return cst{fg: cAmber}
	case t == chroma.NameFunction || t == chroma.NameFunctionMagic:
		return cst{fg: cBlue, bold: true}
	case t == chroma.NameClass || t == chroma.NameNamespace:
		return cst{fg: cAccent}
	case t == chroma.NameAttribute || t == chroma.NameTag || t == chroma.NameProperty:
		return cst{fg: cOffset}
	case t == chroma.NameBuiltin || t == chroma.NameDecorator:
		return cst{fg: cClaude}
	case t.InCategory(chroma.Operator) || t == chroma.Punctuation:
		return cst{fg: cSteel}
	case t.InCategory(chroma.Generic):
		return cst{fg: cOffset}
	}
	return cst{fg: cText}
}

// span is a run of one line's text in one style.
type span struct {
	text  string
	style cst
}

// highlightLines splits text into lines of styled spans.
func highlightLines(path, text string) [][]span {
	lines := [][]span{nil}
	add := func(s string, st cst) {
		for i, part := range strings.Split(s, "\n") {
			if i > 0 {
				lines = append(lines, nil)
			}
			if part != "" {
				lines[len(lines)-1] = append(lines[len(lines)-1], span{part, st})
			}
		}
	}
	l := lexerFor(path, text)
	if l == nil || len(text) > 400_000 {
		add(text, cst{fg: cText})
		return lines
	}
	it, err := l.Tokenise(nil, text)
	if err != nil {
		add(text, cst{fg: cText})
		return lines
	}
	for tok := it(); tok != chroma.EOF; tok = it() {
		add(tok.Value, tokenStyle(tok.Type))
	}
	return lines
}

// tokenStyle is how the current editor theme draws a token.
func tokenStyle(t chroma.TokenType) cst { return tokenStyleIn(curTheme(), t) }
