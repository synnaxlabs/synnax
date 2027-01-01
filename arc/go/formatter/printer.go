// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package formatter

import (
	"fmt"
	"slices"
	"strings"

	"github.com/antlr4-go/antlr/v4"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/x/set"
)

type braceContext int

const (
	braceContextBlock braceContext = iota
	braceContextTriggerList
	braceContextFuncBody
	braceContextStageBody
	braceContextSequenceBody
	braceContextStructDecl
	braceContextStructValue
)

type parenContext int

const (
	parenContextDefault parenContext = iota
	parenContextInputList
	parenContextInputValues
	parenContextMultiOutput
	parenContextAuthority
	parenContextImport
)

type printer struct {
	output            strings.Builder
	indentLevel       int
	linePos           int
	lastTokenType     int
	prevToken         antlr.Token
	needsSpace        bool
	atLineStart       bool
	prevLine          int
	lastWasUnaryMinus bool
	indentCache       []string
	delimiterStack    []int
	braceContextStack []braceContext
	parenContextStack []parenContext
	lastClosedBrace   braceContext
	lastClosedParen   parenContext
	inlineTriggerList bool
	// inForHeader is true between a `for` keyword and the `{` that opens its
	// body. While set, commas are part of the for-clause (`for i, x := data`)
	// and must not trigger line breaks.
	inForHeader bool
	// inFuncHeader is true between a `func` keyword and the `{` of its body.
	inFuncHeader bool
	// reactiveBodyMultiline is a stack tracking, for each currently-open stage
	// or stageless sequence body, whether the opener emitted a newline and
	// incremented indent (true) or emitted `{}` as a truly-empty body (false).
	// The closer uses this to decide whether to de-indent. Pushed in
	// handleOpenBrace, popped in handleCloseBrace.
	reactiveBodyMultiline []bool
	multilineParens       set.Set[int] // tracks which paren depth levels are multiline
	// hanging holds the depth in delimiterStack of each bracket whose value goes on
	// over the end of a line, so that its next lines have one more indent.
	hanging set.Set[int]
	// importCollapseDepths tracks import paren depths whose LPAREN/RPAREN are
	// suppressed because the block has exactly one item and is rendered bare.
	importCollapseDepths   set.Set[int]
	allComments            []antlr.Token
	pendingTrailingComment string
	pendingBreak           bool
	// structValues holds the start of the brace that opens each struct value.
	structValues set.Set[int]
	// inlineStructValues holds, for each open struct value, if it is on one line.
	inlineStructValues []bool
	// inlineStructDecl holds if the open struct declaration is on one line.
	inlineStructDecl bool
}

const maxCachedIndentLevel = 16

func newPrinter() *printer {
	cache := make([]string, maxCachedIndentLevel)
	for i := range maxCachedIndentLevel {
		cache[i] = strings.Repeat(" ", i*indentWidth)
	}
	return &printer{
		atLineStart:          true,
		indentCache:          cache,
		multilineParens:      make(set.Set[int]),
		hanging:              make(set.Set[int]),
		importCollapseDepths: make(set.Set[int]),
		structValues:         make(set.Set[int]),
	}
}

// markStructValues records the brace that opens each struct value in tokens.
func (p *printer) markStructValues(tokens []antlr.Token) {
	marked := slices.Clone(tokens)
	parser.MarkStructBraces(marked)
	for _, tok := range marked {
		if tok.GetTokenType() == parser.ArcParserSTRUCT_LBRACE {
			p.structValues.Add(tok.GetStart())
		}
	}
}

// inStructValue reports whether the innermost open delimiter is of a struct value.
func (p *printer) inStructValue() bool {
	return p.innermostBrace() == braceContextStructValue
}

// inInlineStructValue reports whether the innermost struct value is on one line.
func (p *printer) inInlineStructValue() bool {
	return p.inStructValue() && p.inlineStructValues[len(p.inlineStructValues)-1]
}

// innermostBrace returns the context of the brace that is the innermost delimiter.
func (p *printer) innermostBrace() braceContext {
	if len(p.delimiterStack) == 0 || len(p.braceContextStack) == 0 ||
		p.delimiterStack[len(p.delimiterStack)-1] != parser.ArcLexerLBRACE {
		return braceContextBlock
	}
	return p.braceContextStack[len(p.braceContextStack)-1]
}

// structValueFits reports whether the struct value that opens at idx stays on one line.
func (p *printer) structValueFits(idx int, tokens []antlr.Token) bool {
	end := p.blockEndIdx(idx, tokens)
	if end == -1 || tokens[end].GetLine() != tokens[idx].GetLine() ||
		p.hasCommentsInBlock(idx, tokens) {
		return false
	}
	length := p.linePos
	for _, tok := range tokens[idx : end+1] {
		switch tok.GetTokenType() {
		case parser.ArcLexerCOMMA:
			length += 2
		case parser.ArcLexerASSIGN:
			length += 3
		default:
			length += len(tok.GetText())
		}
	}
	return length <= maxLineLength
}

// structDeclFits reports whether the declaration that opens at idx stays on one line.
func (p *printer) structDeclFits(idx int, tokens []antlr.Token) bool {
	end := p.blockEndIdx(idx, tokens)
	if end == -1 || tokens[end].GetLine() != tokens[idx].GetLine() ||
		p.hasCommentsInBlock(idx, tokens) {
		return false
	}
	length := p.linePos + len(" {}")
	for i := idx + 1; i < end; i++ {
		isComma := tokens[i].GetTokenType() == parser.ArcLexerCOMMA
		if isComma && i == end-1 {
			continue
		}
		if !isComma && i > idx+1 {
			length++
		}
		length += len(tokens[i].GetText())
	}
	return length <= maxLineLength
}

// inStructDecl reports whether the innermost open delimiter is of a struct declaration.
func (p *printer) inStructDecl() bool {
	return p.innermostBrace() == braceContextStructDecl
}

func (p *printer) print(tokens []antlr.Token) string {
	visibleTokens, comments := p.separateTokens(tokens)
	visibleTokens = dropEmptyImports(visibleTokens)
	p.allComments = comments
	commentAttacher := newCommentAttacher(visibleTokens, comments)
	visibleTokens = reorderAuthorityEntries(visibleTokens)

	for i, tok := range visibleTokens {
		if tok.GetTokenType() == antlr.TokenEOF {
			p.flushPendingLineEnd()
			p.emitTrailingComments(commentAttacher)
			continue
		}

		p.flushPendingLineEnd()
		p.emitToken(tok, i, visibleTokens, commentAttacher)
		if p.shouldAddTrailingComma(tok, i, visibleTokens) {
			p.emitChar(",")
		}
		if trailing := commentAttacher.getTrailingComment(tok); trailing != nil {
			p.pendingTrailingComment = " " + strings.TrimSpace(trailing.GetText())
			p.prevLine = lastLine(trailing)
		}
		p.prevToken = tok
	}

	p.flushPendingLineEnd()
	// Flush any comments that were never attached to a visible token. This
	// covers the comment-only-file case, where the loop above never runs
	// because visibleTokens is empty.
	p.emitTrailingComments(commentAttacher)

	out := strings.TrimRight(p.output.String(), " \t\n")
	if out == "" {
		return ""
	}
	return out + "\n"
}

