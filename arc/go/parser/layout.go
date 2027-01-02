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
	"fmt"
	"slices"
	"strings"
	"unicode"

	"github.com/antlr4-go/antlr/v4"
	"github.com/synnaxlabs/arc/analyzer/codes"
	"github.com/synnaxlabs/x/diagnostics"
	"go.lsp.dev/protocol"
)

// layoutRule is a rule on the lines of a program.
type layoutRule uint8

const (
	// ruleLeading is a line that starts with an operator.
	ruleLeading layoutRule = iota + 1
	// ruleTrailing is a line outside brackets that ends with an operator.
	ruleTrailing
	// ruleBracket is a line in brackets that ends with no operator and no comma.
	ruleBracket
	// ruleBrace is a '{' or an else on a line of its own.
	ruleBrace
	// ruleItems are two items on one line.
	ruleItems
	// ruleComma is a comma between two items.
	ruleComma
	// ruleValue is a line of a function or a stage that is only a value.
	ruleValue
	// ruleSplit is any other item that a line end splits, such as a return.
	ruleSplit
)

// edit replaces the runes [start, end) of a source with text.
type edit struct {
	start, end int
	text       string
}

// violation is a break of a layout rule at a token, and the edits that repair it.
type violation struct {
	rule  layoutRule
	at    antlr.Token
	edits []edit
	// next is the start of the item on the next line, when '-' or '[' starts that line.
	next antlr.Token
	// stage is true for a value in a stage.
	stage bool
	// path is true for two items that can be one channel path with a space in it, so a
	// line break between them can be wrong.
	path bool
}

// lineStarts holds the offset of the first rune of each line of a source, in order.
type lineStarts []int

func newLineStarts(source []rune) lineStarts {
	starts := lineStarts{0}
	for i, r := range source {
		if r == '\n' {
			starts = append(starts, i+1)
		}
	}
	return starts
}

// at returns the line and the column of the offset i. Both count from 0.
func (s lineStarts) at(i int) (line, column int) {
	line, found := slices.BinarySearch(s, i)
	if !found {
		line--
	}
	return line, i - s[line]
}

// layout checks the lines of a tree that was read with no regard to line ends.
type layout struct {
	source []rune
	tokens []antlr.Token
	lines  lineStarts
	// wrapper is the '{' that WrapBlock puts before a body, which no edit can move.
	wrapper antlr.Token
	found   []violation
}

// checkLayout returns each break of a layout rule in tree, in order. held is true for
// an expression that brackets hold, such as a placeholder of a format string. wrapped
// is true for a block that WrapBlock made.
func checkLayout(
	tree antlr.Tree,
	source []rune,
	tokens []antlr.Token,
	held, wrapped bool,
) []violation {
	l := &layout{source: source, tokens: tokens, lines: newLineStarts(source)}
	switch n := tree.(type) {
	case IProgramContext:
		l.container(n)
	case IBlockContext:
		if wrapped {
			l.wrapper = n.GetStart()
		}
		l.container(n)
	case antlr.ParserRuleContext:
		w := walker{layout: l, item: n}
		if held {
			w.depth = 1
		}
		w.walk(n)
	}
	return l.found
}

// joined returns found with the edits of free, the violations of the same source read
// with free lines, that join each lone value with the line that it belongs to. With no
// found it returns free.
func joined(found, free []violation) []violation {
	if len(found) == 0 {
		return free
	}
	// leading holds the edits for each line that starts with an operator, by offset.
	leading := make(map[int][]edit)
	for _, f := range free {
		if f.rule == ruleLeading {
			leading[f.at.GetStart()] = f.edits
		}
	}
	for i, v := range found {
		if v.rule != ruleValue {
			continue
		}
		edits, ok := leading[v.at.GetStart()]
		if !ok && v.next != nil {
			edits, ok = leading[v.next.GetStart()]
		}
		if ok {
			found[i].edits = edits
		}
	}
	return found
}

