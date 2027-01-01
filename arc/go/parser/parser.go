// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:generate antlr4 -Dlanguage=Go -visitor -o . -package parser ArcLexer.g4 ArcParser.g4
//go:generate go run gen_token_literals.go

// Package parser provides parsing functionality for the Arc programming language. It
// uses ANTLR4-generated parsers to convert Arc source code into abstract syntax trees.
//
// The parser supports parsing complete programs as well as individual expressions,
// statements, and blocks for interactive use cases like REPLs or inline evaluation.
//
// Basic usage:
//
//	tree, err := parser.Parse(`
//	    func add() {x f64, y f64} f64 {
//	        return x + y
//	    }
//	`)
//	if err != nil {
//	    // handle parse error
//	}
//
// For parsing individual constructs:
//
//	expr, err := parser.ParseExpression("2 + 3 * 4")
//	stmt, err := parser.ParseStatement("x := 42")
//	block, err := parser.ParseBlock("{ x := 1\n y := 2 }")
package parser

import (
	"strings"
	"unicode/utf8"

	"github.com/antlr4-go/antlr/v4"
	"github.com/synnaxlabs/arc/analyzer/codes"
	"github.com/synnaxlabs/x/diagnostics"
	"go.lsp.dev/protocol"
)

// Config carries per-parse language settings. Adding a field threads a new setting
// through every parse and analysis path without changing call signatures.
type Config struct {
	// AllowDashedNames permits '-' inside identifiers so "sensor-1" lexes as one token,
	// as a v0.62 Core with channel name validation off did. Only the upgrade of the
	// text of such a Core sets it.
	AllowDashedNames bool
	// FreeLines reads a line end as a space, as a v0.62 Core did: an item continues on
	// the next line where it can, and items can share a line. Only the upgrade of the
	// text of such a Core sets it.
	FreeLines bool
}

// ConfigOf returns the effective config from a variadic list: the last entry, or the
// zero Config when none is given.
func ConfigOf(cfgs ...Config) Config {
	if len(cfgs) == 0 {
		return Config{}
	}
	return cfgs[len(cfgs)-1]
}

// configuredStream carries the configuration of one parse to the lexer predicate and to
// Name.Before without a package-level global.
type configuredStream struct {
	antlr.CharStream
	allowDashedNames bool
	// bodyStart is the index where the source of the caller starts, after the wrapper
	// of WrapBlock.
	bodyStart int
}

// dashJoinsIdentifier reports whether the lexer should absorb the '-' it just matched
// into the current IDENTIFIER token. Invoked from the generated IDENTIFIER predicate.
func (l *ArcLexer) dashJoinsIdentifier() bool {
	in := l.GetInputStream()
	s, ok := in.(*configuredStream)
	if !ok || !s.allowDashedNames {
		return false
	}
	return in.LA(1) != '>' && in.LA(1) != '='
}

// NewLexer constructs an ArcLexer over source configured with cfg.
func NewLexer(source string, cfg Config) *ArcLexer { return newLexer(source, cfg, 0) }

func newLexer(source string, cfg Config, bodyStart int) *ArcLexer {
	var input antlr.CharStream = antlr.NewInputStream(source)
	if cfg.AllowDashedNames || bodyStart > 0 {
		input = &configuredStream{
			CharStream:       input,
			allowDashedNames: cfg.AllowDashedNames,
			bodyStart:        bodyStart,
		}
	}
	return NewArcLexer(input)
}

// Parse parses a complete Arc program from source code.
//
// Returns an IProgramContext representing the parsed program's abstract syntax tree,
// or an error if the source contains syntax errors. The error will contain detailed
// position information for all syntax errors encountered. When the source reads line by
// line and has errors only in its lines, such as two statements on one line, it returns
// the tree too. The other parse functions do the same.
//
// Example:
//
//	tree, err := parser.Parse(`
//	    func double() {x f64} f64 {
//	        return x * 2
//	    }
//	`)
func Parse(source string, cfgs ...Config) (IProgramContext, *diagnostics.Diagnostics) {
	return parseWithContext(source, ConfigOf(cfgs...), nil, 0, (*ArcParser).Program)
}