func isLastTokenOnLine(tok antlr.Token, idx int, tokens []antlr.Token) bool {
	if idx+1 >= len(tokens) {
		return true
	}
	nextTok := tokens[idx+1]
	if nextTok.GetTokenType() == antlr.TokenEOF {
		return true
	}
	return nextTok.GetLine() != lastLine(tok)
}

func (p *printer) separateTokens(
	tokens []antlr.Token,
) (visible, comments []antlr.Token) {
	for _, tok := range tokens {
		switch tok.GetTokenType() {
		case parser.ArcLexerSINGLE_LINE_COMMENT, parser.ArcLexerMULTI_LINE_COMMENT:
			comments = append(comments, tok)
		case parser.ArcLexerWS:
			continue
		default:
			visible = append(visible, tok)
		}
	}
	return visible, comments
}

func (p *printer) emitLeadingCommentsPreFetched(comments []antlr.Token) {
	for _, comment := range comments {
		p.writeIndent()
		p.output.WriteString(strings.TrimSpace(comment.GetText()))
		p.writeNewline()
	}
}

func (p *printer) flushPendingTrailingComment() {
	if p.pendingTrailingComment != "" {
		p.output.WriteString(p.pendingTrailingComment)
		p.pendingTrailingComment = ""
	}
}

func (p *printer) flushPendingLineEnd() {
	p.flushPendingTrailingComment()
	if p.pendingBreak {
		p.writeNewline()
		p.pendingBreak = false
	}
}

func (p *printer) shouldAddTrailingComma(
	tok antlr.Token,
	idx int,
	tokens []antlr.Token,
) bool {
	tokType := tok.GetTokenType()
	if tokType == parser.ArcLexerCOMMA || tokType == parser.ArcLexerLBRACE ||
		tokType == parser.ArcLexerLPAREN {
		return false
	}
	if idx+1 >= len(tokens) {
		return false
	}
	nextType := tokens[idx+1].GetTokenType()

	if nextType == parser.ArcLexerRBRACE && p.inTriggerListContext() &&
		!p.inlineTriggerList {
		return true
	}
	if nextType == parser.ArcLexerRBRACE && p.inStructValue() &&
		!p.inInlineStructValue() {
		return true
	}
	if nextType == parser.ArcLexerRBRACE && p.inStructDecl() && !p.inlineStructDecl {
		return true
	}

	if nextType == parser.ArcLexerRPAREN {
		depth := len(p.parenContextStack)
		if p.multilineParens.Contains(depth) && len(p.parenContextStack) > 0 {
			ctx := p.parenContextStack[len(p.parenContextStack)-1]
			if ctx == parenContextInputList || ctx == parenContextMultiOutput {
				return true
			}
		}
	}

	return false
}

func (p *printer) hasCommentsInBlock(idx int, tokens []antlr.Token) bool {
	endIdx := p.blockEndIdx(idx, tokens)
	if endIdx == -1 {
		return false
	}
	openStop := tokens[idx].GetStop()
	closeStart := tokens[endIdx].GetStart()
	for _, c := range p.allComments {
		cStart := c.GetStart()
		if cStart > openStop && cStart < closeStart {
			return true
		}
	}
	return false
}

