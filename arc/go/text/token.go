// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package text

import (
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/antlr4-go/antlr/v4"
	"github.com/synnaxlabs/arc/literal"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/x/set"
)

// Path is a dotted name in a token stream: an identifier, then one or more pairs of a
// dot and an identifier. A quoted channel path is one too, in one token.
type Path struct {
	// Idents holds the index of each identifier of the path in the token stream, or the
	// index of the token of a quoted path.
	Idents []int
	// Name is the name that the path holds.
	Name parser.Name
}

// Paths returns the dotted and the quoted names of tokens in order, skipping the
// identifiers in skip.
func Paths(tokens []antlr.Token, skip set.Set[int]) []Path {
	var paths []Path
	for _, n := range names(tokens, skip) {
		if n.Name.Quoted || len(n.Idents) > 1 {
			paths = append(paths, n)
		}
	}
	return paths
}

// names returns the bare, dotted, and quoted names of tokens in order, skipping the
// identifiers in skip.
func names(tokens []antlr.Token, skip set.Set[int]) []Path {
	var (
		out []Path
		cur []int
	)
	end := func() {
		if len(cur) > 0 {
			out = append(out, Path{Idents: cur, Name: name(tokens, cur)})
		}
		cur = nil
	}
	expectDot := false
	for i, t := range tokens {
		if t.GetChannel() != antlr.TokenDefaultChannel {
			continue
		}
		switch tt := t.GetTokenType(); {
		case expectDot && tt == parser.ArcLexerDOT:
			expectDot = false
		case !expectDot && tt == parser.ArcLexerIDENTIFIER && !skip.Contains(i):
			cur, expectDot = append(cur, i), true
		default:
			// A dot that no identifier follows ends the name before it.
			end()
			expectDot = false
			switch {
			case tt == parser.ArcLexerIDENTIFIER && !skip.Contains(i):
				cur, expectDot = []int{i}, true
			case tt == parser.ArcLexerCHANNEL_PATH:
				n := parser.QuotedName(t.GetText())
				n.Callee = callFollows(tokens, i)
				out = append(out, Path{Idents: []int{i}, Name: n})
			}
		}
	}
	end()
	return out
}

func name(tokens []antlr.Token, idents []int) parser.Name {
	var tail strings.Builder
	for i, idx := range idents[1:] {
		if i > 0 {
			tail.WriteByte('.')
		}
		tail.WriteString(tokens[idx].GetText())
	}
	return parser.Name{
		Head:   tokens[idents[0]].GetText(),
		Tail:   tail.String(),
		Callee: callFollows(tokens, idents[len(idents)-1]),
	}
}

// callFollows reports whether the next token after i that the parser reads opens a
// call.
func callFollows(tokens []antlr.Token, i int) bool {
	next, ok := visible(tokens, i, 1)
	return ok && next.GetTokenType() == parser.ArcLexerLPAREN
}

// CalleeAt reports whether a call follows the name that the identifier at i is a
// segment of, as in `len(x)` or `math.avg(x)`.
func CalleeAt(tokens []antlr.Token, i int) bool {
	for i+2 < len(tokens) && tokens[i+1].GetTokenType() == parser.ArcLexerDOT &&
		tokens[i+2].GetTokenType() == parser.ArcLexerIDENTIFIER {
		i += 2
	}
	return callFollows(tokens, i)
}

// ArgumentCallee reports whether the identifier at i names an argument of a call, as
// `period` in `interval(period=1s)`, and returns the name that the call calls. The path
// is empty when the call calls no plain name, as in `tour().three(a=1)`.
func ArgumentCallee(tokens []antlr.Token, i int) (Path, bool) {
	if tokens[i].GetTokenType() != parser.ArcLexerIDENTIFIER {
		return Path{}, false
	}
	next, ok := visible(tokens, i, 1)
	if !ok || next.GetTokenType() != parser.ArcLexerASSIGN {
		return Path{}, false
	}
	prev, ok := visible(tokens, i, -1)
	if !ok || (prev.GetTokenType() != parser.ArcLexerLPAREN &&
		prev.GetTokenType() != parser.ArcLexerCOMMA) {
		return Path{}, false
	}
	// A comma also splits the items of a stage body, where the name is the target of an
	// assignment.
	open := opener(tokens, i)
	if open < 0 || tokens[open].GetTokenType() != parser.ArcLexerLPAREN {
		return Path{}, false
	}
	return nameBefore(tokens, open), true
}