// ParseExpression parses a single Arc expression.
//
// This is useful for evaluating expressions in isolation, such as in a REPL
// or configuration file. The expression is parsed with the same precedence
// and associativity rules as expressions within a program.
//
// Example:
//
//	expr, err := parser.ParseExpression("(2 + 3) * 4")
func ParseExpression(
	source string,
	cfgs ...Config,
) (IExpressionContext, *diagnostics.Diagnostics) {
	return parseWithContext(source, ConfigOf(cfgs...), nil, 0, (*ArcParser).Expression)
}

// Position maps the index of a rune in a source to its 1-based line and its column in
// an enclosing source.
type Position func(index int) (line, column int)

// ParseExpressionAt parses an Arc expression that sits inside an enclosing source. Its
// tokens and diagnostics carry the positions that position gives.
func ParseExpressionAt(
	source string,
	position Position,
	cfgs ...Config,
) (IExpressionContext, *diagnostics.Diagnostics) {
	return parseWithContext(
		source,
		ConfigOf(cfgs...),
		position,
		0,
		(*ArcParser).Expression,
	)
}

// ParseStatement parses a single Arc statement.
//
// Useful for line-by-line parsing in interactive environments. Some statements (like
// function declarations) are only valid at the top level of a program and fail when
// parsed as standalone statements.
//
// Example:
//
//	stmt, err := parser.ParseStatement("total := total + 1")
func ParseStatement(
	source string,
	cfgs ...Config,
) (IStatementContext, *diagnostics.Diagnostics) {
	return parseWithContext(source, ConfigOf(cfgs...), nil, 0, (*ArcParser).Statement)
}

// ParseBlock parses an Arc block (sequence of statements enclosed in braces).
//
// Example:
//
//	block, err := parser.ParseBlock(`{
//	    x := 10
//	    y := x * 2
//	}`)
func ParseBlock(
	source string,
	cfgs ...Config,
) (IBlockContext, *diagnostics.Diagnostics) {
	return parseWithContext(source, ConfigOf(cfgs...), nil, 0, (*ArcParser).Block)
}

// ParseBody parses body, the statements of a block with no braces, as ParseBlock parses
// WrapBlock(body). Positions are those in WrapBlock(body). Name.Before of a name in the
// result reads only body. Each diagnostic speaks of body: an error at the closing brace
// that WrapBlock adds says that the expression ends, right after the last token of
// body.
func ParseBody(body string, cfgs ...Config) (IBlockContext, *diagnostics.Diagnostics) {
	return parseWithContext(
		WrapBlock(body),
		ConfigOf(cfgs...),
		nil,
		len(blockOpen),
		(*ArcParser).Block,
	)
}

// blockOpen is the text that WrapBlock puts before a body.
const blockOpen = "{"

// WrapBlock returns body, the statements of a block with no braces, as a block that
// ParseBlock parses. The closing brace goes on a line of its own, so a comment on the
// last line of body does not hide it. UnwrapPosition and UnwrapDiagnostics map
// positions in the result back to body.
func WrapBlock(body string) string { return blockOpen + body + "\n}" }

// UnwrapPosition moves pos, a position in WrapBlock(body), to its place in body. A
// position on the line of the closing brace, which is past the end of body, moves to
// the end of body.
func UnwrapPosition(pos protocol.Position, body string) protocol.Position {
	return unwrapPosition(pos, endOf(body))
}

// UnwrapDiagnostics moves each position in diags, from a parse or an analysis of
// WrapBlock(body), to its place in body as UnwrapPosition does. It changes diags in
// place and returns it.
func UnwrapDiagnostics(
	diags *diagnostics.Diagnostics,
	body string,
) *diagnostics.Diagnostics {
	end := endOf(body)
	for i := range *diags {
		d := &(*diags)[i]
		d.Range = unwrapRange(d.Range, end)
		for j := range d.Notes {
			d.Notes[j].Location.Range = unwrapRange(d.Notes[j].Location.Range, end)
		}
		for _, fix := range d.Fixes {
			for k := range fix.Edits {
				fix.Edits[k].Range = unwrapRange(fix.Edits[k].Range, end)
			}
		}
	}
	return diags
}

