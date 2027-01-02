// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v1

import "github.com/antlr4-go/antlr/v4"

// offsets gives the offsets in characters of the nodes of one text.
type offsets struct {
	// lines holds the offset of the start of each line.
	lines []int
	// shift is how many characters stand before the first line in the parsed text.
	shift int
}

func newOffsets(src string, shift int) offsets {
	o, at := offsets{lines: []int{0}, shift: shift}, 0
	for _, r := range src {
		at++
		if r == '\n' {
			o.lines = append(o.lines, at)
		}
	}
	return o
}

// span returns the offsets of the start and the end of node. A token of a placeholder
// has its position in the source, but not its offset.
func (o offsets) span(node antlr.ParserRuleContext) (start, end int) {
	at := func(t antlr.Token) int {
		column := t.GetColumn()
		if t.GetLine() == 1 {
			column -= o.shift
		}
		return o.offset(t.GetLine(), column)
	}
	last := node.GetStop()
	return at(node.GetStart()), at(last) + last.GetStop() - last.GetStart() + 1
}

// offset returns the offset of the character at line and column.
func (o offsets) offset(line, column int) int { return o.lines[line-1] + column }
