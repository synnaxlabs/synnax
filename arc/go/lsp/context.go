// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package lsp

import (
	"slices"
	"unicode/utf8"

	"github.com/antlr4-go/antlr/v4"
	"github.com/synnaxlabs/arc/parser"
	"go.lsp.dev/protocol"
)

type CompletionContext int

const (
	ContextUnknown CompletionContext = iota
	ContextComment
	ContextTypeAnnotation
	ContextExpression
	ContextStatementStart
	ContextInputParamName
	ContextInputParamValue
	contextAuthorityEntry
	// contextImportPath marks positions where the cursor sits in the module-name slot
	// of an `import` statement. Only module names should be suggested there.
	contextImportPath
	// ContextNone marks positions where the editor should not surface any completions,
	// such as the same line as the opening brace of a func, sequence, or stage body.
	// Completions resume once the cursor moves to the next line.
	ContextNone
	// contextStageType marks the name after the word stage in the type of a parameter.
	contextStageType
	// contextSequenceType marks the name after sequence in the type of a parameter.
	contextSequenceType
)

type inputContextInfo struct {
	functionName     string
	existingParams   []string
	currentParamName string
}

type inputParenResult struct {
	parenIndex   int
	functionName string
}

// findInputParen matches the unmatched `(` of a flow node's input values.
func findInputParen(tokens []antlr.Token) *inputParenResult {
	parenDepth := 0
	parenIndex := -1
	for i, token := range slices.Backward(tokens) {
		switch token.GetTokenType() {
		case parser.ArcLexerRPAREN:
			parenDepth++
		case parser.ArcLexerLPAREN:
			if parenDepth > 0 {
				parenDepth--
			} else {
				parenIndex = i
			}
		}
		if parenIndex >= 0 {
			break
		}
	}
	if parenIndex < 1 {
		return nil
	}
	prevToken := tokens[parenIndex-1]
	if prevToken.GetTokenType() != parser.ArcLexerIDENTIFIER ||
		!tokensAdjacent(prevToken, tokens[parenIndex]) {
		return nil
	}
	if isInputListParen(tokens, parenIndex) {
		return nil
	}
	// A call inside a func body takes positional arguments.
	if detectNesting(tokens[:parenIndex]) == nestingFunction {
		return nil
	}
	return &inputParenResult{
		parenIndex:   parenIndex,
		functionName: prevToken.GetText(),
	}
}

func tokensAdjacent(a, b antlr.Token) bool {
	return a.GetLine() == b.GetLine() &&
		a.GetColumn()+utf8.RuneCountInString(a.GetText()) == b.GetColumn()
}

func DetectCompletionContext(
	content string,
	pos protocol.Position,
	cfg parser.Config,
) CompletionContext {
	tokens := tokenizeContent(content, cfg)
	if isPositionInComment(tokens, pos) {
		return ContextComment
	}
	if inQuotedPath(tokens, pos) {
		return ContextNone
	}
	tokensBeforeCursor := getTokensBeforeCursor(tokens, pos)
	if len(tokensBeforeCursor) == 0 {
		return ContextStatementStart
	}
	lastToken := tokensBeforeCursor[len(tokensBeforeCursor)-1]
	if isAuthorityEntryContext(tokensBeforeCursor) {
		return contextAuthorityEntry
	}
	if inputCtx := detectInputContext(tokensBeforeCursor); inputCtx != ContextUnknown {
		return inputCtx
	}
	if isSameLineAfterOpenBrace(lastToken, pos) {
		return ContextNone
	}
	switch bodyTypeWord(tokensBeforeCursor, visibleTokens(tokens)) {
	case parser.ArcLexerSTAGE:
		return contextStageType
	case parser.ArcLexerSEQUENCE:
		return contextSequenceType
	}
	if isDeclarationNameContext(tokensBeforeCursor) {
		return ContextNone
	}
	if isImportPathContext(tokensBeforeCursor) {
		return contextImportPath
	}
	if isTypeAnnotationContext(tokensBeforeCursor, visibleTokens(tokens), lastToken) {
		return ContextTypeAnnotation
	}
	if isExpressionContext(tokensBeforeCursor, lastToken) {
		return ContextExpression
	}
	// When the last token is a partial identifier, strip it and re-evaluate context
	// against the preceding token.
	if lastToken.GetTokenType() == parser.ArcLexerIDENTIFIER &&
		len(tokensBeforeCursor) >= 2 {
		stripped := tokensBeforeCursor[:len(tokensBeforeCursor)-1]
		strippedLast := stripped[len(stripped)-1]
		if isExpressionContext(stripped, strippedLast) {
			return ContextExpression
		}
		if isStatementStartContext(stripped, strippedLast, pos) {
			return ContextStatementStart
		}
	}
	if isStatementStartContext(tokensBeforeCursor, lastToken, pos) {
		return ContextStatementStart
	}
	return ContextUnknown
}

