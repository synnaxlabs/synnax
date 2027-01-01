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
	"strings"

	"github.com/antlr4-go/antlr/v4"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/x/set"
)

// LineMove moves the lines in [Start, End) to just before line Anchor, zero-based, and
// deletes the Blank lines directly above Start.
type LineMove struct {
	// Blank is the number of blank lines above Start to delete.
	Blank int
	// Start is the first line to move.
	Start int
	// End is the line after the last line to move.
	End int
	// Anchor is the line the moved lines go in front of.
	Anchor int
}

// DeclarationHoists returns the moves that put each late declaration of a sequence or
// stage body above its first step. The comments directly above an item and after it on
// its last line move with it. Unparsable content yields none, and so does a body whose
// items share a line with another item or a brace. A variable with a body in braces is
// a
// step and stays, and so is a variable of a sequence that copies a stage or sequence.
// imported reports that for a qualified name, and with a nil imported the moves of a
// sequence stop at such a name.
func DeclarationHoists(
	content string,
	imported func(parser.Name) bool,
	cfgs ...parser.Config,
) []LineMove {
	h, program := newHoister(content, imported, cfgs...)
	if program == nil {
		return nil
	}
	var moves []LineMove
	walk(program, func(node antlr.Tree) {
		if body, ok := node.(parser.IBodyContext); ok {
			moves = append(moves, h.bodyHoists(body)...)
		}
	})
	return moves
}

// SplitBodyLines returns content with a line break in front of each item and closing
// brace that shares a line, in each body that holds a late declaration. The line moves
// of DeclarationHoists then apply to that body. Unparsable content comes back as it is.
func SplitBodyLines(
	content string,
	imported func(parser.Name) bool,
	cfgs ...parser.Config,
) string {
	h, program := newHoister(content, imported, cfgs...)
	if program == nil {
		return content
	}
	breaks := make(set.Set[int])
	walk(program, func(node antlr.Tree) {
		body, ok := node.(parser.IBodyContext)
		if !ok {
			return
		}
		items := body.AllBodyItem()
		if !h.late(items) {
			return
		}
		last := body.LBRACE().GetSymbol().GetLine()
		for _, item := range items {
			if item.GetStart().GetLine() <= last {
				breaks.Add(item.GetStart().GetStart())
			}
			last = h.comments.lastLine(item) + 1
		}
		if stop := body.GetStop(); last >= stop.GetLine() {
			breaks.Add(stop.GetStart())
		}
	})
	if len(breaks) == 0 {
		return content
	}
	var (
		out    strings.Builder
		indent string
		inLead = true
	)
	for i, r := range []rune(content) {
		if breaks.Contains(i) {
			// A comma that separates two items of one line has no use at a line end.
			line := strings.TrimRight(strings.TrimRight(out.String(), " \t"), ",")
			out.Reset()
			out.WriteString(strings.TrimRight(line, " \t") + "\n" + indent)
		}
		switch {
		case r == '\n':
			indent, inLead = "", true
		case inLead && (r == ' ' || r == '\t'):
			indent += string(r)
		default:
			inLead = false
		}
		out.WriteRune(r)
	}
	return out.String()
}

// newHoister parses content and returns the hoister of its document. The program is
// nil when content does not parse.
func newHoister(
	content string,
	imported func(parser.Name) bool,
	cfgs ...parser.Config,
) (hoister, parser.IProgramContext) {
	program, diags := parser.Parse(content, cfgs...)
	if program == nil || (diags != nil && !diags.Ok()) {
		return hoister{}, nil
	}
	h := hoister{
		comments: lineComments(content, parser.ConfigOf(cfgs...)),
		lines:    SplitLines(content),
		bodies:   make(set.Set[string]),
		imported: imported,
	}
	for _, item := range program.AllTopLevelItem() {
		if d := parser.DeclarationOf(item); d != nil && d.IDENTIFIER() != nil {
			h.bodies.Add(d.IDENTIFIER().GetText())
		}
	}
	return h, program
}

// HoistDeclarations applies DeclarationHoists to content.
func HoistDeclarations(
	content string,
	imported func(parser.Name) bool,
	cfgs ...parser.Config,
) string {
	moves := DeclarationHoists(content, imported, cfgs...)
	if len(moves) == 0 {
		return content
	}
	lines := SplitLines(content)
	moved := make(set.Set[int])
	byAnchor := make(map[int][]string)
	for _, m := range moves {
		for i := m.Start - m.Blank; i < m.End; i++ {
			moved.Add(i)
		}
		byAnchor[m.Anchor] = append(byAnchor[m.Anchor], lines[m.Start:m.End]...)
	}
	out := make([]string, 0, len(lines))
	for i, line := range lines {
		out = append(out, byAnchor[i]...)
		if !moved.Contains(i) {
			out = append(out, line)
		}
	}
	return strings.Join(out, "\n")
}

// hoister finds the late declarations of one document.
type hoister struct {
	comments commentLines
	lines    []string
	// bodies holds the name of each top-level stage and sequence of the document.
	bodies   set.Set[string]
	imported func(parser.Name) bool
}

