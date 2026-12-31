// Copyright 2026 Synnax Labs, Inc.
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
)

// maxDiffCells bounds the table that Diff compares changed lines in. A change of more
// lines, such as 2,100 lines into 2,100 others, becomes one edit.
const maxDiffCells = 4_000_000

// Diff returns the edits that turn from into to, in order. Each edit replaces whole
// lines, and holds no line that both texts keep in the same order. A change of
// thousands of lines is one edit from its first line to its last.
func Diff(from, to string) []Edit {
	a, b := lines(from), lines(to)
	var head int
	for head < len(a) && head < len(b) && a[head] == b[head] {
		head++
	}
	tail := 0
	for tail < len(a)-head && tail < len(b)-head &&
		a[len(a)-1-tail] == b[len(b)-1-tail] {
		tail++
	}
	start := utf8.RuneCountInString(strings.Join(a[:head], ""))
	return diffLines(a[head:len(a)-tail], b[head:len(b)-tail], start)
}

// lines returns the lines of s, each with its line break.
func lines(s string) []string {
	split := strings.SplitAfter(s, "\n")
	if split[len(split)-1] == "" {
		split = split[:len(split)-1]
	}
	return split
}

// diffLines returns the edits that turn the lines a into b. The first line of a is at
// the offset start.
func diffLines(a, b []string, start int) []Edit {
	if len(a) == 0 && len(b) == 0 {
		return nil
	}
	if len(a)*len(b) > maxDiffCells {
		return []Edit{replaceLines(a, b, start)}
	}
	shared := sharedLines(a, b)
	var (
		edits        []Edit
		i, j         int
		fromA, fromB int
	)
	flush := func() {
		if i == fromA && j == fromB {
			return
		}
		e := replaceLines(a[fromA:i], b[fromB:j], start)
		edits, start = append(edits, e), e.End
	}
	for i < len(a) && j < len(b) {
		switch {
		case a[i] == b[j]:
			flush()
			start += utf8.RuneCountInString(a[i])
			i++
			j++
			fromA, fromB = i, j
		case shared[i+1][j] >= shared[i][j+1]:
			i++
		default:
			j++
		}
	}
	i, j = len(a), len(b)
	flush()
	return edits
}

// sharedLines returns, at [i][j], the most lines that a[i:] and b[j:] hold in the same
// order.
func sharedLines(a, b []string) [][]int32 {
	width := len(b) + 1
	cells := make([]int32, (len(a)+1)*width)
	table := make([][]int32, len(a)+1)
	for i := range table {
		table[i] = cells[i*width : (i+1)*width]
	}
	for i, line := range slices.Backward(a) {
		for j := len(b) - 1; j >= 0; j-- {
			if line == b[j] {
				table[i][j] = table[i+1][j+1] + 1
			} else {
				table[i][j] = max(table[i+1][j], table[i][j+1])
			}
		}
	}
	return table
}

// replaceLines returns the edit that replaces the lines from, at the offset start, with
// to.
func replaceLines(from, to []string, start int) Edit {
	return Edit{
		Start: start,
		End:   start + utf8.RuneCountInString(strings.Join(from, "")),
		Text:  strings.Join(to, ""),
	}
}