// layoutDiagnostics returns the error of each of found, with its edits as a quick fix.
func layoutDiagnostics(
	found []violation,
	source []rune,
	position Position,
) *diagnostics.Diagnostics {
	lines := newLineStarts(source)
	place := func(i int) protocol.Position {
		line, column := lines.at(i)
		if position != nil {
			line, column = position(i)
			line--
		}
		return protocol.Position{Line: uint32(line), Character: uint32(column)}
	}
	diags := make(diagnostics.Diagnostics, 0, len(found))
	for _, v := range found {
		kind, title := v.describe()
		d := kind.At(nil)
		if detail := v.detail(); detail != "" {
			d = kind.Atf(nil, "%s", detail)
		}
		if v.stage {
			d = d.WithNote(codes.UnusedStageValueNote)
		}
		d = d.WithRange(place(v.at.GetStart()), place(v.at.GetStop()+1))
		if len(v.edits) > 0 && !v.path {
			edits := make([]protocol.TextEdit, len(v.edits))
			for i, e := range v.edits {
				edits[i] = protocol.TextEdit{
					Range:   protocol.Range{Start: place(e.start), End: place(e.end)},
					NewText: e.text,
				}
			}
			d = d.WithEdits(title, edits...)
		}
		diags.Add(d)
	}
	return &diags
}

// describe returns the kind of v and the title of its quick fix.
func (v violation) describe() (diagnostics.Kind, string) {
	switch v.rule {
	case ruleItems:
		return codes.SharedLine, "Put each one on its own line"
	case ruleComma:
		return codes.SharedLine, "Remove the comma"
	case ruleValue:
		return codes.UnusedValue, "Join the two lines into one value"
	case ruleBracket:
		return codes.LineBreak, "Move the line break"
	case ruleLeading, ruleTrailing, ruleBrace, ruleSplit:
		if len(v.edits) > 0 && strings.HasSuffix(v.edits[0].text, "(") {
			return codes.LineBreak, "Put the value in parentheses"
		}
		return codes.LineBreak, "Join the lines"
	default:
		panic(fmt.Sprintf("[parser] unknown layout rule %d", v.rule))
	}
}

// detail returns what v is about, or "" when its kind tells all.
func (v violation) detail() string {
	text := v.at.GetText()
	switch v.rule {
	case ruleLeading:
		return "a line cannot start with '" + text + "'"
	case ruleTrailing:
		return "a line outside brackets cannot end with an operator"
	case ruleBracket:
		return "in brackets, a line can end only after an operator, a comma, or the " +
			"open bracket"
	case ruleBrace:
		return "'" + text + "' must be on the line above"
	case ruleComma:
		return "a comma does not separate two lines"
	case ruleItems, ruleValue, ruleSplit:
		return ""
	default:
		panic(fmt.Sprintf("[parser] unknown layout rule %d", v.rule))
	}
}

func (l *layout) add(rule layoutRule, at antlr.Token, edits ...edit) {
	l.found = append(l.found, violation{rule: rule, at: at, edits: edits})
}

// container checks the items of node, a program, a body, or a block.
func (l *layout) container(node antlr.ParserRuleContext) {
	var (
		items      []antlr.ParserRuleContext
		open, last antlr.Token
		// value is the index in found of the lone value above a LINE_END, or -1.
		value = -1
		// split is the index in found of the second item, when it shares a line with
		// the first, or -1.
		split = -1
	)
	for _, child := range node.GetChildren() {
		if leaf, ok := child.(antlr.TerminalNode); ok {
			switch t := leaf.GetSymbol(); t.GetTokenType() {
			case ArcLexerLBRACE:
				if t != l.wrapper {
					open = t
				}
			case ArcParserLINE_END:
				continue
			case ArcLexerCOMMA:
				l.add(ruleComma, t, edit{t.GetStart(), t.GetStop() + 1, ""})
			}
			continue
		}
		item, ok := child.(antlr.ParserRuleContext)
		if !ok {
			continue
		}
		if value >= 0 {
			if kind := item.GetStart().GetTokenType(); kind == ArcLexerMINUS ||
				kind == ArcLexerLBRACKET {
				l.found[value].next = item.GetStart()
			}
			value = -1
		}
		if last != nil && item.GetStart().GetLine() == endLine(last) {
			if len(items) == 1 {
				split = len(l.found)
			}
			l.shared(items, item, open)
		}
		items, last = append(items, item), item.GetStop()
		w := walker{layout: l, item: item}
		w.walk(item)
		if l.unused(item) {
			value = len(l.found) - 1
		}
	}
	if open != nil && split >= 0 && items[0].GetStart().GetLine() == open.GetLine() {
		l.leaveBraces(&l.found[split], node, items[0], open, last)
	}
}