// inQuotedPath reports whether pos is inside the quotes of a channel path. An item
// there would put quotes inside the quotes.
func inQuotedPath(tokens []antlr.Token, pos protocol.Position) bool {
	return slices.ContainsFunc(tokens, func(t antlr.Token) bool {
		if t.GetTokenType() != parser.ArcLexerCHANNEL_PATH {
			return false
		}
		r := tokenRange(t)
		return holds(r, pos) && pos.Character > r.Start.Character
	})
}

func isPositionInComment(tokens []antlr.Token, pos protocol.Position) bool {
	line := int(pos.Line) + 1
	col := int(pos.Character)
	for _, t := range tokens {
		tokenType := t.GetTokenType()
		if tokenType != parser.ArcLexerSINGLE_LINE_COMMENT &&
			tokenType != parser.ArcLexerMULTI_LINE_COMMENT {
			continue
		}
		startLine := t.GetLine()
		startCol := t.GetColumn()
		text := t.GetText()
		if tokenType == parser.ArcLexerSINGLE_LINE_COMMENT {
			if line == startLine && col >= startCol {
				return true
			}
		} else {
			endLine, endCol := calculateEndPosition(startLine, startCol, text)
			if isPositionInRange(line, col, startLine, startCol, endLine, endCol) {
				return true
			}
		}
	}

	return false
}

func calculateEndPosition(startLine, startCol int, text string) (endLine, endCol int) {
	endLine = startLine
	endCol = startCol
	for _, ch := range text {
		if ch == '\n' {
			endLine++
			endCol = 0
		} else {
			endCol++
		}
	}
	return endLine, endCol
}

func isPositionInRange(line, col, startLine, startCol, endLine, endCol int) bool {
	if line < startLine || line > endLine {
		return false
	}
	if line == startLine && col < startCol {
		return false
	}
	if line == endLine && col > endCol {
		return false
	}
	return true
}

func getTokensBeforeCursor(tokens []antlr.Token, pos protocol.Position) []antlr.Token {
	line := int(pos.Line) + 1
	col := int(pos.Character)

	var result []antlr.Token
	for _, t := range visibleTokens(tokens) {
		tokenLine := t.GetLine()
		tokenCol := t.GetColumn()
		tokenLen := utf8.RuneCountInString(t.GetText())

		if tokenLine > line || (tokenLine == line && tokenCol >= col) {
			break
		}

		if tokenLine < line || (tokenLine == line && tokenCol+tokenLen <= col) {
			result = append(result, t)
		}
	}

	return result
}

// isDeclarationNameContext reports whether the cursor sits at the slot that introduces
// a new identifier after a `sequence`, `stage`, or `func` keyword, with or without a
// partial name. Those slots cannot reference an existing symbol, so no completions are
// offered. The slot after `import` names an existing module, so it is excluded.
func isDeclarationNameContext(tokens []antlr.Token) bool {
	if len(tokens) == 0 {
		return false
	}
	last := tokens[len(tokens)-1]
	if isDeclarationKeyword(last.GetTokenType()) {
		return true
	}
	if last.GetTokenType() == parser.ArcLexerIDENTIFIER && len(tokens) >= 2 {
		prev := tokens[len(tokens)-2]
		if isDeclarationKeyword(prev.GetTokenType()) {
			return true
		}
	}
	return false
}