func endOf(body string) protocol.Position {
	return protocol.Position{
		Line: uint32(strings.Count(body, "\n")),
		Character: uint32(
			utf8.RuneCountInString(body[strings.LastIndexByte(body, '\n')+1:]),
		),
	}
}

func unwrapPosition(pos, end protocol.Position) protocol.Position {
	if pos.Line > end.Line {
		return end
	}
	if pos.Line == 0 && pos.Character > 0 {
		pos.Character--
	}
	return pos
}

func unwrapRange(r protocol.Range, end protocol.Position) protocol.Range {
	return protocol.Range{
		Start: unwrapPosition(r.Start, end),
		End:   unwrapPosition(r.End, end),
	}
}

// parseWithContext parses source with parseFn and checks its lines, unless cfg reads a
// line end as a space. When a syntax error comes from a reserved word that source uses
// as a name, it returns only the errors for such words.
func parseWithContext[T antlr.Tree](
	source string,
	cfg Config,
	position Position,
	bodyStart int,
	parseFn func(*ArcParser) T,
) (T, *diagnostics.Diagnostics) {
	result, f, diag := parseSource(source, cfg, position, bodyStart, parseFn)
	if len(f.tokens) > 0 && !cfg.FreeLines {
		var found []violation
		if diag == nil {
			found = checkLayout(
				result, []rune(source), f.tokens, position != nil, bodyStart > 0,
			)
		}
		if (diag != nil || len(found) > 0) && hasLineEnd(f.tokens) {
			found = joined(found, checkFree(source, cfg, position, bodyStart, parseFn))
		}
		if len(found) > 0 {
			return result, layoutDiagnostics(found, []rune(source), position)
		}
	}
	if diag == nil || f.token == nil {
		return result, diag
	}
	at := position
	if position != nil {
		// The text that reservedNames parses can be longer than source.
		end := utf8.RuneCountInString(source)
		at = func(index int) (int, int) { return position(min(index, end)) }
	}
	names := reservedNames(source, f, func(source string) (bool, failure) {
		_, f, diag := parseSource(source, cfg, at, bodyStart, parseFn)
		return diag == nil, f
	})
	if len(names) > 0 {
		return result, &names
	}
	return result, diag
}

// checkFree returns each break of a layout rule in source, read with free lines. A line
// that starts with '-' or '[' can be meant to continue the line above, and the edits of
// its violation join the two. It returns nil for a source that does not parse so.
func checkFree[T antlr.Tree](
	source string,
	cfg Config,
	position Position,
	bodyStart int,
	parseFn func(*ArcParser) T,
) []violation {
	cfg.FreeLines = true
	tree, f, diag := parseSource(source, cfg, position, bodyStart, parseFn)
	if diag != nil {
		return nil
	}
	return checkLayout(tree, []rune(source), f.tokens, position != nil, bodyStart > 0)
}

