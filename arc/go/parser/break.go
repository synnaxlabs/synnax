// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package parser

import (
	"strings"

	"github.com/antlr4-go/antlr/v4"
	"github.com/synnaxlabs/arc/analyzer/codes"
	"github.com/synnaxlabs/x/diagnostics"
	"go.lsp.dev/protocol"
)

// markWriteBreaks separates each write of a function body that starts a line with '-'
// or '[' from the line above, which could else continue into it: `f()` and then
// `-1 -> cmd`. It gives the type WRITE_BREAK to the hidden token before the write, so
// no other token moves. It reports whether it marked one.
func markWriteBreaks(tokens []antlr.Token) (marked bool) {
	visible := make([]int, 0, len(tokens))
	for i, t := range tokens {
		if t.GetChannel() == antlr.TokenDefaultChannel {
			visible = append(visible, i)
		}
	}
	var (
		// open holds, for each open bracket, whether it is the brace of a function.
		open []bool
		// header is true from `func` until a token that no function header holds.
		header bool
	)
	for i, at := range visible {
		inFunc := len(open) > 0 && open[len(open)-1]
		t := tokens[at]
		switch t.GetTokenType() {
		case ArcLexerFUNC:
			header = true
		case ArcLexerARROW, ArcLexerTRANSITION, ArcLexerDECLARE, ArcLexerSTATE_DECLARE,
			ArcLexerSTAGE, ArcLexerSEQUENCE, ArcLexerSTRUCT:
			header = header && len(open) > 0
		case ArcLexerLBRACE:
			// A block that is parsed alone starts with its brace.
			open = append(open, inFunc || i == 0 || header && len(open) == 0)
		case ArcLexerLPAREN, ArcParserCALL_LPAREN, ArcParserSTRUCT_LBRACE:
			open = append(open, false)
		case ArcLexerRBRACE, ArcLexerRPAREN, ArcLexerRBRACKET:
			open = open[:max(len(open)-1, 0)]
		case ArcLexerMINUS, ArcLexerLBRACKET:
			if inFunc && endsStatement(tokens[visible[i-1]].GetTokenType()) &&
				startsLine(tokens, visible, i) && isWrite(tokens, visible, i) {
				tokens[at-1] = writeBreak(tokens[at-1])
				marked = true
			}
			if t.GetTokenType() == ArcLexerLBRACKET {
				open = append(open, false)
			}
		}
	}
	return marked
}

// splitValues returns an error for each write under a WRITE_BREAK in node when the
// statement above is a value and no call. That statement has no effect, so the two
// lines look like one value: `a` and then `- b -> cmd`.
func splitValues(node antlr.Tree) diagnostics.Diagnostics {
	var diags diagnostics.Diagnostics
	children := node.GetChildren()
	if _, ok := node.(IBlockContext); ok {
		for i := 1; i+1 < len(children); i++ {
			leaf, ok := children[i].(antlr.TerminalNode)
			if !ok || leaf.GetSymbol().GetTokenType() != ArcParserWRITE_BREAK {
				continue
			}
			above, ok := children[i-1].(IStatementContext)
			if !ok || above.Expression() == nil || above.ARROW() != nil ||
				isCall(above.Expression()) {
				continue
			}
			if write, ok := children[i+1].(IStatementContext); ok {
				diags = append(diags, splitValue(above, write))
			}
		}
	}
	for _, child := range children {
		diags = append(diags, splitValues(child)...)
	}
	return diags
}

func splitValue(above, write IStatementContext) diagnostics.Diagnostic {
	insert := func(at protocol.Position, text string) protocol.TextEdit {
		return protocol.TextEdit{
			Range: protocol.Range{Start: at, End: at}, NewText: text,
		}
	}
	start, end := diagnostics.TokenStart(above.GetStart()),
		diagnostics.TokenEnd(above.GetStop())
	d := codes.Syntax.Atf(
		nil,
		"this value has no effect, and the '%s' on the next line starts a new write",
		write.GetStart().GetText(),
	).WithRange(start, end)
	if value, _, ok := ChannelWrite(write); ok {
		d = d.WithEdits(
			"Put the value of both lines in parentheses",
			insert(start, "("),
			insert(diagnostics.TokenEnd(value.GetStop()), ")"),
		)
	}
	return d
}