// isImportPathContext reports whether the cursor sits in the module-name slot of an
// `import` statement, in the loose form `import name` or the block form
// `import ( name ... )`. Only module names fit there.
//
// Detection has two paths:
//   - Loose form: walking back must match `IDENT (DOT IDENT)* IMPORT` entirely on the
//     cursor's line. This keeps a bare `m` on the line after `import math` from reading
//     as another import path.
//   - Block form: an unmatched LPAREN behind the cursor must follow IMPORT. Newlines
//     inside the block are fine.
func isImportPathContext(tokens []antlr.Token) bool {
	if len(tokens) == 0 {
		return false
	}
	anchorLine := tokens[len(tokens)-1].GetLine()
	end := len(tokens) - 1
	if tokens[end].GetTokenType() == parser.ArcLexerIDENTIFIER {
		end--
	}
	j := end
	if j >= 0 &&
		tokens[j].GetLine() == anchorLine &&
		tokens[j].GetTokenType() == parser.ArcLexerDOT {
		j--
	}
	for j >= 0 && tokens[j].GetLine() == anchorLine {
		if tokens[j].GetTokenType() == parser.ArcLexerIMPORT {
			return true
		}
		if tokens[j].GetTokenType() != parser.ArcLexerIDENTIFIER {
			break
		}
		j--
		if j < 0 || tokens[j].GetLine() != anchorLine {
			break
		}
		if tokens[j].GetTokenType() == parser.ArcLexerIMPORT {
			return true
		}
		if tokens[j].GetTokenType() != parser.ArcLexerDOT {
			break
		}
		j--
	}
	parenDepth := 0
	for k := end; k >= 0; k-- {
		switch tokens[k].GetTokenType() {
		case parser.ArcLexerRPAREN:
			parenDepth++
		case parser.ArcLexerLPAREN:
			if parenDepth > 0 {
				parenDepth--
				continue
			}
			return k >= 1 && tokens[k-1].GetTokenType() == parser.ArcLexerIMPORT
		}
	}
	return false
}

func isDeclarationKeyword(t int) bool {
	switch t {
	case parser.ArcLexerSEQUENCE,
		parser.ArcLexerSTAGE,
		parser.ArcLexerFUNC:
		return true
	}
	return false
}

func visibleTokens(tokens []antlr.Token) []antlr.Token {
	out := make([]antlr.Token, 0, len(tokens))
	for _, t := range tokens {
		switch t.GetTokenType() {
		case antlr.TokenEOF, parser.ArcLexerWS,
			parser.ArcLexerSINGLE_LINE_COMMENT, parser.ArcLexerMULTI_LINE_COMMENT:
			continue
		}
		out = append(out, t)
	}
	return out
}

func isTypeAnnotationContext(tokens, all []antlr.Token, lastToken antlr.Token) bool {
	if lastToken.GetTokenType() != parser.ArcLexerIDENTIFIER {
		return false
	}
	if len(tokens) < 2 {
		return false
	}
	if !isFuncParamList(tokens, all) {
		return false
	}
	prevType := tokens[len(tokens)-2].GetTokenType()
	if startsParam(prevType) {
		return true
	}
	if prevType == parser.ArcLexerIDENTIFIER && len(tokens) >= 3 {
		return startsParam(tokens[len(tokens)-3].GetTokenType())
	}
	return false
}

// bodyTypeWord returns the word stage or sequence of the parameter type at the cursor.
func bodyTypeWord(tokens, all []antlr.Token) int {
	i := len(tokens) - 1
	for i >= 0 && (tokens[i].GetTokenType() == parser.ArcLexerIDENTIFIER ||
		tokens[i].GetTokenType() == parser.ArcLexerDOT) {
		i--
	}
	if i < 2 || tokens[i-1].GetTokenType() != parser.ArcLexerIDENTIFIER ||
		!startsParam(tokens[i-2].GetTokenType()) || !isFuncParamList(tokens[:i], all) {
		return antlr.TokenInvalidType
	}
	return tokens[i].GetTokenType()
}

func startsParam(tokenType int) bool {
	return tokenType == parser.ArcLexerLPAREN ||
		tokenType == parser.ArcLexerLBRACE ||
		tokenType == parser.ArcLexerCOMMA
}

// isFuncParamList reports whether the innermost unmatched `(` or `{` opens a func
// declaration's input list or trigger list.
func isFuncParamList(tokens, all []antlr.Token) bool {
	parenDepth, braceDepth := 0, 0
	for i, token := range slices.Backward(tokens) {
		switch token.GetTokenType() {
		case parser.ArcLexerRPAREN:
			parenDepth++
		case parser.ArcLexerLPAREN:
			if parenDepth > 0 {
				parenDepth--
			} else {
				return isInputListParen(tokens, i)
			}
		case parser.ArcLexerRBRACE:
			braceDepth++
		case parser.ArcLexerLBRACE:
			if braceDepth > 0 {
				braceDepth--
			} else {
				return isTriggerListBrace(tokens, all, i)
			}
		}
	}
	return false
}

func isInputListParen(tokens []antlr.Token, i int) bool {
	if i < 2 || tokens[i-1].GetTokenType() != parser.ArcLexerIDENTIFIER {
		return false
	}
	switch tokens[i-2].GetTokenType() {
	case parser.ArcLexerFUNC, parser.ArcLexerSTAGE, parser.ArcLexerSEQUENCE:
		return true
	}
	return false
}