// shared adds the violation of item, which shares a line with the last of items. open
// is the brace before them, or nil.
func (l *layout) shared(
	items []antlr.ParserRuleContext,
	item antlr.ParserRuleContext,
	open antlr.Token,
) {
	l.add(ruleItems, item.GetStart(), l.breakAt(
		item.GetStart().GetStart(), l.indent(items[0].GetStart(), open),
	))
	above := items[len(items)-1]
	l.found[len(l.found)-1].path = (itemValue(above) != nil || itemValue(item) != nil) &&
		l.spaced(above.GetStop().GetStop(), item.GetStart().GetStart())
}

// spaced reports whether only spaces are between the words that end at the offset end
// and start at the offset start, as in a path with a space in it.
func (l *layout) spaced(end, start int) bool {
	if !isWordRune(l.source[end]) || !isWordRune(l.source[start]) {
		return false
	}
	for i := end + 1; i < start; i++ {
		if !l.isSpace(i) {
			return false
		}
	}
	return true
}

func isWordRune(r rune) bool {
	return r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r)
}

// unused adds the violation of item when item is only a value, and reports whether it
// did. The analyzer reports a name alone in a stage, since it can name a sequence.
func (l *layout) unused(item antlr.ParserRuleContext) bool {
	value, stage := loneValue(item), InStage(item)
	if value == nil || stage && ExpressionName(value).Head != "" {
		return false
	}
	l.add(ruleValue, item.GetStart())
	l.found[len(l.found)-1].stage = stage
	return true
}

// leaveBraces adds the edits to v that move first and last, the first item and the last
// token of node, off the lines of its braces. open is the open brace.
func (l *layout) leaveBraces(
	v *violation,
	node, first antlr.ParserRuleContext,
	open, last antlr.Token,
) {
	at := open.GetStop() + 1
	for l.isSpace(at) {
		at++
	}
	v.edits = append(v.edits, l.breakAt(at, l.indent(first.GetStart(), open)))
	if end := node.GetStop(); end.GetLine() == endLine(last) {
		v.edits = append(v.edits, l.breakAt(end.GetStart(), l.lineIndent(open)))
	}
}

// breakAt starts a line with indent at the offset at, in place of the spaces before it.
// A comment before at stays on the line above.
func (l *layout) breakAt(at int, indent string) edit {
	start := at
	for start > 0 && l.isSpace(start-1) {
		start--
	}
	return edit{start, at, "\n" + indent}
}

// isSpace reports whether a space or a tab is at the offset at.
func (l *layout) isSpace(at int) bool {
	return l.source[at] == ' ' || l.source[at] == '\t'
}

// indent returns the indent of an item beside first in the braces that open.
func (l *layout) indent(first, open antlr.Token) string {
	if open == nil || first.GetLine() != open.GetLine() {
		return l.lineIndent(first)
	}
	return l.lineIndent(open) + "    "
}

// lineIndent returns the whitespace that starts the line of t.
func (l *layout) lineIndent(t antlr.Token) string {
	line, _ := l.lines.at(t.GetStart())
	start := l.lines[line]
	end := start
	for l.isSpace(end) {
		end++
	}
	return string(l.source[start:end])
}

// walker checks the line ends in one item.
type walker struct {
	*layout
	item antlr.ParserRuleContext
	prev antlr.Token
	// depth counts the open brackets.
	depth int
	// free is true in the parentheses of an import or an authority block, where each
	// line is an entry.
	free bool
	// value is the outermost expression that no bracket holds.
	value IExpressionContext
	// wrapped is the index in found of the violation that puts value in parentheses, or
	// -1.
	wrapped int
}

func (w *walker) walk(node antlr.Tree) {
	switch n := node.(type) {
	case antlr.TerminalNode:
		w.token(n.GetSymbol())
		return
	case IBlockContext:
		w.braces(n)
		return
	case IBodyContext:
		w.braces(n)
		return
	case IAuthorityBlockContext, IImportStatementContext:
		w.free = true
	case IExpressionContext:
		if w.value == nil && w.depth == 0 {
			w.value, w.wrapped = n, -1
			defer func() { w.value = nil }()
		}
	}
	for _, child := range node.GetChildren() {
		w.walk(child)
	}
}