// isCall reports whether expr is only a call, such as `f(x)`.
func isCall(expr IExpressionContext) bool {
	postfix := getPostfixExpression(expr)
	if postfix == nil || postfix.GetChildCount() == 0 {
		return false
	}
	_, ok := postfix.GetChild(postfix.GetChildCount() - 1).(IFunctionCallSuffixContext)
	return ok
}

// writeBreak returns the hidden token t as a WRITE_BREAK that the parser reads.
func writeBreak(t antlr.Token) antlr.Token {
	marked := antlr.CommonTokenFactoryDEFAULT.Create(
		t.GetSource(),
		ArcParserWRITE_BREAK,
		"",
		antlr.TokenDefaultChannel,
		t.GetStart(),
		t.GetStop(),
		t.GetLine(),
		t.GetColumn(),
	)
	marked.SetTokenIndex(t.GetTokenIndex())
	return marked
}

// startsLine reports whether the visible token at i is the first of its line.
func startsLine(tokens []antlr.Token, visible []int, i int) bool {
	prev := tokens[visible[i-1]]
	return prev.GetLine()+strings.Count(prev.GetText(), "\n") <
		tokens[visible[i]].GetLine()
}

// isWrite reports whether the statement that starts at the visible token at i is a
// write: an expression and then '->'.
func isWrite(tokens []antlr.Token, visible []int, i int) bool {
	depth := 0
	for j := i; j < len(visible); j++ {
		kind := tokens[visible[j]].GetTokenType()
		if depth == 0 && j > i {
			if kind == ArcLexerARROW {
				return true
			}
			if startsLine(tokens, visible, j) &&
				endsStatement(tokens[visible[j-1]].GetTokenType()) &&
				!continuesLine(kind) {
				return false
			}
		}
		switch kind {
		case ArcLexerLPAREN, ArcParserCALL_LPAREN, ArcLexerLBRACKET,
			ArcParserSTRUCT_LBRACE:
			depth++
		case ArcLexerRPAREN, ArcLexerRBRACKET:
			depth--
		case ArcLexerRBRACE:
			// Only a struct value holds a brace in an expression.
			if depth == 0 {
				return false
			}
			depth--
		case ArcLexerLBRACE, ArcLexerDECLARE, ArcLexerSTATE_DECLARE:
			return false
		}
		if depth < 0 {
			return false
		}
	}
	return false
}

// endsStatement reports whether a statement can end with a token of the type kind, or
// start after it.
func endsStatement(kind int) bool {
	switch kind {
	case ArcLexerIDENTIFIER, ArcLexerCHANNEL_PATH, ArcLexerINTEGER_LITERAL,
		ArcLexerFLOAT_LITERAL, ArcLexerSTR_LITERAL, ArcLexerSTR_LITERAL_MULTI,
		ArcLexerTRUE, ArcLexerFALSE, ArcLexerRPAREN, ArcLexerRBRACKET, ArcLexerRBRACE,
		ArcLexerLBRACE, ArcLexerRETURN, ArcLexerBREAK, ArcLexerCONTINUE:
		return true
	}
	return false
}

// continuesLine reports whether a token of the type kind at the start of a line always
// continues the expression above it.
func continuesLine(kind int) bool {
	switch kind {
	case ArcLexerPLUS, ArcLexerSTAR, ArcLexerSLASH, ArcLexerPERCENT, ArcLexerCARET,
		ArcLexerEQ, ArcLexerNEQ, ArcLexerLT, ArcLexerGT, ArcLexerLEQ, ArcLexerGEQ,
		ArcLexerAND, ArcLexerOR, ArcLexerDOT:
		return true
	}
	return false
}