// isTriggerListBrace matches the `{` after a func declaration's input list. On the
// cursor's line it is a trigger list. On an earlier line it is one only when a body
// follows its closing brace, so an unfinished body is not a param list.
func isTriggerListBrace(tokens, all []antlr.Token, i int) bool {
	if i < 1 || tokens[i-1].GetTokenType() != parser.ArcLexerRPAREN {
		return false
	}
	depth := 0
	for j := i - 1; j >= 0; j-- {
		switch tokens[j].GetTokenType() {
		case parser.ArcLexerRPAREN:
			depth++
		case parser.ArcLexerLPAREN:
			depth--
			if depth == 0 {
				if !isInputListParen(tokens, j) ||
					tokens[j-2].GetTokenType() != parser.ArcLexerFUNC {
					return false
				}
				return tokens[i].GetLine() == tokens[len(tokens)-1].GetLine() ||
					bodyFollowsBlock(all, i)
			}
		}
	}
	return false
}

// bodyFollowsBlock reports whether the brace block opened at all[i] closes and a body
// follows it: a `{`, an output type then `{`, or a multi-output list then `{`.
func bodyFollowsBlock(all []antlr.Token, i int) bool {
	j := matchingClose(all, i, parser.ArcLexerLBRACE, parser.ArcLexerRBRACE)
	if j < 0 {
		return false
	}
	j++
	if j < len(all) && all[j].GetTokenType() == parser.ArcLexerLPAREN {
		j = matchingClose(all, j, parser.ArcLexerLPAREN, parser.ArcLexerRPAREN)
		if j < 0 {
			return false
		}
		j++
	} else {
		for j < len(all) && isTypeToken(all[j].GetTokenType()) {
			j++
		}
	}
	return j < len(all) && all[j].GetTokenType() == parser.ArcLexerLBRACE
}

func matchingClose(tokens []antlr.Token, i, open, closing int) int {
	depth := 0
	for j := i; j < len(tokens); j++ {
		switch tokens[j].GetTokenType() {
		case open:
			depth++
		case closing:
			depth--
			if depth == 0 {
				return j
			}
		}
	}
	return -1
}

func isTypeToken(tokenType int) bool {
	switch tokenType {
	case parser.ArcLexerI8, parser.ArcLexerI16, parser.ArcLexerI32, parser.ArcLexerI64,
		parser.ArcLexerU8, parser.ArcLexerU16, parser.ArcLexerU32, parser.ArcLexerU64,
		parser.ArcLexerF32, parser.ArcLexerF64, parser.ArcLexerSTR,
		parser.ArcLexerBOOL, parser.ArcLexerSERIES, parser.ArcLexerCHAN:
		return true
	}
	return false
}

func isExpressionContext(tokens []antlr.Token, lastToken antlr.Token) bool {
	tokenType := lastToken.GetTokenType()
	if tokenType == parser.ArcLexerCOMMA {
		return isExpressionLevelComma(tokens)
	}
	switch tokenType {
	case parser.ArcLexerDECLARE,
		parser.ArcLexerSTATE_DECLARE,
		parser.ArcLexerASSIGN,
		parser.ArcLexerPLUS_ASSIGN,
		parser.ArcLexerMINUS_ASSIGN,
		parser.ArcLexerSTAR_ASSIGN,
		parser.ArcLexerSLASH_ASSIGN,
		parser.ArcLexerPERCENT_ASSIGN,
		parser.ArcLexerPLUS,
		parser.ArcLexerMINUS,
		parser.ArcLexerSTAR,
		parser.ArcLexerSLASH,
		parser.ArcLexerPERCENT,
		parser.ArcLexerCARET,
		parser.ArcLexerEQ,
		parser.ArcLexerNEQ,
		parser.ArcLexerLT,
		parser.ArcLexerGT,
		parser.ArcLexerLEQ,
		parser.ArcLexerGEQ,
		parser.ArcLexerAND,
		parser.ArcLexerOR,
		parser.ArcLexerNOT,
		parser.ArcLexerLPAREN,
		parser.ArcLexerLBRACKET,
		parser.ArcLexerRETURN:
		return true
	}
	return false
}