// parseSource sets up the lexer, the parser, and the error listener, and then invokes
// parseFn to generate the parse tree node. It also returns the place of the first
// syntax error. The failure has the tokens of source with no error too, and none when
// source does not reach the parse.
func parseSource[T any](
	source string,
	cfg Config,
	position Position,
	bodyStart int,
	parseFn func(*ArcParser) T,
) (T, failure, *diagnostics.Diagnostics) {
	var zeroT T
	diag := &diagnostics.Diagnostics{}
	if len(source) > maxSourceSize {
		diag.Add(sizeDiagnostic(source))
		return zeroT, failure{}, diag
	}
	var (
		lexer              = newLexer(source, cfg, bodyStart)
		tokens antlr.Lexer = lexer
		errLis             = &errorListener{Diagnostics: diag, body: bodyStart > 0}
		lexLis             = errLis
	)
	if position != nil {
		tokens = &positionedTokens{ArcLexer: lexer, position: position}
		lexLis = &errorListener{
			Diagnostics: diag,
			position:    lexerPosition([]rune(source), position),
		}
	}
	lexer.RemoveErrorListeners()
	lexer.AddErrorListener(lexLis)
	stream := antlr.NewCommonTokenStream(tokens, 0)
	stream.Fill()
	if exceeded := checkNesting(stream); exceeded != nil {
		return zeroT, failure{}, &diagnostics.Diagnostics{exceeded.diagnostic()}
	}
	all := stream.GetAllTokens()
	if gaps := append(parenGaps(all), braceGaps(all)...); len(gaps) > 0 {
		return zeroT, failure{}, &gaps
	}
	markCallParens(stream.GetAllTokens())
	MarkStructBraces(stream.GetAllTokens())
	if !cfg.FreeLines {
		markLineEnds(stream.GetAllTokens())
	}
	limit := &depthLimit{}
	result, exceeded, ok := parseFast(stream, limit, parseFn)
	if !ok {
		stream.Seek(0)
		result, exceeded = parseExact(stream, limit, errLis, parseFn)
	}
	if exceeded != nil {
		return zeroT, failure{}, &diagnostics.Diagnostics{exceeded.diagnostic()}
	}
	if diag.Ok() {
		checkEnd(stream, errLis)
	}
	if !diag.Ok() {
		return zeroT, failure{token: errLis.first, tokens: stream.GetAllTokens()}, diag
	}
	return result, failure{tokens: stream.GetAllTokens()}, nil
}

// checkEnd reports a syntax error to errLis when a parse of stream stopped before EOF.
// Only the program rule ends at EOF, so the parse of any other rule can stop early.
func checkEnd(stream *antlr.CommonTokenStream, errLis *errorListener) {
	next := stream.LT(1)
	if next.GetTokenType() == antlr.TokenEOF {
		return
	}
	expected := " expecting <EOF>"
	if errLis.body {
		// Only the brace that WrapBlock adds may end a body, so the brace that ended it
		// is the error, not what follows.
		next, expected = stream.LT(-1), ""
	}
	errLis.SyntaxError(
		nil,
		next,
		next.GetLine(),
		next.GetColumn(),
		"extraneous input '"+next.GetText()+"'"+expected,
		nil,
	)
}

// parseExact parses stream with SLL prediction. SLL prediction is much faster than LL,
// and when it reports no syntax error it returns the tree LL would. Only source that
// fails SLL is parsed again with LL, which reports its syntax errors to errLis.
func parseExact[T any](
	stream *antlr.CommonTokenStream,
	limit *depthLimit,
	errLis *errorListener,
	parseFn func(*ArcParser) T,
) (T, *depthExceeded) {
	var (
		parser = NewArcParser(stream)
		sllErr = &syntaxErrorFlag{}
	)
	parser.RemoveErrorListeners()
	parser.AddParseListener(limit)
	parser.AddErrorListener(sllErr)
	parser.GetInterpreter().SetPredictionMode(antlr.PredictionModeSLL)
	result, exceeded := parseWithinLimit(parser, limit, parseFn)
	if exceeded == nil && sllErr.reported {
		stream.Seek(0)
		errLis.reach = &reachStream{CommonTokenStream: stream}
		parser.SetTokenStream(errLis.reach)
		parser.RemoveErrorListeners()
		parser.AddErrorListener(errLis)
		parser.GetInterpreter().SetPredictionMode(antlr.PredictionModeLL)
		result, exceeded = parseWithinLimit(parser, limit, parseFn)
	}
	return result, exceeded
}

// reachStream records how far the newest prediction reads.
type reachStream struct {
	*antlr.CommonTokenStream
	// farthest is the index of the last token that the prediction reads.
	farthest int
}

// Mark starts a prediction.
func (s *reachStream) Mark() int {
	s.farthest = s.Index()
	return s.CommonTokenStream.Mark()
}

func (s *reachStream) Consume() {
	s.CommonTokenStream.Consume()
	s.farthest = max(s.farthest, s.Index())
}

