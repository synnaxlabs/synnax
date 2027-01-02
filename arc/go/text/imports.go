// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package text

import (
	"strings"

	"github.com/antlr4-go/antlr/v4"
	"github.com/synnaxlabs/arc/parser"
)

// MoveImports returns an edit for each import of src that to gives a new path, in the
// order of the text. to returns false for a path that stays. Each module keeps the name
// by which src uses it, so an import with no alias gets one when the last segment of
// its path changes. MoveImports reads tokens only, so it also edits text that does not
// parse. It leaves out a path that ends in a dot.
func MoveImports(src string, to func(path string) (string, bool)) []Edit {
	lexer := parser.NewLexer(src, parser.Config{})
	lexer.RemoveErrorListeners()
	var edits []Edit
	for _, item := range importItems(lexer.GetAllTokens()) {
		next, ok := to(item.path)
		if !ok || next == item.path {
			continue
		}
		name := lastSegment(item.path)
		if !item.aliased && name != lastSegment(next) {
			next += " as " + name
		}
		edits = append(edits, Edit{Start: item.start, End: item.end, Text: next})
	}
	return edits
}

func lastSegment(path string) string {
	return path[strings.LastIndexByte(path, '.')+1:]
}

// importItem is one path of an import statement.
type importItem struct {
	path string
	// start and end are the offsets in runes of the path and after it.
	start, end int
	aliased    bool
}

// importItems returns the complete paths of the import statements of tokens, in the
// bare and the parenthesized form.
func importItems(tokens []antlr.Token) []importItem {
	var (
		items  []importItem
		shown  = defaultChannelTokens(tokens)
		typeAt = func(vi int) int {
			if vi < len(shown) {
				return shown[vi].tt
			}
			return antlr.TokenEOF
		}
	)
	for vi := 0; vi < len(shown); vi++ {
		if shown[vi].tt != parser.ArcLexerIMPORT {
			continue
		}
		block := typeAt(vi+1) == parser.ArcLexerLPAREN
		if block {
			vi++
		}
		for isImportHead(typeAt(vi + 1)) {
			vi++
			first, last := tokens[shown[vi].idx], tokens[shown[vi].idx]
			path := []string{first.GetText()}
			for typeAt(vi+1) == parser.ArcLexerDOT &&
				typeAt(vi+2) == parser.ArcLexerIDENTIFIER {
				vi += 2
				last = tokens[shown[vi].idx]
				path = append(path, last.GetText())
			}
			complete := typeAt(vi+1) != parser.ArcLexerDOT
			if !complete {
				vi++
			}
			aliased := typeAt(vi+1) == parser.ArcLexerAS
			if aliased {
				vi++
				if typeAt(vi+1) == parser.ArcLexerIDENTIFIER {
					vi++
				}
			}
			if complete {
				items = append(items, importItem{
					path:    strings.Join(path, "."),
					start:   first.GetStart(),
					end:     last.GetStop() + 1,
					aliased: aliased,
				})
			}
			if !block {
				break
			}
		}
	}
	return items
}

// isImportHead reports whether a token of type tt can start an import path.
func isImportHead(tt int) bool {
	return tt == parser.ArcLexerIDENTIFIER || tt == parser.ArcLexerAUTHORITY
}
