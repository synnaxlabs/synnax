// Copyright 2026 Synnax Labs, Inc.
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
// items share a line with another item or a brace.
func DeclarationHoists(content string, cfgs ...parser.Config) []LineMove {
	program, diags := parser.Parse(content, cfgs...)
	if program == nil || (diags != nil && !diags.Ok()) {
		return nil
	}
	comments := lineComments(content, parser.ConfigOf(cfgs...))
	lines := SplitLines(content)
	var moves []LineMove
	walk(program, func(node antlr.Tree) {
		if body, ok := node.(parser.IBodyContext); ok {
			moves = append(moves, bodyHoists(body, lines, comments)...)
		}
	})
	return moves
}

// HoistDeclarations applies DeclarationHoists to content.
func HoistDeclarations(content string, cfgs ...parser.Config) string {
	moves := DeclarationHoists(content, cfgs...)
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

// bodyHoists returns one move per declaration that follows the body's first step. Each
// move deletes the blank lines above its declaration. When a step follows a run of
// declarations directly, the first blank gap in the run stays: it separates that step
// from the one before the run.
func bodyHoists(
	body parser.IBodyContext,
	lines []string,
	comments commentLines,
) []LineMove {
	items := body.AllBodyItem()
	if !onSeparateLines(body, items, comments) {
		return nil
	}
	closing := body.GetStop().GetLine() - 1
	anchor := -1
	keepGap := false
	var moves []LineMove
	for k, item := range items {
		start := comments.leadingLine(item.GetStart().GetLine() - 1)
		if item.VariableDeclaration() == nil {
			if anchor < 0 {
				anchor = start
			}
			continue
		}
		if anchor < 0 {
			continue
		}
		blank := 0
		for start-blank-1 > anchor && isBlank(lines[start-blank-1]) {
			blank++
		}
		if items[k-1].VariableDeclaration() == nil {
			after := runEnd(items[k:], comments)
			keepGap = after < closing && !isBlank(lines[after])
		}
		if keepGap && blank > 0 {
			blank = 0
			keepGap = false
		}
		moves = append(moves, LineMove{
			Blank:  blank,
			Start:  start,
			End:    comments.lastLine(item) + 1,
			Anchor: anchor,
		})
	}
	return moves
}

// runEnd returns the line after the declarations at the front of items.
func runEnd(items []parser.IBodyItemContext, comments commentLines) int {
	end := 0
	for _, item := range items {
		if item.VariableDeclaration() == nil {
			break
		}
		end = comments.lastLine(item) + 1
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