// parseWithinLimit runs parseFn, returning the depth limit's panic as exceeded.
func parseWithinLimit[T any](
	parser *ArcParser,
	limit *depthLimit,
	parseFn func(*ArcParser) T,
) (result T, exceeded *depthExceeded) {
	defer func() {
		if r := recover(); r != nil {
			d, ok := r.(depthExceeded)
			if !ok {
				panic(r)
			}
			exceeded = &d
		}
	}()
	limit.depth = 0
	return parseFn(parser), nil
}

// syntaxErrorFlag records whether a parse reported a syntax error.
type syntaxErrorFlag struct {
	*antlr.DefaultErrorListener
	reported bool
}

func (f *syntaxErrorFlag) SyntaxError(
	antlr.Recognizer,
	any,
	int,
	int,
	string,
	antlr.RecognitionException,
) {
	f.reported = true
}

// errorListener collects syntax errors encountered during parsing.
// It implements antlr.ErrorListener to capture all parse errors with
// position information.
type errorListener struct {
	*antlr.DefaultErrorListener
	*diagnostics.Diagnostics
	// position, when set, maps a line and column the lexer counts to the enclosing
	// source.
	position func(line, column int) (int, int)
	// first is the token of the first syntax error, nil when there is none.
	first antlr.Token
	// reach is the stream of the parse, nil when no parser reads it.
	reach *reachStream
	// body is true for a source that WrapBlock wraps.
	body bool
	// ended is true once an error says that the body ends.
	ended bool
}

// positionedTokens gives each token the position of its first rune in an enclosing
// source.
type positionedTokens struct {
	*ArcLexer
	position Position
}

func (p *positionedTokens) NextToken() antlr.Token {
	t := p.ArcLexer.NextToken()
	line, column := p.position(t.GetStart())
	return antlr.CommonTokenFactoryDEFAULT.Create(
		t.GetSource(),
		t.GetTokenType(),
		"",
		t.GetChannel(),
		t.GetStart(),
		t.GetStop(),
		line,
		column,
	)
}

// lexerPosition converts the line and column the lexer counts in source to the
// position in the enclosing source.
func lexerPosition(source []rune, position Position) func(line, column int) (int, int) {
	return func(line, column int) (int, int) {
		index := 0
		for l := 1; l < line && index < len(source); index++ {
			if source[index] == '\n' {
				l++
			}
		}
		return position(index + column)
	}
}

// SyntaxError is called by ANTLR when a syntax error is encountered.
// It records the error along with its position in the source code.
func (e *errorListener) SyntaxError(
	recognizer antlr.Recognizer,
	offending any,
	line,
	column int,
	msg string,
	cause antlr.RecognitionException,
) {
	if e.position != nil {
		line, column = e.position(line, column)
	}
	var (
		at, isToken = offending.(antlr.Token)
		hint        = e.pathHint(recognizer, offending)
	)
	// A prediction with full context reports its first token, not the token that no
	// alternative accepts.
	if _, ok := cause.(*antlr.NoViableAltException); ok && isToken && e.reach != nil {
		at = e.reach.Get(e.reach.farthest)
	}
	if hint == "" && isToken && e.Empty() {
		e.first = at
	}
	d := codes.Syntax.Atf(nil, "%s", trimExpected(msg)).WithRange(
		protocol.Position{Line: uint32(line - 1), Character: uint32(column)},
		protocol.Position{Line: uint32(line - 1), Character: uint32(column + 1)},
	)
	if last := e.lastOfBody(at); last != nil {
		// Recovery from the first error at the end reports more of them.
		if e.ended {
			return
		}
		e.ended = true
		d = endError(msg, at, last)
	}
	if hint != "" {
		d = d.WithNote(hint)
	}
	e.Add(d)
}

// lastOfBody returns the last token of the body when t comes after the body: the brace
// that WrapBlock adds, or the end of the source. Otherwise it returns nil.
func (e *errorListener) lastOfBody(t antlr.Token) antlr.Token {
	if !e.body || t == nil || e.reach == nil {
		return nil
	}
	source := failure{tokens: e.reach.GetAllTokens()}
	end := source.tokens[len(source.tokens)-1]
	brace := source.neighbor(end, -1)
	if t != end && t != brace {
		return nil
	}
	return source.neighbor(brace, -1)
}

