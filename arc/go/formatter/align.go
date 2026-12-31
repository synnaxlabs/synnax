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
)

// column is the place in one line where the part that aligns starts.
type column struct {
	// line is the index of the line.
	line int
	// start is the column of the first token of the item on the line.
	start int
	// split is the column of the token that aligns with the lines around it.
	split int
}

// align lines up the fields of each struct and each run of consecutive declarations.
func align(content string, cfgs ...parser.Config) string {
	program, diags := parser.Parse(content, cfgs...)
	if program == nil || (diags != nil && !diags.Ok()) {
		return content
	}
	var (
		lines        = SplitLines(content)
		fields       [][]column
		declarations []column
	)
	walk(program, func(node antlr.Tree) {
		switch n := node.(type) {
		case parser.IStructDeclarationContext:
			cols := make([]column, 0, len(n.AllStructField()))
			for _, f := range n.AllStructField() {
				cols = append(cols, columnOf(f, typeStart(f)))
			}
			fields = append(fields, runs(cols, lines)...)
		case parser.IStructValueContext:
			cols := make([]column, 0, len(n.AllStructFieldValue()))
			for _, v := range n.AllStructFieldValue() {
				cols = append(cols, columnOf(v, v.ASSIGN().GetSymbol()))
			}
			fields = append(fields, runs(cols, lines)...)
		case parser.IVariableDeclarationContext:
			if n.GetStart().GetLine() != n.GetStop().GetLine() {
				return
			}
			// An exported declaration starts at the export keyword of its item.
			var item antlr.ParserRuleContext = n
			if parent, ok := n.GetParent().(parser.ITopLevelItemContext); ok {
				item = parent
			}
			if local := n.LocalVariable(); local != nil {
				declarations = append(
					declarations, columnOf(item, local.DECLARE().GetSymbol()),
				)
			} else if stateful := n.StatefulVariable(); stateful != nil {
				declarations = append(
					declarations, columnOf(item, stateful.STATE_DECLARE().GetSymbol()),
				)
			}
		}
	})
	for _, run := range append(fields, runs(declarations, lines)...) {
		pad(lines, run)
	}
	alignComments(lines, fields, parser.ConfigOf(cfgs...))
	return strings.Join(lines, "\n")
}

// typeStart returns the first token of the type of the struct field f.
func typeStart(f parser.IStructFieldContext) antlr.Token {
	if t := f.StructType(); t != nil {
		return t.GetStart()
	}
	return f.Type_().GetStart()
}

func columnOf(item antlr.ParserRuleContext, split antlr.Token) column {
	return column{
		line:  item.GetStart().GetLine() - 1,
		start: item.GetStart().GetColumn(),
		split: split.GetColumn(),
	}
}

// runs returns each group of two or more items of cols on consecutive lines.
func runs(cols []column, lines []string) [][]column {
	var (
		groups [][]column
		run    []column
	)
	flush := func() {
		if len(run) > 1 {
			groups = append(groups, run)
		}
		run = nil
	}
	for _, c := range cols {
		// An item that shares its line with code before it does not align.
		if strings.TrimSpace(string([]rune(lines[c.line])[:c.start])) != "" {
			flush()
			continue
		}
		if n := len(run); n > 0 &&
			(run[n-1].line+1 != c.line || run[n-1].start != c.start) {
			flush()
		}
		run = append(run, c)
	}
	flush()
	return groups
}

// pad puts the split of each line of run in the column of the longest left part.
func pad(lines []string, run []column) {
	width := 0
	for _, c := range run {
		width = max(width, len(leftOf(lines[c.line], c.split)))
	}
	for _, c := range run {
		left := leftOf(lines[c.line], c.split)
		right := string([]rune(lines[c.line])[c.split:])
		lines[c.line] = string(left) + strings.Repeat(" ", width-len(left)+1) + right
	}
}

// leftOf returns the text of line before col, with no space at its end.
func leftOf(line string, col int) []rune {
	return []rune(strings.TrimRight(string([]rune(line)[:col]), " "))
}

// alignComments lines up the comments at the end of the lines of each run of fields.
func alignComments(lines []string, fields [][]column, cfg parser.Config) {
	comments := make(map[int]int)
	code := -1
	for _, tok := range parser.NewLexer(strings.Join(lines, "\n"), cfg).GetAllTokens() {
		switch tok.GetTokenType() {
		case parser.ArcLexerWS:
		case parser.ArcLexerSINGLE_LINE_COMMENT, parser.ArcLexerMULTI_LINE_COMMENT:
			if line := tok.GetLine() - 1; line == code {
				comments[line] = tok.GetColumn()
			}
		default:
			code = tok.GetLine() - 1 + strings.Count(tok.GetText(), "\n")
		}
	}
	for _, run := range fields {
		var commented []column
		for _, c := range run {
			if col, ok := comments[c.line]; ok {
				commented = append(commented, column{line: c.line, split: col})
			}
		}
		if len(commented) > 1 {
			pad(lines, commented)
		}
	}
}