// isExpressionLevelComma reports whether the innermost unmatched opening delimiter
// before the end of tokens is `(` or `[`, so the trailing comma separates arguments,
// parameters, or array elements. It returns false for `{` (a body block) or no
// unmatched opening, where the comma separates statements.
func isExpressionLevelComma(tokens []antlr.Token) bool {
	parenDepth, bracketDepth, braceDepth := 0, 0, 0
	for _, token := range slices.Backward(tokens) {
		switch token.GetTokenType() {
		case parser.ArcLexerRPAREN:
			parenDepth++
		case parser.ArcLexerLPAREN:
			if parenDepth > 0 {
				parenDepth--
			} else {
				return braceDepth == 0
			}
		case parser.ArcLexerRBRACKET:
			bracketDepth++
		case parser.ArcLexerLBRACKET:
			if bracketDepth > 0 {
				bracketDepth--
			} else {
				return braceDepth == 0
			}
		case parser.ArcLexerRBRACE:
			braceDepth++
		case parser.ArcLexerLBRACE:
			if braceDepth > 0 {
				braceDepth--
			} else {
				return false
			}
		}
	}
	return false
}

// isSameLineAfterOpenBrace reports whether the last token is an opening brace on the
// cursor's line. It suppresses completions right after the `{` of a func, sequence, or
// stage body until the cursor moves to the next line.
func isSameLineAfterOpenBrace(lastToken antlr.Token, pos protocol.Position) bool {
	if lastToken.GetTokenType() != parser.ArcLexerLBRACE {
		return false
	}
	cursorLine := int(pos.Line) + 1
	return cursorLine == lastToken.GetLine()
}

func isStatementStartContext(
	tokens []antlr.Token,
	lastToken antlr.Token,
	pos protocol.Position,
) bool {
	tokenType := lastToken.GetTokenType()
	lastLine := lastToken.GetLine()
	cursorLine := int(pos.Line) + 1
	if tokenType == parser.ArcLexerLBRACE {
		return cursorLine > lastLine
	}
	// A comma at statement level (not inside a call, parameter list, or array literal)
	// ends the preceding statement, so the next position starts a new statement. Unlike
	// `{`, a comma closes, so completions need no wait for a new line.
	if tokenType == parser.ArcLexerCOMMA {
		return !isExpressionLevelComma(tokens)
	}
	if len(tokens) == 0 {
		return true
	}
	if cursorLine > lastLine {
		switch tokenType {
		case parser.ArcLexerRBRACE,
			parser.ArcLexerRPAREN,
			parser.ArcLexerRBRACKET,
			parser.ArcLexerIDENTIFIER,
			parser.ArcLexerCHANNEL_PATH,
			parser.ArcLexerINTEGER_LITERAL,
			parser.ArcLexerFLOAT_LITERAL,
			parser.ArcLexerSTR_LITERAL,
			parser.ArcLexerSTR_LITERAL_MULTI:
			return true
		}
	}
	return false
}

// isAuthorityEntryContext checks if the cursor is inside an authority(...) block.
func isAuthorityEntryContext(tokens []antlr.Token) bool {
	parenDepth := 0
	for i, token := range slices.Backward(tokens) {
		tokenType := token.GetTokenType()
		switch tokenType {
		case parser.ArcLexerRPAREN:
			parenDepth++
		case parser.ArcLexerLPAREN:
			if parenDepth > 0 {
				parenDepth--
			} else {
				return i > 0 && tokens[i-1].GetTokenType() == parser.ArcLexerAUTHORITY
			}
		}
	}
	return false
}

// extractAuthorityExistingChannels returns channel names already listed in the
// authority block before the cursor position.
func extractAuthorityExistingChannels(
	content string,
	pos protocol.Position,
	cfg parser.Config,
) []string {
	tokens := tokenizeContent(content, cfg)
	tokensBeforeCursor := getTokensBeforeCursor(tokens, pos)
	parenDepth := 0
	parenIdx := -1
	for i, t := range slices.Backward(tokensBeforeCursor) {
		tokenType := t.GetTokenType()
		switch tokenType {
		case parser.ArcLexerRPAREN:
			parenDepth++
		case parser.ArcLexerLPAREN:
			if parenDepth > 0 {
				parenDepth--
			} else {
				parenIdx = i
			}
		}
		if parenIdx >= 0 {
			break
		}
	}
	if parenIdx < 0 {
		return nil
	}
	// Collect identifiers inside the block — these are channel names in entries
	// like `valve 100`.
	var existing []string
	for _, t := range tokensBeforeCursor[parenIdx+1:] {
		switch t.GetTokenType() {
		case parser.ArcLexerIDENTIFIER:
			existing = append(existing, t.GetText())
		case parser.ArcLexerCHANNEL_PATH:
			existing = append(existing, parser.QuotedName(t.GetText()).String())
		}
	}
	return existing
}