// braces checks the items of node, a block or a body, and the line end before it.
func (w *walker) braces(node antlr.ParserRuleContext) {
	w.lineEnd(node.GetStart(), ruleBrace)
	w.container(node)
	w.prev = node.GetStop()
}

func (w *walker) token(t antlr.Token) {
	closes := false
	switch t.GetTokenType() {
	case ArcLexerRPAREN, ArcLexerRBRACKET, ArcLexerRBRACE:
		closes = true
	}
	if !closes {
		rule := ruleSplit
		if t.GetTokenType() == ArcLexerELSE {
			rule = ruleBrace
		}
		w.lineEnd(t, rule)
	}
	switch t.GetTokenType() {
	case ArcLexerLPAREN,
		ArcParserCALL_LPAREN,
		ArcLexerLBRACKET,
		ArcParserINDEX_LBRACKET,
		ArcParserSTRUCT_LBRACE,
		ArcLexerLBRACE:
		w.depth++
	}
	if closes {
		w.depth--
	}
	w.prev = t
}

// lineEnd checks the line end between the last token and t, if there is one. rule is
// the rule for a line end at which no operator stands.
func (w *walker) lineEnd(t antlr.Token, rule layoutRule) {
	if w.prev == nil || endLine(w.prev) == t.GetLine() {
		return
	}
	after, before := isOperator(w.prev.GetTokenType()), isOperator(t.GetTokenType())
	if w.depth > 0 {
		if w.free || after || opensList(w.prev.GetTokenType()) {
			return
		}
		w.add(ruleBracket, t, w.up(t)...)
		return
	}
	arrow := isArrow(w.prev.GetTokenType()) || isArrow(t.GetTokenType())
	switch {
	case rule == ruleBrace:
	case before || t.GetTokenType() == ArcLexerLBRACKET:
		rule = ruleLeading
	case after:
		rule = ruleTrailing
	}
	// Parentheses would make a call that is split at a dot a value.
	dot := w.prev.GetTokenType() == ArcLexerDOT || t.GetTokenType() == ArcLexerDOT
	if arrow || dot || w.value == nil || rule == ruleBrace {
		w.add(rule, t, w.join(t)...)
		return
	}
	if w.wrapped < 0 {
		w.wrapped = len(w.found)
		w.add(rule, t, w.wrap(t)...)
	}
	if !after && w.prev.GetTokenIndex() >= w.value.GetStart().GetTokenIndex() {
		v := &w.found[w.wrapped]
		v.edits = append(v.edits, w.up(t)...)
	}
}

// wrap puts the value that t is in, in parentheses.
func (w *walker) wrap(t antlr.Token) []edit {
	at, open := w.value.GetStart().GetStart(), "("
	if t == w.value.GetStart() {
		at, open = w.prev.GetStop()+1, " ("
	}
	end := w.value.GetStop().GetStop() + 1
	return []edit{{at, at, open}, {end, end, ")"}}
}

// up moves t to the end of the line above, so that the line ends after it. It joins the
// lines when a line cannot end after t.
func (w *walker) up(t antlr.Token) []edit {
	kind := t.GetTokenType()
	if kind == ArcLexerDOT || !isOperator(kind) && kind != ArcLexerLBRACKET &&
		kind != ArcParserINDEX_LBRACKET {
		return w.join(t)
	}
	text := t.GetText()
	if isOperator(kind) && kind != ArcLexerCOMMA && kind != ArcLexerCOLON {
		text = " " + text
	}
	end := t.GetStop() + 1
	for end < len(w.source) && (w.source[end] == ' ' || w.source[end] == '\t') {
		end++
	}
	at := w.prev.GetStop() + 1
	return []edit{{at, at, text}, {t.GetStart(), end, ""}}
}

// join puts t on the line of the last token. A comment between the two moves to a line
// of its own above the item.
func (w *walker) join(t antlr.Token) []edit {
	space := " "
	if t.GetTokenType() == ArcLexerDOT || w.prev.GetTokenType() == ArcLexerDOT {
		space = ""
	}
	edits := []edit{{w.prev.GetStop() + 1, t.GetStart(), space}}
	var comments strings.Builder
	indent := w.lineIndent(w.item.GetStart())
	for _, c := range w.tokens[w.prev.GetTokenIndex()+1 : t.GetTokenIndex()] {
		switch c.GetTokenType() {
		case ArcLexerSINGLE_LINE_COMMENT, ArcLexerMULTI_LINE_COMMENT:
			comments.WriteString(c.GetText() + "\n" + indent)
		}
	}
	if comments.Len() > 0 {
		at := w.item.GetStart().GetStart()
		edits = append(edits, edit{at, at, comments.String()})
	}
	return edits
}