// nameBefore returns the bare or dotted name that ends before the token at end, or an
// empty path when none does.
func nameBefore(tokens []antlr.Token, end int) Path {
	var (
		idents    []int
		wantIdent = true
	)
	for i := end - 1; i >= 0; i-- {
		if tokens[i].GetChannel() != antlr.TokenDefaultChannel {
			continue
		}
		want := parser.ArcLexerDOT
		if wantIdent {
			want = parser.ArcLexerIDENTIFIER
		}
		if tokens[i].GetTokenType() != want {
			break
		}
		if wantIdent {
			idents = append(idents, i)
		}
		wantIdent = !wantIdent
	}
	// A dot that no identifier comes before continues an expression, not a name.
	if wantIdent {
		return Path{}
	}
	slices.Reverse(idents)
	return Path{Idents: idents, Name: name(tokens, idents)}
}

// opener returns the index of the innermost bracket that is open at i, or -1 when none
// is.
func opener(tokens []antlr.Token, i int) int {
	depth := 0
	for j := i - 1; j >= 0; j-- {
		switch tokens[j].GetTokenType() {
		case parser.ArcLexerRPAREN, parser.ArcLexerRBRACE, parser.ArcLexerRBRACKET:
			depth++
		case parser.ArcLexerLPAREN, parser.ArcLexerLBRACE, parser.ArcLexerLBRACKET:
			if depth == 0 {
				return j
			}
			depth--
		}
	}
	return -1
}

// unitParts holds the types of the tokens that the unit of a type can have.
var unitParts = []int{
	parser.ArcLexerIDENTIFIER, parser.ArcLexerSTAR, parser.ArcLexerSLASH,
	parser.ArcLexerCARET, parser.ArcLexerINTEGER_LITERAL,
}

// IsUnit reports whether the token at i names a unit of a number or a type, as in 3s,
// f64 s, and f64 m^2/s.
func IsUnit(tokens []antlr.Token, i int) bool {
	if tokens[i].GetTokenType() != parser.ArcLexerIDENTIFIER {
		return false
	}
	start := tokens[i].GetStart()
	back := func() int {
		i--
		for i >= 0 && tokens[i].GetChannel() != antlr.TokenDefaultChannel {
			i--
		}
		if i < 0 {
			return antlr.TokenEOF
		}
		return tokens[i].GetTokenType()
	}
	tt := back()
	if tt == parser.ArcLexerINTEGER_LITERAL || tt == parser.ArcLexerFLOAT_LITERAL {
		return tokens[i].GetStop()+1 == start
	}
	if tt == parser.ArcLexerSTAR || tt == parser.ArcLexerSLASH {
		for slices.Contains(unitParts, tt) {
			tt = back()
		}
	}
	switch tt {
	case parser.ArcLexerI8, parser.ArcLexerI16, parser.ArcLexerI32, parser.ArcLexerI64,
		parser.ArcLexerU8, parser.ArcLexerU16, parser.ArcLexerU32, parser.ArcLexerU64,
		parser.ArcLexerF32, parser.ArcLexerF64, parser.ArcLexerSTR, parser.ArcLexerBOOL:
		return true
	}
	return false
}

// visible returns the nearest token that the parser reads from i in the direction step,
// which is 1 or -1, and false when none is there.
func visible(tokens []antlr.Token, i, step int) (antlr.Token, bool) {
	for j := i + step; j >= 0 && j < len(tokens); j += step {
		if t := tokens[j]; t.GetChannel() == antlr.TokenDefaultChannel {
			return t, true
		}
	}
	return nil, false
}

// ImportNames returns the index in tokens of each module name inside an import
// statement: the path heads, the dotted path tails, and the aliases, in both the bare
// and the parenthesized form. It leaves out the import keyword.
func ImportNames(tokens []antlr.Token) set.Set[int] {
	out := make(set.Set[int])
	shown := defaultChannelTokens(tokens)
	for vi := 0; vi < len(shown); vi++ {
		if shown[vi].tt != parser.ArcLexerIMPORT {
			continue
		}
		vi++
		if vi >= len(shown) {
			break
		}
		if shown[vi].tt == parser.ArcLexerLPAREN {
			vi = addImportBlockNames(shown, vi+1, out) - 1
			continue
		}
		vi = addBareImportNames(shown, vi, out) - 1
	}
	return out
}

// indexedToken is the type of a token and its index into the full token slice.
type indexedToken struct {
	idx int
	tt  int
}

func defaultChannelTokens(tokens []antlr.Token) []indexedToken {
	shown := make([]indexedToken, 0, len(tokens))
	for i, t := range tokens {
		if t.GetChannel() != antlr.TokenDefaultChannel {
			continue
		}
		shown = append(shown, indexedToken{i, t.GetTokenType()})
	}
	return shown
}

// addImportBlockNames adds the module names of the parenthesized import block whose
// contents start at vi, and returns the index after its closing paren.
func addImportBlockNames(shown []indexedToken, vi int, out set.Set[int]) int {
	depth := 1
	for vi < len(shown) && depth > 0 {
		switch shown[vi].tt {
		case parser.ArcLexerLPAREN:
			depth++
		case parser.ArcLexerRPAREN:
			depth--
		case parser.ArcLexerIDENTIFIER, parser.ArcLexerAUTHORITY:
			out.Add(shown[vi].idx)
		}
		vi++
	}
	return vi
}