// bodyHoists returns one move per declaration that follows the body's first step. Each
// move deletes the blank lines above its declaration. When a step follows a run of
// declarations directly, the first blank gap in the run stays: it separates that step
// from the one before the run.
func (h hoister) bodyHoists(body parser.IBodyContext) []LineMove {
	items := body.AllBodyItem()
	if !onSeparateLines(body, items, h.comments) {
		return nil
	}
	closing := body.GetStop().GetLine() - 1
	anchor := -1
	keepGap := false
	var moves []LineMove
	for k, item := range items {
		start := h.comments.leadingLine(item.GetStart().GetLine() - 1)
		step, known := h.isStep(item)
		if !known {
			// A move across this line can change the order of the steps.
			return moves
		}
		if step {
			if anchor < 0 {
				anchor = start
			}
			continue
		}
		if anchor < 0 {
			continue
		}
		blank := 0
		for start-blank-1 > anchor && isBlank(h.lines[start-blank-1]) {
			blank++
		}
		if prev, _ := h.isStep(items[k-1]); prev {
			after := h.runEnd(items[k:])
			keepGap = after < closing && !isBlank(h.lines[after])
		}
		if keepGap && blank > 0 {
			blank = 0
			keepGap = false
		}
		moves = append(moves, LineMove{
			Blank:  blank,
			Start:  start,
			End:    h.comments.lastLine(item) + 1,
			Anchor: anchor,
		})
	}
	return moves
}

// late reports whether a declaration of items follows a step, up to the first item that
// only its module can show to be a step.
func (h hoister) late(items []parser.IBodyItemContext) bool {
	seen := false
	for _, item := range items {
		step, known := h.isStep(item)
		if !known {
			return false
		}
		if !step && seen {
			return true
		}
		seen = seen || step
	}
	return false
}

// isStep reports whether item is a step of its body and not a declaration that
// moves. known is false for a call that only its module can show to be a step.
func (h hoister) isStep(item parser.IBodyItemContext) (step, known bool) {
	decl := item.VariableDeclaration()
	if decl == nil {
		return true, true
	}
	local := decl.LocalVariable()
	if local == nil || local.Type_() != nil {
		return false, true
	}
	// The lines of a body move with the hoists of that body, so the body stays.
	if local.VariableBody() != nil {
		return true, true
	}
	if !parser.InSequence(decl) {
		return false, true
	}
	name, call := parser.ExpressionCall(local.Expression())
	switch {
	case call == nil:
		return false, true
	case name.Tail == "":
		return h.bodies.Contains(name.Head), true
	case h.imported == nil:
		return false, false
	}
	return h.imported(name), true
}

// runEnd returns the line after the declarations at the front of items.
func (h hoister) runEnd(items []parser.IBodyItemContext) int {
	end := 0
	for _, item := range items {
		if step, known := h.isStep(item); step || !known {
			break
		}
		end = h.comments.lastLine(item) + 1
	}
	return end
}

func isBlank(line string) bool { return strings.TrimSpace(line) == "" }

// commentLines holds the zero-based lines of a document's comments.
type commentLines struct {
	// own maps the last line of each comment with no code on its lines to its first.
	own map[int]int
	// trailing maps the line where code ends and a comment starts to its last line.
	trailing map[int]int
}

func lineComments(content string, cfg parser.Config) commentLines {
	lexer := parser.NewLexer(content, cfg)
	c := commentLines{own: make(map[int]int), trailing: make(map[int]int)}
	codeLine := -1
	for _, tok := range lexer.GetAllTokens() {
		line := tok.GetLine() - 1
		end := line + strings.Count(tok.GetText(), "\n")
		switch tok.GetTokenType() {
		case parser.ArcLexerWS:
		case parser.ArcLexerSINGLE_LINE_COMMENT, parser.ArcLexerMULTI_LINE_COMMENT:
			if line == codeLine {
				c.trailing[line] = end
				codeLine = end
			} else {
				c.own[end] = line
			}
		default:
			delete(c.own, line)
			codeLine = end
		}
	}
	return c
}

// leadingLine returns the first line of the comment block directly above line, or line
// when there is none.
func (c commentLines) leadingLine(line int) int {
	for {
		start, ok := c.own[line-1]
		if !ok {
			return line
		}
		line = start
	}
}

// lastLine returns the last line of item and the comments after it.
func (c commentLines) lastLine(item parser.IBodyItemContext) int {
	line := lastLine(item.GetStop()) - 1
	for {
		end, ok := c.trailing[line]
		if !ok || end == line {
			return line
		}
		line = end
	}
}

// onSeparateLines reports whether no item shares a line with another item or with
// the body's braces, so whole lines can move.
func onSeparateLines(
	body parser.IBodyContext,
	items []parser.IBodyItemContext,
	comments commentLines,
) bool {
	last := body.LBRACE().GetSymbol().GetLine()
	for _, item := range items {
		if item.GetStart().GetLine() <= last {
			return false
		}
		last = comments.lastLine(item) + 1
	}
	return len(items) == 0 || last < body.GetStop().GetLine()
}

func walk(node antlr.Tree, visit func(antlr.Tree)) {
	visit(node)
	for _, child := range node.GetChildren() {
		walk(child, visit)
	}
}