// endLine returns the line on which t ends.
func endLine(t antlr.Token) int {
	return t.GetLine() + strings.Count(t.GetText(), "\n")
}

func isArrow(kind int) bool {
	return kind == ArcLexerARROW || kind == ArcLexerTRANSITION
}

func opensList(kind int) bool {
	switch kind {
	case ArcLexerLPAREN,
		ArcParserCALL_LPAREN,
		ArcLexerLBRACKET,
		ArcParserINDEX_LBRACKET,
		ArcParserSTRUCT_LBRACE,
		ArcLexerLBRACE:
		return true
	}
	return false
}

// isOperator reports whether a token of the type kind needs an operand after it.
func isOperator(kind int) bool {
	switch kind {
	case ArcLexerPLUS, ArcLexerMINUS, ArcLexerSTAR, ArcLexerSLASH, ArcLexerPERCENT,
		ArcLexerCARET, ArcLexerEQ, ArcLexerNEQ, ArcLexerLT, ArcLexerGT, ArcLexerLEQ,
		ArcLexerGEQ, ArcLexerAND, ArcLexerOR, ArcLexerNOT, ArcLexerASSIGN,
		ArcLexerDECLARE, ArcLexerSTATE_DECLARE, ArcLexerPLUS_ASSIGN,
		ArcLexerMINUS_ASSIGN, ArcLexerSTAR_ASSIGN, ArcLexerSLASH_ASSIGN,
		ArcLexerPERCENT_ASSIGN, ArcLexerARROW, ArcLexerTRANSITION, ArcLexerCOMMA,
		ArcLexerCOLON, ArcLexerDOT:
		return true
	}
	return false
}

// applyEdits returns source with edits made. Of two edits at one place, a ")" comes
// first, since it ends the value above, and then the first in edits.
func applyEdits(source []rune, edits []edit) string {
	edits = slices.Clone(edits)
	slices.SortStableFunc(edits, func(a, b edit) int {
		if a.start == b.start && (a.text == ")") != (b.text == ")") {
			if a.text == ")" {
				return -1
			}
			return 1
		}
		return a.start - b.start
	})
	var (
		b    strings.Builder
		last int
	)
	for _, e := range edits {
		if e.start > last {
			b.WriteString(string(source[last:e.start]))
		}
		b.WriteString(e.text)
		last = max(last, e.end)
	}
	b.WriteString(string(source[last:]))
	return b.String()
}

// LoneValues returns each line of a function or a stage in tree that is only a value,
// and no call, in order.
func LoneValues(tree antlr.Tree) []IExpressionContext {
	if tree == nil {
		return nil
	}
	if value := loneValue(tree); value != nil {
		return []IExpressionContext{value}
	}
	var values []IExpressionContext
	for _, child := range tree.GetChildren() {
		values = append(values, LoneValues(child)...)
	}
	return values
}

// loneValue returns the value of item, a statement or an item of a stage, when item is
// only a value and no call, or nil. A value alone in a sequence is a step that waits.
func loneValue(item antlr.Tree) IExpressionContext {
	if _, ok := item.(IBodyItemContext); ok && !InStage(item) {
		return nil
	}
	return itemValue(item)
}

// itemValue returns the value of item when item is only a value and no call, or nil.
func itemValue(item antlr.Tree) IExpressionContext {
	var value IExpressionContext
	switch n := item.(type) {
	case IStatementContext:
		value = n.Expression()
	case IBodyItemContext:
		if single := n.SingleInvocation(); single != nil {
			value = single.Expression()
		}
	}
	if value == nil || IsCall(value) {
		return nil
	}
	return value
}

// IsCall reports whether expr is only a call, such as `f(x)`.
func IsCall(expr IExpressionContext) bool {
	postfix := getPostfixExpression(expr)
	if postfix == nil || postfix.GetChildCount() == 0 {
		return false
	}
	_, ok := postfix.GetChild(postfix.GetChildCount() - 1).(IFunctionCallSuffixContext)
	return ok
}