// addBareImportNames adds the module names of the bare import that starts at vi,
// IDENT|AUTHORITY (DOT IDENT)* (AS IDENT)?, and returns the index after it.
func addBareImportNames(shown []indexedToken, vi int, out set.Set[int]) int {
	const (
		expectHead = iota
		afterHead
		expectTail
		expectAlias
	)
	state := expectHead
	for ; vi < len(shown); vi++ {
		tt := shown[vi].tt
		switch state {
		case expectHead:
			if tt != parser.ArcLexerIDENTIFIER && tt != parser.ArcLexerAUTHORITY {
				return vi
			}
			out.Add(shown[vi].idx)
			state = afterHead
		case afterHead:
			switch tt {
			case parser.ArcLexerDOT:
				state = expectTail
			case parser.ArcLexerAS:
				state = expectAlias
			default:
				return vi
			}
		case expectTail:
			if tt != parser.ArcLexerIDENTIFIER {
				return vi
			}
			out.Add(shown[vi].idx)
			state = afterHead
		case expectAlias:
			if tt != parser.ArcLexerIDENTIFIER {
				return vi
			}
			out.Add(shown[vi].idx)
			return vi + 1
		}
	}
	return vi
}

// Placeholder is a placeholder of a format string.
type Placeholder struct {
	// Tokens holds the tokens of the expression.
	Tokens []antlr.Token
	// Literal holds the flags of the format string.
	Literal literal.StringFlags
}

// Placeholders returns each placeholder of the format strings in tokens, lexed with
// cfg. Each token holds its line, its column, and its offsets in runes in the text that
// tokens come from, so that a token of a placeholder never shares an offset with a
// token of code.
func Placeholders(tokens []antlr.Token, cfg parser.Config) []Placeholder {
	var out []Placeholder
	for _, t := range tokens {
		tt := t.GetTokenType()
		if tt != parser.ArcLexerSTR_LITERAL && tt != parser.ArcLexerSTR_LITERAL_MULTI {
			continue
		}
		lit := t.GetText()
		body, flags, ok := literal.StripQuotes(lit)
		if !ok || !flags.Format {
			continue
		}
		segs, err := literal.FmtStrSplit(body, flags)
		if err != nil {
			continue
		}
		at := newPlacer(t)
		// The body sits between the prefix with its opening quote and the closing
		// quote.
		bodyOff := len(lit) - len(body) - 1
		for _, seg := range segs {
			if seg.IsPlaceholder {
				out = append(out, Placeholder{
					Tokens:  placed(seg, at, bodyOff, cfg),
					Literal: flags,
				})
			}
		}
	}
	return out
}

// placed returns the tokens of the placeholder seg, each placed by at. The body of the
// string starts at the byte bodyOff of its token.
func placed(
	seg literal.FmtStrSegment,
	at placer,
	bodyOff int,
	cfg parser.Config,
) []antlr.Token {
	lexer := parser.NewLexer(seg.Text, cfg)
	lexer.RemoveErrorListeners()
	inner := lexer.GetAllTokens()
	// A token counts runes, and the offsets of a segment count bytes.
	runeStart := make([]int, 0, len(seg.Text)+1)
	for i := range seg.Text {
		runeStart = append(runeStart, i)
	}
	runeStart = append(runeStart, len(seg.Text))
	out := make([]antlr.Token, 0, len(inner))
	for _, t := range inner {
		if t.GetTokenType() == antlr.TokenEOF {
			continue
		}
		start := at[bodyOff+seg.Offsets[runeStart[t.GetStart()]]]
		end := at[bodyOff+seg.Offsets[runeStart[t.GetStop()+1]]]
		out = append(out, antlr.CommonTokenFactoryDEFAULT.Create(
			t.GetSource(),
			t.GetTokenType(),
			t.GetText(),
			t.GetChannel(),
			start.offset,
			end.offset-1,
			start.line,
			start.column,
		))
	}
	return out
}

// position is a place in a text: a line from 1, a column in runes from 0, and an offset
// in runes from the start of the text.
type position struct {
	line, column, offset int
}

// placer holds the position of each byte of the text of a token, and of its end.
type placer []position

func newPlacer(t antlr.Token) placer {
	text := t.GetText()
	at := make(placer, len(text)+1)
	p := position{line: t.GetLine(), column: t.GetColumn(), offset: t.GetStart()}
	for i, r := range text {
		for j := i; j < i+utf8.RuneLen(r); j++ {
			at[j] = p
		}
		p.offset++
		if r == '\n' {
			p.line, p.column = p.line+1, 0
		} else {
			p.column++
		}
	}
	at[len(text)] = p
	return at
}