func detectInputContext(tokens []antlr.Token) CompletionContext {
	result := findInputParen(tokens)
	if result == nil {
		return ContextUnknown
	}
	lastToken := tokens[len(tokens)-1]
	lastTokenType := lastToken.GetTokenType()
	if lastTokenType == parser.ArcLexerASSIGN {
		return ContextInputParamValue
	}
	if lastTokenType == parser.ArcLexerLPAREN ||
		lastTokenType == parser.ArcLexerCOMMA ||
		lastTokenType == parser.ArcLexerIDENTIFIER {
		return ContextInputParamName
	}
	return ContextUnknown
}

// nestingKind represents the kind of nesting context the cursor is in.
type nestingKind int

const (
	nestingTopLevel     nestingKind = iota
	nestingFunction                 // inside func body, if block, etc.
	nestingSequenceBody             // inside sequence body (only stage declarations)
	nestingStageBody                // inside stage body (flow statements)
)

// detectNesting walks the tokens before the cursor and returns the innermost nesting
// context. It tracks SEQUENCE, STAGE, and FUNC keywords followed by braces, and treats
// any other brace (if blocks, etc.) as function-level nesting.
func detectNesting(tokens []antlr.Token) nestingKind {
	type frame struct{ kind nestingKind }
	var stack []frame
	for i := 0; i < len(tokens); i++ {
		tt := tokens[i].GetTokenType()
		switch tt {
		case parser.ArcLexerSEQUENCE, parser.ArcLexerSTAGE:
			kind := nestingSequenceBody
			if tt == parser.ArcLexerSTAGE {
				kind = nestingStageBody
			}
			j := i + 1
			if j < len(tokens) &&
				tokens[j].GetTokenType() == parser.ArcLexerIDENTIFIER {
				j++
			}
			if j < len(tokens) && tokens[j].GetTokenType() == parser.ArcLexerLPAREN {
				j = matchingClose(
					tokens,
					j,
					parser.ArcLexerLPAREN,
					parser.ArcLexerRPAREN,
				) + 1
			}
			if j > 0 && j < len(tokens) &&
				tokens[j].GetTokenType() == parser.ArcLexerLBRACE {
				stack = append(stack, frame{kind: kind})
				i = j
			}
		case parser.ArcLexerLBRACE:
			// A routing table's entries are flow statements of the enclosing body.
			kind := nestingFunction
			if i > 0 && isArrow(tokens[i-1]) {
				kind = nestingTopLevel
				if len(stack) > 0 {
					kind = stack[len(stack)-1].kind
				}
			}
			stack = append(stack, frame{kind: kind})
		case parser.ArcLexerRBRACE:
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
		}
	}
	if len(stack) == 0 {
		return nestingTopLevel
	}
	return stack[len(stack)-1].kind
}

func isArrow(t antlr.Token) bool {
	tt := t.GetTokenType()
	return tt == parser.ArcLexerARROW || tt == parser.ArcLexerTRANSITION
}

func extractInputContext(
	content string,
	pos protocol.Position,
	cfg parser.Config,
) *inputContextInfo {
	tokens := tokenizeContent(content, cfg)
	tokensBeforeCursor := getTokensBeforeCursor(tokens, pos)
	result := findInputParen(tokensBeforeCursor)
	if result == nil {
		return nil
	}
	info := &inputContextInfo{
		functionName:   result.functionName,
		existingParams: []string{},
	}
	for i := result.parenIndex + 1; i < len(tokensBeforeCursor); i++ {
		t := tokensBeforeCursor[i]
		if t.GetTokenType() == parser.ArcLexerIDENTIFIER {
			if i+1 < len(tokensBeforeCursor) &&
				tokensBeforeCursor[i+1].GetTokenType() == parser.ArcLexerASSIGN {
				info.existingParams = append(info.existingParams, t.GetText())
			}
		}
	}
	lastToken := tokensBeforeCursor[len(tokensBeforeCursor)-1]
	if lastToken.GetTokenType() == parser.ArcLexerASSIGN &&
		len(tokensBeforeCursor) >= 2 {
		prevToken := tokensBeforeCursor[len(tokensBeforeCursor)-2]
		if prevToken.GetTokenType() == parser.ArcLexerIDENTIFIER {
			info.currentParamName = prevToken.GetText()
		}
	}
	return info
}