// endError returns the error for a body that ends after last, where ANTLR reports msg
// at the token at.
func endError(msg string, at, last antlr.Token) diagnostics.Diagnostic {
	text := last.GetText()
	problem := "the expression ends"
	if missing, _, ok := strings.Cut(msg, " at "); ok &&
		strings.HasPrefix(missing, "missing ") {
		problem = missing
	} else if at.GetTokenType() == antlr.TokenEOF {
		// The brace that WrapBlock adds closed a block of the body.
		problem = "missing '}'"
	}
	end := protocol.Position{
		Line: uint32(last.GetLine() - 1), Character: uint32(last.GetColumn()),
	}
	if lines := strings.Count(text, "\n"); lines > 0 {
		end.Line += uint32(lines)
		end.Character = 0
	}
	end.Character += uint32(
		utf8.RuneCountInString(text[strings.LastIndexByte(text, '\n')+1:]),
	)
	return codes.Syntax.Atf(nil, "%s after '%s'", problem, text).WithRange(end, end)
}

// maxExpected is the most expected tokens that a syntax error lists.
const maxExpected = 3

// trimExpected removes the set of expected tokens from an ANTLR message when it has
// more than maxExpected. Such a set names most of the grammar and hides the problem.
func trimExpected(msg string) string {
	at := strings.LastIndex(msg, " expecting {")
	if at < 0 || strings.Count(msg[at:], ", ") < maxExpected {
		return msg
	}
	return msg[:at]
}

// pathHint returns the hint to quote the dotted name around the offending token when
// Arc does not lex one of its segments as an identifier, such as a folder named a
// keyword.
func (e *errorListener) pathHint(recognizer antlr.Recognizer, offending any) string {
	p, isParser := recognizer.(antlr.Parser)
	t, isToken := offending.(antlr.Token)
	if !isParser || !isToken {
		return ""
	}
	stream := p.GetTokenStream()
	first, last := t.GetTokenIndex(), t.GetTokenIndex()
	for first > 0 && continuesPath(stream.Get(first-1), stream.Get(first)) {
		first--
	}
	for last+1 < stream.Size() && continuesPath(stream.Get(last), stream.Get(last+1)) {
		last++
	}
	var name strings.Builder
	for i := first; i <= last; i++ {
		name.WriteString(stream.Get(i).GetText())
	}
	path := strings.Trim(name.String(), ".")
	if !strings.Contains(path, ".") {
		return ""
	}
	if ChannelText(path, func(string) bool { return false }) == path {
		return ""
	}
	return QuoteHint(path)
}

// continuesPath reports whether next continues a dotted name at prev: a word and a dot
// in turn, with no space between them.
func continuesPath(prev, next antlr.Token) bool {
	if prev.GetStop()+1 != next.GetStart() {
		return false
	}
	return (prev.GetText() == "." && isWord(next.GetText())) ||
		(isWord(prev.GetText()) && next.GetText() == ".")
}

// isWord reports whether text has the form of an identifier, as a keyword does.
func isWord(text string) bool {
	for i, r := range text {
		letter := r == '_' || ('a' <= r && r <= 'z') || ('A' <= r && r <= 'Z')
		if !letter && (i == 0 || r < '0' || r > '9') {
			return false
		}
	}
	return text != ""
}

// TokensAdjacent returns true if two tokens are adjacent with no whitespace between
// them. This is used by the numericLiteral grammar rule to determine if an IDENTIFIER
// immediately follows a numeric literal (making it a unit suffix like "300ms") versus
// being separated by whitespace (making them separate tokens).
//
// The check uses character positions: if prev token ends at position X, and next token
// starts at position X+1, they are adjacent.
func (p *ArcParser) TokensAdjacent(prev, next antlr.Token) bool {
	if prev == nil || next == nil {
		return false
	}
	// GetStop() returns the last character index of the token (inclusive)
	// GetStart() returns the first character index of the token
	// Adjacent means next starts exactly where prev ends + 1
	return prev.GetStop()+1 == next.GetStart()
}