func (p *printer) blockEndIdx(idx int, tokens []antlr.Token) int {
	open, closing := parser.ArcLexerLBRACE, parser.ArcLexerRBRACE
	if tokens[idx].GetTokenType() == parser.ArcLexerLPAREN {
		open, closing = parser.ArcLexerLPAREN, parser.ArcLexerRPAREN
	}
	depth := 1
	for i := idx + 1; i < len(tokens); i++ {
		switch tokens[i].GetTokenType() {
		case open:
			depth++
		case closing:
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

func (p *printer) emitTrailingComments(ca *commentAttacher) {
	trailing := ca.getRemainingComments()
	for _, comment := range trailing {
		if !p.atLineStart {
			p.writeNewline()
		}
		p.writeIndent()
		p.output.WriteString(strings.TrimSpace(comment.GetText()))
		p.writeNewline()
	}
}

func (p *printer) emitToken(
	tok antlr.Token,
	idx int,
	tokens []antlr.Token,
	ca *commentAttacher,
) {
	tokType := tok.GetTokenType()
	leadingComments := ca.getLeadingComments(tok)
	p.emitSourceLineBreaks(tok, idx, tokens, len(leadingComments) > 0)
	if p.atLineStart {
		p.hang(tokType)
	}
	p.emitLeadingCommentsPreFetched(leadingComments)

	switch tokType {
	case parser.ArcLexerLBRACE:
		p.handleOpenBrace(idx, tokens)
	case parser.ArcLexerRBRACE:
		p.handleCloseBrace(idx, tokens)
	case parser.ArcLexerLPAREN:
		p.handleOpenParen(idx, tokens)
	case parser.ArcLexerRPAREN:
		p.handleCloseParen(idx, tokens)
	case parser.ArcLexerLBRACKET:
		p.handleOpenBracket()
	case parser.ArcLexerRBRACKET:
		p.handleCloseBracket()
	case parser.ArcLexerCOMMA:
		p.handleComma(idx, tokens)
	case parser.ArcLexerCOLON:
		p.handleColon()
	default:
		p.handleDefault(tok)
	}
	if p.needsNewlineAfter(tokType, idx, tokens) {
		p.pendingBreak = true
	}

	p.lastWasUnaryMinus = p.isUnaryMinus(tokType) ||
		tokType == parser.ArcLexerMINUS && p.startsItem(tok)
	p.lastTokenType = tokType
	p.prevLine = lastLine(tok)
}

// emitSourceLineBreaks emits the line breaks and blank lines that the source has before
// tok, where the layout keeps them.
func (p *printer) emitSourceLineBreaks(
	tok antlr.Token,
	idx int,
	tokens []antlr.Token,
	hasLeadingComments bool,
) {
	tokType := tok.GetTokenType()
	tokLine := tok.GetLine()
	if hasLeadingComments && !p.atLineStart && p.inAuthorityParenContext() {
		// Reordered entries break the source line order, so a comment above an
		// entry always starts a new line.
		p.writeNewline()
	} else if p.prevLine > 0 && tokLine > p.prevLine && !p.atLineStart {
		switch {
		case p.inAuthorityParenContext():
			// Skip general newline handling inside authority blocks;
			// entry formatting handles newlines independently.
		case p.inCollapsedImportParen():
			// A collapsed single-item import renders on one logical line
			// regardless of how the user wrote it; suppress source-line
			// preservation for the inner item and the matching RPAREN.
		case (p.inlineTriggerList && p.inTriggerListContext()) ||
			(p.inInlineParenList() && !p.inStructValue()):
			// Skip - inline contexts don't break on original line positions.
		case tokType == parser.ArcLexerLPAREN && !hasLeadingComments &&
			p.isInputListParen(idx, tokens):
			// The parameters of a declaration stay on the line of its name.
		case tokType != parser.ArcLexerRBRACE || hasLeadingComments:
			p.writeNewline()
			if !hasLeadingComments && tokType != parser.ArcLexerRPAREN {
				lineDiff := tokLine - p.prevLine
				blankLines := min(lineDiff-1, maxBlankLines)
				for range blankLines {
					p.writeNewline()
				}
			}
		}
	}

	// A blank line between two fields of a struct stays.
	if p.atLineStart && p.lastTokenType == parser.ArcLexerCOMMA &&
		!hasLeadingComments &&
		(p.inStructDecl() || p.inStructValue()) {
		for range min(tokLine-p.prevLine-1, maxBlankLines) {
			p.writeNewline()
		}
	}
}

// lastLine returns the line tok ends on.
func lastLine(tok antlr.Token) int {
	return tok.GetLine() + strings.Count(tok.GetText(), "\n")
}

func (p *printer) detectBraceContext(idx int, tokens []antlr.Token) braceContext {
	if p.structValues.Contains(tokens[idx].GetStart()) {
		return braceContextStructValue
	}
	if idx >= 2 && tokens[idx-1].GetTokenType() == parser.ArcLexerIDENTIFIER &&
		tokens[idx-2].GetTokenType() == parser.ArcLexerSTRUCT {
		return braceContextStructDecl
	}
	switch p.headerKeyword(idx, tokens) {
	case parser.ArcLexerSTAGE:
		return braceContextStageBody
	case parser.ArcLexerSEQUENCE:
		return braceContextSequenceBody
	}
	if p.isTriggerList(idx, tokens) {
		return braceContextTriggerList
	}
	if p.inFuncHeader {
		return braceContextFuncBody
	}
	return braceContextBlock
}

// headerKeyword returns the token type that starts the header before the brace at idx.
func (p *printer) headerKeyword(idx int, tokens []antlr.Token) int {
	i := idx - 1
	if i >= 0 && tokens[i].GetTokenType() == parser.ArcLexerRPAREN {
		for depth := 0; i >= 0; i-- {
			switch tokens[i].GetTokenType() {
			case parser.ArcLexerRPAREN:
				depth++
			case parser.ArcLexerLPAREN:
				depth--
			}
			if depth == 0 {
				break
			}
		}
		i--
	}
	if i >= 0 && tokens[i].GetTokenType() == parser.ArcLexerIDENTIFIER {
		i--
	}
	if i < 0 {
		return antlr.TokenInvalidType
	}
	return tokens[i].GetTokenType()
}

// isTriggerList matches the brace after the input list when a body follows it.
func (p *printer) isTriggerList(idx int, tokens []antlr.Token) bool {
	if idx < 1 || tokens[idx-1].GetTokenType() != parser.ArcLexerRPAREN ||
		p.lastClosedParen != parenContextInputList {
		return false
	}
	end := p.blockEndIdx(idx, tokens)
	if end == -1 {
		return false
	}
	i := end + 1
	if i < len(tokens) && tokens[i].GetTokenType() == parser.ArcLexerLPAREN {
		i = p.blockEndIdx(i, tokens)
		if i == -1 {
			return false
		}
		i++
	} else {
		for i < len(tokens) && (p.isType(tokens[i].GetTokenType()) ||
			tokens[i].GetTokenType() == parser.ArcLexerIDENTIFIER) {
			i++
		}
	}
	return i < len(tokens) && tokens[i].GetTokenType() == parser.ArcLexerLBRACE
}

// isInputValuesParen matches a paren touching a name in flow position.
func (p *printer) isInputValuesParen(idx int, tokens []antlr.Token) bool {
	if idx < 1 || tokens[idx-1].GetTokenType() != parser.ArcLexerIDENTIFIER ||
		!p.tokensAdjacent(tokens[idx-1], tokens[idx]) ||
		slices.Contains(p.braceContextStack, braceContextFuncBody) {
		return false
	}
	// Walk back through the preceding expression to find the enclosing
	// statement context. If the paren closes a control-flow condition
	// (if/for/else) or a declaration header (func/stage/sequence), it
	// is not a call-site input values list.
	parenDepth, bracketDepth := 0, 0
	for i := idx - 1; i >= 0; i-- {
		t := tokens[i].GetTokenType()
		switch t {
		case parser.ArcLexerRPAREN:
			parenDepth++
			continue
		case parser.ArcLexerLPAREN:
			if parenDepth == 0 {
				return true
			}
			parenDepth--
			continue
		case parser.ArcLexerRBRACKET:
			bracketDepth++
			continue
		case parser.ArcLexerLBRACKET:
			if bracketDepth == 0 {
				return true
			}
			bracketDepth--
			continue
		}
		if parenDepth != 0 || bracketDepth != 0 {
			continue
		}
		switch t {
		case parser.ArcLexerIF, parser.ArcLexerFOR, parser.ArcLexerELSE,
			parser.ArcLexerFUNC, parser.ArcLexerSTAGE, parser.ArcLexerSEQUENCE,
			parser.ArcLexerEXPORT:
			return false
		case parser.ArcLexerLBRACE, parser.ArcLexerRBRACE,
			parser.ArcLexerCOLON, parser.ArcLexerARROW,
			parser.ArcLexerTRANSITION, parser.ArcLexerASSIGN,
			parser.ArcLexerRETURN:
			return true
		}
	}
	// Walk exhausted: the paren sits at the start of the token stream with
	// only an identifier (and possibly a dotted member chain) before it.
	return true
}

func (p *printer) shouldInlineInputValues(idx int, tokens []antlr.Token) bool {
	if p.hasCommentsInBlock(idx, tokens) {
		return false
	}
	length := p.calculateInputValuesLength(idx, tokens)
	return length <= maxLineLength
}

// reactiveBodyIsEmpty reports whether a stage or stageless sequence body has
// nothing inside it at all (no visible tokens and no comments). Truly-empty
// bodies are emitted as `{}` on one line; everything else is multi-line.
func (p *printer) reactiveBodyIsEmpty(idx int, tokens []antlr.Token) bool {
	return p.isEmptyBlock(idx, tokens) && !p.hasCommentsInBlock(idx, tokens)
}

// inReactiveBodyContext reports whether the innermost open delimiter is the brace of
// a stage or stageless sequence body.
func (p *printer) inReactiveBodyContext() bool {
	if len(p.braceContextStack) == 0 || len(p.delimiterStack) == 0 ||
		p.delimiterStack[len(p.delimiterStack)-1] != parser.ArcLexerLBRACE {
		return false
	}
	ctx := p.braceContextStack[len(p.braceContextStack)-1]
	return ctx == braceContextStageBody || ctx == braceContextSequenceBody
}

func (p *printer) shouldInlineTriggerList(idx int, tokens []antlr.Token) bool {
	if p.hasCommentsInBlock(idx, tokens) {
		return false
	}
	length := p.calculateTriggerListLength(idx, tokens)
	return length <= maxLineLength
}

func (p *printer) calculateTriggerListLength(idx int, tokens []antlr.Token) int {
	length := p.linePos
	braceDepth := 1
	length++ // opening brace
	needsSpace := false
	for i := idx + 1; i < len(tokens); i++ {
		tok := tokens[i]
		tokType := tok.GetTokenType()
		switch tokType {
		case parser.ArcLexerLBRACE:
			braceDepth++
			length++
		case parser.ArcLexerRBRACE:
			braceDepth--
			length++
			if braceDepth == 0 {
				return length
			}
		case parser.ArcLexerCOMMA:
			length += 2 // comma + space
			needsSpace = false
		case parser.ArcLexerWS:
			continue
		default:
			if needsSpace {
				length++
			}
			length += len(tok.GetText())
			needsSpace = p.isWordToken(tokType)
		}
	}
	return length
}

func (p *printer) calculateInputValuesLength(idx int, tokens []antlr.Token) int {
	length := p.linePos
	parenDepth := 1
	length++
	needsSpace := false
	for i := idx + 1; i < len(tokens); i++ {
		tok := tokens[i]
		tokType := tok.GetTokenType()
		switch tokType {
		case parser.ArcLexerLPAREN:
			parenDepth++
			length++
		case parser.ArcLexerRPAREN:
			parenDepth--
			length++
			if parenDepth == 0 {
				return length
			}
		case parser.ArcLexerCOMMA:
			length += 2
			needsSpace = false
		case parser.ArcLexerASSIGN:
			length++
			needsSpace = false
		case parser.ArcLexerWS:
			continue
		default:
			if needsSpace {
				length++
			}
			length += len(tok.GetText())
			needsSpace = p.isWordToken(tokType)
		}
	}
	return length
}

func (p *printer) inInputValuesContext() bool {
	if len(p.parenContextStack) == 0 {
		return false
	}
	return p.parenContextStack[len(p.parenContextStack)-1] == parenContextInputValues
}

// inInlineParenList reports whether the innermost paren list renders on one line.
func (p *printer) inInlineParenList() bool {
	depth := len(p.parenContextStack)
	if depth == 0 || p.multilineParens.Contains(depth) {
		return false
	}
	switch p.parenContextStack[depth-1] {
	case parenContextInputList, parenContextInputValues, parenContextMultiOutput:
		return true
	case parenContextDefault, parenContextAuthority, parenContextImport:
	default:
		panic(fmt.Sprintf("unknown paren context %d", p.parenContextStack[depth-1]))
	}
	return false
}

func (p *printer) inTriggerListContext() bool {
	if len(p.braceContextStack) == 0 {
		return false
	}
	return p.braceContextStack[len(p.braceContextStack)-1] == braceContextTriggerList
}

func (p *printer) handleOpenBrace(idx int, tokens []antlr.Token) {
	ctx := p.detectBraceContext(idx, tokens)
	p.braceContextStack = append(p.braceContextStack, ctx)
	p.delimiterStack = append(p.delimiterStack, parser.ArcLexerLBRACE)
	p.inForHeader = false
	if ctx == braceContextFuncBody {
		p.inFuncHeader = false
	}

	if ctx == braceContextStructValue {
		p.openStructValue(idx, tokens)
		return
	}

	if ctx == braceContextStructDecl && p.structDeclFits(idx, tokens) {
		p.inlineStructDecl = true
		p.writeSpace()
		p.emitChar("{")
		p.needsSpace = false
		return
	}

	if ctx == braceContextTriggerList {
		p.writeSpace()
		if p.shouldInlineTriggerList(idx, tokens) {
			p.inlineTriggerList = true
			p.emitChar("{")
			return
		}
		p.inlineTriggerList = false
	}

	if ctx == braceContextStageBody || ctx == braceContextSequenceBody {
		multiline := !p.reactiveBodyIsEmpty(idx, tokens)
		p.reactiveBodyMultiline = append(p.reactiveBodyMultiline, multiline)
		p.writeSpace()
		p.emitChar("{")
		if multiline {
			p.pendingBreak = true
			p.indentLevel++
		}
		return
	}

	if ctx != braceContextTriggerList {
		p.writeSpace()
	}
	p.emitChar("{")
	if p.isEmptyBlock(idx, tokens) && !p.commentOnOpenLine(idx, tokens) {
		return
	}
	p.pendingBreak = true
	p.indentLevel++
}

// openStructValue emits the `{` at idx, which starts the fields of a struct value.
func (p *printer) openStructValue(idx int, tokens []antlr.Token) {
	inline := p.structValueFits(idx, tokens)
	p.inlineStructValues = append(p.inlineStructValues, inline)
	// A gap before `{` is an error that only the user can resolve, so it is kept.
	if p.prevToken != nil && !p.tokensAdjacent(p.prevToken, tokens[idx]) {
		p.writeSpace()
	}
	p.emitChar("{")
	p.needsSpace = false
	if !inline {
		p.pendingBreak = true
		p.indentLevel++
	}
}

func (p *printer) handleCloseBrace(idx int, tokens []antlr.Token) {
	p.popDelimiter()
	ctx := p.popBraceContext()
	p.lastClosedBrace = ctx

	if ctx == braceContextTriggerList && p.inlineTriggerList {
		p.emitChar("}")
		p.inlineTriggerList = false
		return
	}

	if ctx == braceContextStructDecl && p.inlineStructDecl {
		p.inlineStructDecl = false
		p.emitChar("}")
		return
	}

	if ctx == braceContextStructValue {
		p.closeStructValue()
		return
	}

	if ctx == braceContextStageBody || ctx == braceContextSequenceBody {
		if !p.popReactiveBodyMultiline() {
			p.emitChar("}")
			return
		}
		p.flushPendingTrailingComment()
		p.indentLevel--
		if p.indentLevel < 0 {
			p.indentLevel = 0
		}
		if !p.atLineStart {
			p.writeNewline()
		}
		p.writeIndent()
		p.emitChar("}")
		return
	}

	isEmptyBlock := idx > 0 && tokens[idx-1].GetTokenType() == parser.ArcLexerLBRACE &&
		!p.commentOnOpenLine(idx-1, tokens)
	if !isEmptyBlock {
		p.flushPendingTrailingComment()
		p.indentLevel--
		if p.indentLevel < 0 {
			p.indentLevel = 0
		}
		if !p.atLineStart {
			p.writeNewline()
		}
		p.writeIndent()
	}
	p.emitChar("}")
}

// closeStructValue emits the `}` that ends the fields of a struct value.
func (p *printer) closeStructValue() {
	inline := p.inlineStructValues[len(p.inlineStructValues)-1]
	p.inlineStructValues = p.inlineStructValues[:len(p.inlineStructValues)-1]
	if inline {
		p.emitChar("}")
		return
	}
	p.flushPendingTrailingComment()
	p.indentLevel = max(p.indentLevel-1, 0)
	if !p.atLineStart {
		p.writeNewline()
	}
	p.writeIndent()
	p.emitChar("}")
}

func (p *printer) popReactiveBodyMultiline() bool {
	if len(p.reactiveBodyMultiline) == 0 {
		return true
	}
	v := p.reactiveBodyMultiline[len(p.reactiveBodyMultiline)-1]
	p.reactiveBodyMultiline = p.reactiveBodyMultiline[:len(p.reactiveBodyMultiline)-1]
	return v
}

func (p *printer) popBraceContext() braceContext {
	if len(p.braceContextStack) == 0 {
		return braceContextBlock
	}
	ctx := p.braceContextStack[len(p.braceContextStack)-1]
	p.braceContextStack = p.braceContextStack[:len(p.braceContextStack)-1]
	return ctx
}

func (p *printer) handleOpenParen(idx int, tokens []antlr.Token) {
	ctx := p.detectParenContext(idx, tokens)
	p.parenContextStack = append(p.parenContextStack, ctx)
	if ctx == parenContextImport {
		p.openImportParen(idx, tokens)
		return
	}

	switch {
	case p.atLineStart:
		p.writeIndent()
	case p.needsSpace:
		p.writeSpace()
	case p.prevToken != nil && p.isBinaryOperator(p.lastTokenType):
		p.writeSpace()
	case ctx != parenContextInputList && p.needsSpaceBeforeParen(tokens[idx]):
		p.writeSpace()
	}
	p.needsSpace = false

	breaks := p.breaksParenList(ctx, idx, tokens)
	p.emitChar("(")
	p.delimiterStack = append(p.delimiterStack, parser.ArcLexerLPAREN)
	if !breaks {
		return
	}
	p.multilineParens.Add(len(p.parenContextStack))
	if !p.isEmptyParenList(idx, tokens) {
		p.pendingBreak = true
		p.indentLevel++
	}
}

// openImportParen opens the parentheses of an import: 1 item collapses to the bare form
// (no parens), 2 or more expand to a multi-line indented block, and 0 render as `()`.
func (p *printer) openImportParen(idx int, tokens []antlr.Token) {
	items := countImportItems(idx, tokens)
	depth := len(p.parenContextStack)
	if items == 1 && !p.hasCommentsInBlock(idx, tokens) {
		p.importCollapseDepths.Add(depth)
		p.delimiterStack = append(p.delimiterStack, parser.ArcLexerLPAREN)
		// The suppressed LPAREN would otherwise leave the next token looking like it
		// follows `(`; force a space so the bare rendering reads `import time`.
		p.needsSpace = true
		return
	}
	if p.needsSpaceBeforeParen(tokens[idx]) {
		p.writeSpace()
	}
	p.emitChar("(")
	p.delimiterStack = append(p.delimiterStack, parser.ArcLexerLPAREN)
	if items == 0 {
		return
	}
	p.multilineParens.Add(depth)
	p.pendingBreak = true
	p.indentLevel++
}

// breaksParenList reports whether the list of the parenthesis at idx, in ctx, takes one
// line for each item.
func (p *printer) breaksParenList(
	ctx parenContext,
	idx int,
	tokens []antlr.Token,
) bool {
	switch ctx {
	case parenContextInputValues:
		return !p.shouldInlineInputValues(idx, tokens)
	case parenContextInputList, parenContextMultiOutput:
		return p.shouldMultilineParenList(idx, tokens) ||
			p.hasCommentsInBlock(idx, tokens)
	case parenContextAuthority:
		return true
	case parenContextDefault, parenContextImport:
		return false
	default:
		panic(fmt.Sprintf("unknown paren context %d", ctx))
	}
}

func (p *printer) handleCloseParen(idx int, tokens []antlr.Token) {
	p.popDelimiter()
	ctx := p.popParenContext()
	p.lastClosedParen = ctx
	depth := len(p.parenContextStack) + 1

	if ctx == parenContextImport {
		p.closeImportParen(depth)
		// An item after the block on its line needs a space.
		p.needsSpace = true
		return
	}
	if p.multilineParens.Contains(depth) {
		p.multilineParens.Remove(depth)
		if !p.closesEmptyList(idx, tokens) {
			p.dedentLine()
		}
	}
	if p.atLineStart {
		p.writeIndent()
	}
	p.emitChar(")")
}

func (p *printer) closeImportParen(depth int) {
	if p.importCollapseDepths.Contains(depth) {
		p.importCollapseDepths.Remove(depth)
		return
	}
	if p.multilineParens.Contains(depth) {
		p.multilineParens.Remove(depth)
		p.dedentLine()
	}
	p.emitChar(")")
}

// closesEmptyList reports whether the parenthesis at idx closes a list with no item and
// no comment.
func (p *printer) closesEmptyList(idx int, tokens []antlr.Token) bool {
	return idx > 0 &&
		tokens[idx-1].GetTokenType() == parser.ArcLexerLPAREN &&
		!p.commentOnOpenLine(idx-1, tokens)
}

// dedentLine ends an indented block and starts the line of its closing delimiter.
func (p *printer) dedentLine() {
	p.flushPendingTrailingComment()
	p.indentLevel--
	if p.indentLevel < 0 {
		p.indentLevel = 0
	}
	if !p.atLineStart {
		p.writeNewline()
	}
	p.writeIndent()
}

func (p *printer) detectParenContext(idx int, tokens []antlr.Token) parenContext {
	if idx > 0 && tokens[idx-1].GetTokenType() == parser.ArcLexerAUTHORITY {
		return parenContextAuthority
	}
	if idx > 0 && tokens[idx-1].GetTokenType() == parser.ArcLexerIMPORT {
		return parenContextImport
	}
	if p.isInputListParen(idx, tokens) {
		return parenContextInputList
	}
	if p.isMultiOutputParen(idx, tokens) {
		return parenContextMultiOutput
	}
	if p.isInputValuesParen(idx, tokens) {
		return parenContextInputValues
	}
	return parenContextDefault
}

func (p *printer) isInputListParen(idx int, tokens []antlr.Token) bool {
	if idx < 2 || tokens[idx-1].GetTokenType() != parser.ArcLexerIDENTIFIER {
		return false
	}
	switch tokens[idx-2].GetTokenType() {
	case parser.ArcLexerFUNC, parser.ArcLexerSTAGE, parser.ArcLexerSEQUENCE:
		return true
	}
	return false
}

// isMultiOutputParen matches the `(` right after the input list or the trigger list.
func (p *printer) isMultiOutputParen(idx int, tokens []antlr.Token) bool {
	if idx < 1 {
		return false
	}
	switch tokens[idx-1].GetTokenType() {
	case parser.ArcLexerRPAREN:
		return p.lastClosedParen == parenContextInputList
	case parser.ArcLexerRBRACE:
		return p.lastClosedBrace == braceContextTriggerList
	}
	return false
}

func (p *printer) inAuthorityParenContext() bool {
	if len(p.parenContextStack) == 0 {
		return false
	}
	return p.parenContextStack[len(p.parenContextStack)-1] == parenContextAuthority
}

func (p *printer) popParenContext() parenContext {
	if len(p.parenContextStack) == 0 {
		return parenContextDefault
	}
	ctx := p.parenContextStack[len(p.parenContextStack)-1]
	p.parenContextStack = p.parenContextStack[:len(p.parenContextStack)-1]
	return ctx
}

func (p *printer) shouldMultilineParenList(idx int, tokens []antlr.Token) bool {
	length := p.calculateParenListLength(idx, tokens)
	return length > maxLineLength
}

func (p *printer) calculateParenListLength(idx int, tokens []antlr.Token) int {
	length := p.linePos
	parenDepth := 1
	length++ // opening paren
	needsSpace := false
	for i := idx + 1; i < len(tokens); i++ {
		tok := tokens[i]
		tokType := tok.GetTokenType()
		switch tokType {
		case parser.ArcLexerLPAREN:
			parenDepth++
			length++
		case parser.ArcLexerRPAREN:
			parenDepth--
			length++
			if parenDepth == 0 {
				return length
			}
		case parser.ArcLexerCOMMA:
			length += 2 // comma + space
			needsSpace = false
		case parser.ArcLexerWS:
			continue
		default:
			if needsSpace {
				length++
			}
			length += len(tok.GetText())
			needsSpace = p.isWordToken(tokType)
		}
	}
	return length
}

// dropEmptyImports strips every `import ( )` triplet from tokens. An empty
// import block is a no-op; formatting it away matches the formatter's pattern
// of normalizing vacuous syntax.
func dropEmptyImports(tokens []antlr.Token) []antlr.Token {
	out := make([]antlr.Token, 0, len(tokens))
	for i := 0; i < len(tokens); i++ {
		if i+2 < len(tokens) &&
			tokens[i].GetTokenType() == parser.ArcLexerIMPORT &&
			tokens[i+1].GetTokenType() == parser.ArcLexerLPAREN &&
			tokens[i+2].GetTokenType() == parser.ArcLexerRPAREN {
			i += 2
			continue
		}
		out = append(out, tokens[i])
	}
	return out
}

// countImportItems counts the import items between the LPAREN at idx and
// its matching RPAREN.
func countImportItems(idx int, tokens []antlr.Token) int {
	count := 0
	for i := idx + 1; i < len(tokens); i++ {
		tokType := tokens[i].GetTokenType()
		if tokType == parser.ArcLexerRPAREN {
			return count
		}
		if tokType != parser.ArcLexerIDENTIFIER && tokType != parser.ArcLexerAUTHORITY {
			continue
		}
		count++
		// Skip through `.IDENT` segments and an optional `as IDENT`.
		for i+2 < len(tokens) {
			next := tokens[i+1].GetTokenType()
			if next == parser.ArcLexerDOT &&
				tokens[i+2].GetTokenType() == parser.ArcLexerIDENTIFIER {
				i += 2
				continue
			}
			if next == parser.ArcLexerAS &&
				tokens[i+2].GetTokenType() == parser.ArcLexerIDENTIFIER {
				i += 2
			}
			break
		}
	}
	return count
}

func (p *printer) isEmptyParenList(idx int, tokens []antlr.Token) bool {
	if idx+1 >= len(tokens) {
		return false
	}
	return tokens[idx+1].GetTokenType() == parser.ArcLexerRPAREN &&
		!p.commentOnOpenLine(idx, tokens)
}

func (p *printer) handleOpenBracket() {
	switch {
	case p.atLineStart:
		p.writeIndent()
	case p.needsSpace ||
		(p.prevToken != nil && p.isBinaryOperator(p.lastTokenType)):
		p.writeSpace()
	}
	p.needsSpace = false
	p.emitChar("[")
	p.delimiterStack = append(p.delimiterStack, parser.ArcLexerLBRACKET)
}

func (p *printer) handleCloseBracket() {
	p.popDelimiter()
	if p.atLineStart {
		p.writeIndent()
	}
	p.emitChar("]")
}

func (p *printer) handleComma(idx int, tokens []antlr.Token) {
	if p.isTrailingCommaInInlinedBlock(idx, tokens) {
		return
	}
	// Stage and stageless sequence bodies always format multi-line with
	// newline separators. Any comma the user wrote between items is dropped
	// and replaced with a pending line break.
	if p.inReactiveBodyContext() {
		p.pendingBreak = true
		return
	}
	p.emitChar(",")
	if p.shouldBreakAfterComma() {
		p.pendingBreak = true
	} else {
		p.needsSpace = true
	}
}

// isTrailingCommaInInlinedBlock reports whether the comma at idx is the final
// separator in input values or a trigger list that is being collapsed onto a
// single line. Such trailing commas are dropped so the inlined form reads cleanly.
func (p *printer) isTrailingCommaInInlinedBlock(idx int, tokens []antlr.Token) bool {
	var closing int
	switch {
	case p.inInlineStructValue(), p.inStructDecl() && p.inlineStructDecl:
		closing = parser.ArcLexerRBRACE
	case p.inStructValue():
		return false
	case p.inInlineParenList():
		closing = parser.ArcLexerRPAREN
	case p.inTriggerListContext() && p.inlineTriggerList:
		closing = parser.ArcLexerRBRACE
	default:
		return false
	}
	for i := idx + 1; i < len(tokens); i++ {
		if tokens[i].GetTokenType() == parser.ArcLexerWS {
			continue
		}
		return tokens[i].GetTokenType() == closing
	}
	return false
}

func (p *printer) handleColon() {
	p.emitChar(":")
	p.needsSpace = true
}

func (p *printer) handleDefault(tok antlr.Token) {
	tokType := tok.GetTokenType()
	tokText := tok.GetText()

	if tokType == parser.ArcLexerFOR {
		p.inForHeader = true
	}
	if tokType == parser.ArcLexerFUNC {
		p.inFuncHeader = true
	}

	if p.needsNewlineBefore(tokType) {
		if !p.atLineStart {
			p.writeNewline()
		}
	}

	// In authority paren context, break lines between entries.
	// Each entry ends with an INTEGER_LITERAL, so when we see a new
	// word token after one, it's the start of the next entry.
	if p.inAuthorityParenContext() && !p.atLineStart &&
		p.isWordToken(tokType) &&
		p.lastTokenType == parser.ArcLexerINTEGER_LITERAL {
		p.writeNewline()
	}

	// In a multi-line import paren context, break lines between items.
	// An item ends with an IDENT; the next IDENT or AUTHORITY starts a
	// new item (a `.` or `as` continuation keeps the current item).
	if p.inImportParenContext() &&
		p.multilineParens.Contains(len(p.parenContextStack)) &&
		!p.atLineStart &&
		p.lastTokenType == parser.ArcLexerIDENTIFIER &&
		(tokType == parser.ArcLexerIDENTIFIER || tokType == parser.ArcLexerAUTHORITY) {
		p.writeNewline()
	}

	if p.atLineStart {
		p.writeIndent()
	} else if p.needsSpaceBefore(tok) {
		p.writeSpace()
	}

	p.output.WriteString(tokText)
	p.linePos += len(tokText)
	p.atLineStart = false
	p.needsSpace = false
}

func (p *printer) needsNewlineBefore(tokType int) bool {
	// A stage or sequence after an arrow, a routing key, or := stays on its line.
	switch p.lastTokenType {
	case parser.ArcLexerEXPORT, parser.ArcLexerTRANSITION, parser.ArcLexerARROW,
		parser.ArcLexerCOLON, parser.ArcLexerDECLARE:
		return false
	}
	// In a parameter list, stage and sequence are the type of a parameter.
	if depth := len(p.parenContextStack); depth > 0 &&
		p.parenContextStack[depth-1] == parenContextInputList {
		return false
	}
	switch tokType {
	case parser.ArcLexerEXPORT, parser.ArcLexerFUNC, parser.ArcLexerSEQUENCE,
		parser.ArcLexerAUTHORITY:
		return p.prevToken != nil && p.lastTokenType != parser.ArcLexerRBRACE
	case parser.ArcLexerSTAGE:
		return p.prevToken != nil
	}
	return false
}

func (p *printer) inImportParenContext() bool {
	if len(p.parenContextStack) == 0 {
		return false
	}
	return p.parenContextStack[len(p.parenContextStack)-1] == parenContextImport
}

// inCollapsedImportParen reports whether the current paren context is a
// single-item import block whose LPAREN/RPAREN are being suppressed.
func (p *printer) inCollapsedImportParen() bool {
	return p.inImportParenContext() &&
		p.importCollapseDepths.Contains(len(p.parenContextStack))
}

func (p *printer) needsNewlineAfter(tokType, idx int, tokens []antlr.Token) bool {
	if idx+1 >= len(tokens) {
		return false
	}
	nextTok := tokens[idx+1]
	nextType := nextTok.GetTokenType()

	// The line breaks of the source come before a token on a later line.
	return tokType == parser.ArcLexerRBRACE &&
		nextTok.GetLine() == lastLine(tokens[idx]) &&
		(nextType == parser.ArcLexerFUNC || nextType == parser.ArcLexerSEQUENCE ||
			nextType == parser.ArcLexerSTAGE || nextType == parser.ArcLexerAUTHORITY ||
			nextType == parser.ArcLexerEXPORT || nextType == parser.ArcLexerSTRUCT ||
			nextType == antlr.TokenEOF)
}

func (p *printer) needsSpaceBefore(tok antlr.Token) bool {
	if p.needsSpace {
		return true
	}
	if p.prevToken == nil {
		return false
	}

	tokType := tok.GetTokenType()
	prevType := p.lastTokenType

	if p.isUnitSuffix(tok) {
		return false
	}

	if p.lastWasUnaryMinus {
		return false
	}

	if p.inInputValuesContext() && !p.inStructValue() {
		if tokType == parser.ArcLexerASSIGN || prevType == parser.ArcLexerASSIGN {
			return false
		}
	}

	if prevType == parser.ArcLexerLPAREN || prevType == parser.ArcLexerLBRACKET ||
		prevType == parser.ArcLexerLBRACE {
		return false
	}

	if p.isBinaryOperator(tokType) || p.isBinaryOperator(prevType) {
		return true
	}

	if tokType == parser.ArcLexerRPAREN || tokType == parser.ArcLexerRBRACKET {
		return false
	}

	if p.isWordToken(prevType) && p.isWordToken(tokType) {
		return true
	}

	if prevType == parser.ArcLexerRPAREN &&
		(p.isType(tokType) || tokType == parser.ArcLexerIDENTIFIER) {
		return true
	}

	if prevType == parser.ArcLexerRPAREN && tokType == parser.ArcLexerLBRACE {
		return true
	}

	if prevType == parser.ArcLexerRBRACE && p.isWordToken(tokType) {
		return true
	}

	if prevType == parser.ArcLexerRBRACE &&
		p.lastClosedBrace == braceContextTriggerList {
		return true
	}

	return false
}

func (p *printer) isUnitSuffix(tok antlr.Token) bool {
	if tok.GetTokenType() != parser.ArcLexerIDENTIFIER {
		return false
	}
	if p.prevToken == nil {
		return false
	}
	prevType := p.prevToken.GetTokenType()
	if prevType != parser.ArcLexerINTEGER_LITERAL &&
		prevType != parser.ArcLexerFLOAT_LITERAL {
		return false
	}
	return p.tokensAdjacent(p.prevToken, tok)
}

func (p *printer) tokensAdjacent(prev, curr antlr.Token) bool {
	return prev.GetStop()+1 == curr.GetStart()
}

func (p *printer) isBinaryOperator(tokType int) bool {
	switch tokType {
	case parser.ArcLexerPLUS, parser.ArcLexerMINUS, parser.ArcLexerSTAR,
		parser.ArcLexerSLASH, parser.ArcLexerPERCENT, parser.ArcLexerCARET,
		parser.ArcLexerEQ, parser.ArcLexerNEQ, parser.ArcLexerLT, parser.ArcLexerGT,
		parser.ArcLexerLEQ, parser.ArcLexerGEQ, parser.ArcLexerAND, parser.ArcLexerOR,
		parser.ArcLexerDECLARE, parser.ArcLexerSTATE_DECLARE, parser.ArcLexerASSIGN,
		parser.ArcLexerARROW, parser.ArcLexerTRANSITION,
		parser.ArcLexerPLUS_ASSIGN, parser.ArcLexerMINUS_ASSIGN,
		parser.ArcLexerSTAR_ASSIGN, parser.ArcLexerSLASH_ASSIGN, parser.ArcLexerPERCENT_ASSIGN:
		return true
	}
	return false
}

// startsItem reports whether tok, a '-' or a '[', starts an item: it is the first token
// of its line and no bracket holds it.
func (p *printer) startsItem(tok antlr.Token) bool {
	return tok.GetLine() > p.prevLine && (len(p.delimiterStack) == 0 ||
		p.delimiterStack[len(p.delimiterStack)-1] == parser.ArcLexerLBRACE)
}

func (p *printer) isUnaryMinus(tokType int) bool {
	if tokType != parser.ArcLexerMINUS {
		return false
	}
	if p.prevToken == nil {
		return true
	}
	switch p.lastTokenType {
	case parser.ArcLexerLPAREN, parser.ArcLexerLBRACKET, parser.ArcLexerCOMMA,
		parser.ArcLexerCOLON, parser.ArcLexerRETURN, parser.ArcLexerDECLARE,
		parser.ArcLexerSTATE_DECLARE, parser.ArcLexerASSIGN,
		parser.ArcLexerPLUS, parser.ArcLexerSTAR, parser.ArcLexerSLASH, parser.ArcLexerPERCENT,
		parser.ArcLexerEQ, parser.ArcLexerNEQ, parser.ArcLexerLT, parser.ArcLexerGT,
		parser.ArcLexerLEQ, parser.ArcLexerGEQ, parser.ArcLexerAND, parser.ArcLexerOR,
		parser.ArcLexerARROW, parser.ArcLexerTRANSITION:
		return true
	}
	return false
}

func (p *printer) isKeyword(tokType int) bool {
	switch tokType {
	case parser.ArcLexerFUNC, parser.ArcLexerIF, parser.ArcLexerELSE,
		parser.ArcLexerFOR, parser.ArcLexerRETURN, parser.ArcLexerBREAK,
		parser.ArcLexerCONTINUE,
		parser.ArcLexerSEQUENCE, parser.ArcLexerSTAGE, parser.ArcLexerSTRUCT,
		parser.ArcLexerNEXT, parser.ArcLexerNOT,
		parser.ArcLexerAUTHORITY, parser.ArcLexerIMPORT, parser.ArcLexerEXPORT,
		parser.ArcLexerAS:
		return true
	}
	return false
}

func (p *printer) isType(tokType int) bool {
	switch tokType {
	case parser.ArcLexerI8, parser.ArcLexerI16, parser.ArcLexerI32, parser.ArcLexerI64,
		parser.ArcLexerU8, parser.ArcLexerU16, parser.ArcLexerU32, parser.ArcLexerU64,
		parser.ArcLexerF32, parser.ArcLexerF64, parser.ArcLexerSTR,
		parser.ArcLexerBOOL,
		parser.ArcLexerSERIES, parser.ArcLexerCHAN:
		return true
	}
	return false
}

func (p *printer) isLiteral(tokType int) bool {
	switch tokType {
	case parser.ArcLexerINTEGER_LITERAL,
		parser.ArcLexerFLOAT_LITERAL,
		parser.ArcLexerSTR_LITERAL,
		parser.ArcLexerSTR_LITERAL_MULTI,
		parser.ArcLexerTRUE,
		parser.ArcLexerFALSE:
		return true
	}
	return false
}

func (p *printer) isWordToken(tokType int) bool {
	return tokType == parser.ArcLexerIDENTIFIER ||
		tokType == parser.ArcLexerCHANNEL_PATH ||
		p.isKeyword(tokType) || p.isType(tokType) || p.isLiteral(tokType)
}

func (p *printer) needsSpaceBeforeParen(tok antlr.Token) bool {
	if p.prevToken == nil {
		return false
	}
	switch p.lastTokenType {
	case parser.ArcLexerIDENTIFIER:
		// A gap before `(` is an error that only the user can resolve, so it is kept.
		return !p.tokensAdjacent(p.prevToken, tok)
	case parser.ArcLexerIF, parser.ArcLexerAUTHORITY, parser.ArcLexerIMPORT,
		parser.ArcLexerRBRACE, parser.ArcLexerRPAREN:
		return true
	}
	return false
}

// commentOnOpenLine reports whether the empty block or list that opens at idx has a
// comment after its delimiter and closes on a later line, so the comment needs a line
// of its own.
func (p *printer) commentOnOpenLine(idx int, tokens []antlr.Token) bool {
	return p.hasCommentsInBlock(idx, tokens) &&
		tokens[idx+1].GetLine() > lastLine(tokens[idx])
}

func (p *printer) isEmptyBlock(idx int, tokens []antlr.Token) bool {
	if idx+1 >= len(tokens) {
		return false
	}
	return tokens[idx+1].GetTokenType() == parser.ArcLexerRBRACE
}

func (p *printer) shouldBreakAfterComma() bool {
	if len(p.delimiterStack) == 0 {
		return false
	}
	if p.inTriggerListContext() && p.inlineTriggerList {
		return false
	}
	if p.inForHeader {
		return false
	}
	if p.inStructValue() {
		return !p.inInlineStructValue()
	}
	if p.inStructDecl() {
		return !p.inlineStructDecl
	}
	// Break after comma in multiline paren lists
	if p.multilineParens.Contains(len(p.parenContextStack)) {
		return true
	}
	return p.delimiterStack[len(p.delimiterStack)-1] == parser.ArcLexerLBRACE
}

func (p *printer) emitChar(char string) {
	p.output.WriteString(char)
	p.linePos++
	p.atLineStart = false
}

// hang indents the next lines of the innermost bracket when it has no line for each
// item and tokType, which starts a line, does not close it.
func (p *printer) hang(tokType int) {
	depth := len(p.delimiterStack)
	if depth == 0 || p.hanging.Contains(depth) ||
		tokType == parser.ArcLexerRPAREN || tokType == parser.ArcLexerRBRACKET {
		return
	}
	switch p.delimiterStack[depth-1] {
	case parser.ArcLexerLBRACE:
		return
	case parser.ArcLexerLPAREN:
		if p.multilineParens.Contains(len(p.parenContextStack)) ||
			p.inCollapsedImportParen() {
			return
		}
	}
	p.hanging.Add(depth)
	p.indentLevel++
}

func (p *printer) popDelimiter() {
	if depth := len(p.delimiterStack); p.hanging.Contains(depth) {
		p.hanging.Remove(depth)
		p.indentLevel--
	}
	if len(p.delimiterStack) > 0 {
		p.delimiterStack = p.delimiterStack[:len(p.delimiterStack)-1]
	}
}

func (p *printer) writeIndent() {
	var indent string
	if p.indentLevel < maxCachedIndentLevel {
		indent = p.indentCache[p.indentLevel]
	} else {
		indent = strings.Repeat(" ", p.indentLevel*indentWidth)
	}
	p.output.WriteString(indent)
	p.linePos = len(indent)
	p.atLineStart = false
}

func (p *printer) writeSpace() {
	p.output.WriteString(" ")
	p.linePos++
}

func (p *printer) writeNewline() {
	p.output.WriteString("\n")
	p.linePos = 0
	p.atLineStart = true
	p.needsSpace = false
}

type authorityEntry struct {
	tokens    []antlr.Token
	isDefault bool
}

// reorderAuthorityEntries moves default (bare integer) entries to the top of
// grouped authority blocks, so the output always reads:
//
//	authority (
//	    200
//	    valve 100
//	    vent 150
//	)
func reorderAuthorityEntries(tokens []antlr.Token) []antlr.Token {
	result := make([]antlr.Token, 0, len(tokens))
	for i := 0; i < len(tokens); i++ {
		result = append(result, tokens[i])
		if tokens[i].GetTokenType() != parser.ArcLexerAUTHORITY ||
			i+1 >= len(tokens) ||
			tokens[i+1].GetTokenType() != parser.ArcLexerLPAREN {
			continue
		}
		end := i + 2
		for end < len(tokens) && tokens[end].GetTokenType() != parser.ArcLexerRPAREN {
			end++
		}
		result = append(result, tokens[i+1])
		result = append(result, defaultEntriesFirst(tokens[i+2:end])...)
		// The next pass appends the closing paren.
		i = end - 1
	}
	return result
}

// defaultEntriesFirst returns the tokens of the entries of an authority block with the
// default entries first.
func defaultEntriesFirst(block []antlr.Token) []antlr.Token {
	var (
		entries []authorityEntry
		entry   authorityEntry
	)
	for _, tok := range block {
		entry.tokens = append(entry.tokens, tok)
		if tok.GetTokenType() == parser.ArcLexerINTEGER_LITERAL {
			entry.isDefault = len(entry.tokens) == 1
			entries = append(entries, entry)
			entry = authorityEntry{}
		}
	}
	if len(entry.tokens) > 0 {
		entries = append(entries, entry)
	}
	ordered := make([]antlr.Token, 0, len(block))
	for _, e := range entries {
		if e.isDefault {
			ordered = append(ordered, e.tokens...)
		}
	}
	for _, e := range entries {
		if !e.isDefault {
			ordered = append(ordered, e.tokens...)
		}
	}
	return ordered
}