// CalleeTouchesParen reports whether the upcoming name, bare or dotted, is followed by
// '(' with no whitespace between them. A flow node instantiates a function only in that
// case; `name (x)` is a bare name and a separate parenthesized item.
func (p *ArcParser) CalleeTouchesParen() bool {
	stream := p.GetTokenStream()
	nameIndex := 1
	if dot := stream.LT(2); dot != nil && dot.GetTokenType() == ArcLexerDOT {
		nameIndex = 3
	}
	paren := stream.LT(nameIndex + 1)
	if paren == nil || !p.TokensAdjacent(stream.LT(nameIndex), paren) {
		return false
	}
	return paren.GetTokenType() == ArcLexerLPAREN ||
		paren.GetTokenType() == ArcParserCALL_LPAREN
}

// parenGaps returns an error for each '(' that has a gap after the name before it.
func parenGaps(tokens []antlr.Token) diagnostics.Diagnostics {
	var (
		gaps    diagnostics.Diagnostics
		visible []antlr.Token
	)
	for _, t := range tokens {
		if t.GetChannel() == antlr.TokenDefaultChannel {
			visible = append(visible, t)
		}
	}
	for i := 1; i+1 < len(visible); i++ {
		name, paren := visible[i-1], visible[i]
		before := antlr.TokenInvalidType
		if i >= 2 {
			before = visible[i-2].GetTokenType()
		}
		isName := name.GetTokenType() == ArcLexerIDENTIFIER ||
			(name.GetTokenType() == ArcLexerFOR && before == ArcLexerDOT)
		if paren.GetTokenType() != ArcLexerLPAREN || !isName ||
			name.GetStop()+1 == paren.GetStart() {
			continue
		}
		body := before == ArcLexerSTAGE || before == ArcLexerSEQUENCE
		// The analyzer reports an empty list of a stage or sequence with its own fix.
		if body && visible[i+1].GetTokenType() == ArcLexerRPAREN {
			continue
		}
		if !body && before != ArcLexerFUNC && name.GetLine() != paren.GetLine() {
			continue
		}
		gaps = append(gaps, gapError(codes.ParenSpacing, name, paren))
	}
	return gaps
}

// gapError returns the error of kind for the gap between name and the bracket open.
func gapError(kind diagnostics.Kind, name, open antlr.Token) diagnostics.Diagnostic {
	gap := protocol.Range{
		Start: protocol.Position{
			Line: uint32(name.GetLine() - 1),
			Character: uint32(
				name.GetColumn() + utf8.RuneCountInString(name.GetText()),
			),
		},
		End: protocol.Position{
			Line:      uint32(open.GetLine() - 1),
			Character: uint32(open.GetColumn()),
		},
	}
	d := kind.At(nil).WithRange(gap.Start, gap.End)
	text := name.GetInputStream().GetText(name.GetStop()+1, open.GetStart()-1)
	if strings.TrimSpace(text) == "" {
		d = d.WithEdits(
			"Remove the space before `"+open.GetText()+"`",
			protocol.TextEdit{Range: gap},
		)
	}
	return d
}

// braceGaps returns an error for each struct value with a gap before its '{'.
func braceGaps(tokens []antlr.Token) diagnostics.Diagnostics {
	var gaps diagnostics.Diagnostics
	structBraces(tokens, func(name antlr.Token, brace int) {
		if name.GetStop()+1 != tokens[brace].GetStart() {
			gaps = append(gaps, gapError(codes.BraceSpacing, name, tokens[brace]))
		}
	})
	return gaps
}

// markCallParens gives the type CALL_LPAREN to each '(' that touches its operand.
func markCallParens(tokens []antlr.Token) {
	var back [2]int
	var prev antlr.Token
	for i, t := range tokens {
		if t.GetChannel() != antlr.TokenDefaultChannel {
			continue
		}
		if t.GetTokenType() == ArcLexerLPAREN && prev != nil &&
			prev.GetStop()+1 == t.GetStart() && endsOperand(back) {
			marked := antlr.CommonTokenFactoryDEFAULT.Create(
				t.GetSource(),
				ArcParserCALL_LPAREN,
				"",
				t.GetChannel(),
				t.GetStart(),
				t.GetStop(),
				t.GetLine(),
				t.GetColumn(),
			)
			marked.SetTokenIndex(t.GetTokenIndex())
			tokens[i] = marked
		}
		back, prev = [2]int{back[1], t.GetTokenType()}, t
	}
}

// endsOperand reports whether a call can follow the last of the two types in back.
func endsOperand(back [2]int) bool {
	switch back[1] {
	case ArcLexerIDENTIFIER:
		return back[0] != ArcLexerFUNC && back[0] != ArcLexerSTAGE &&
			back[0] != ArcLexerSEQUENCE
	case ArcLexerFOR:
		return back[0] == ArcLexerDOT
	case ArcLexerRPAREN, ArcLexerRBRACKET, ArcLexerINTEGER_LITERAL,
		ArcLexerFLOAT_LITERAL, ArcLexerSTR_LITERAL, ArcLexerSTR_LITERAL_MULTI,
		ArcLexerCHANNEL_PATH, ArcLexerTRUE, ArcLexerFALSE:
		return true
	}
	return false
}

// MarkStructBraces gives the '{' of each struct value in tokens the type STRUCT_LBRACE.
func MarkStructBraces(tokens []antlr.Token) {
	structBraces(tokens, func(_ antlr.Token, i int) {
		brace := tokens[i]
		marked := antlr.CommonTokenFactoryDEFAULT.Create(
			brace.GetSource(),
			ArcParserSTRUCT_LBRACE,
			"",
			brace.GetChannel(),
			brace.GetStart(),
			brace.GetStop(),
			brace.GetLine(),
			brace.GetColumn(),
		)
		marked.SetTokenIndex(brace.GetTokenIndex())
		tokens[i] = marked
	})
}

// structBraces gives visit the name and the index of the '{' of each struct value.
func structBraces(tokens []antlr.Token, visit func(name antlr.Token, brace int)) {
	visible := make([]int, 0, len(tokens))
	for i, t := range tokens {
		if t.GetChannel() == antlr.TokenDefaultChannel {
			visible = append(visible, i)
		}
	}
	isType := func(i, tokenType int) bool {
		return i >= 0 && i < len(visible) &&
			tokens[visible[i]].GetTokenType() == tokenType
	}
	for i := range visible {
		forHead := isType(i-2, ArcLexerFOR) ||
			(isType(i-2, ArcLexerCOMMA) && isType(i-4, ArcLexerFOR))
		declares := (isType(i, ArcLexerDECLARE) && !forHead) ||
			isType(i, ArcLexerSTATE_DECLARE)
		argument := isType(i, ArcLexerLPAREN) || isType(i, ArcParserCALL_LPAREN) ||
			isType(i, ArcLexerCOMMA) || isType(i, ArcLexerASSIGN)
		returns := isType(i, ArcLexerRETURN)
		if (!declares && !argument && !returns) || !isType(i+1, ArcLexerIDENTIFIER) {
			continue
		}
		name := i + 1
		for isType(name+1, ArcLexerDOT) && isType(name+2, ArcLexerIDENTIFIER) {
			name += 2
		}
		brace := tokens[visible[min(name+1, len(visible)-1)]]
		if !isType(name+1, ArcLexerLBRACE) ||
			brace.GetLine() != tokens[visible[name]].GetLine() {
			continue
		}
		visit(tokens[visible[name]], visible[name+1])
	}
}

// FmtSegment is one piece of a format string: literal text, or a placeholder.
type FmtSegment struct {
	// Text is the literal text with its escapes applied, or the placeholder's source.
	Text string
	// Spec is the placeholder's format spec, or empty.
	Spec string
	// Expr is the placeholder's parsed expression, or nil for literal text.
	Expr IExpressionContext
}

// FmtStrings maps each analyzed format string token to its segments, in order.
type FmtStrings map[antlr.TerminalNode][]FmtSegment
