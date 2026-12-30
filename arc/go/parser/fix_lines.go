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
	"slices"
	"strconv"
	"strings"

	"github.com/antlr4-go/antlr/v4"
)

// FixLines returns source with each item on lines of its own, and with each line break
// at a place where a line can end. The items of source stay as cfg reads them. A value
// alone on a line of a function has no such form, so it stays, and so does a line that
// can hold one channel path with a space in it. FixLines returns source and false when
// source has a syntax error, when only such paths are left to fix, or when it finds no
// form with the same items and comments.
func FixLines(source string, cfgs ...Config) (string, bool) {
	return fixLines(source, ConfigOf(cfgs...), 0, (*ArcParser).Program)
}

// FixBodyLines does what FixLines does for body, the statements of a block with no
// braces.
func FixBodyLines(body string, cfgs ...Config) (string, bool) {
	fixed, ok := fixLines(
		WrapBlock(body), ConfigOf(cfgs...), len(blockOpen), (*ArcParser).Block,
	)
	if !ok {
		return body, false
	}
	return fixed[len(blockOpen) : len(fixed)-len(WrapBlock(""))+len(blockOpen)], true
}

// FixBlockLines does what FixLines does for block, the statements of a block in braces.
func FixBlockLines(block string, cfgs ...Config) (string, bool) {
	return fixLines(block, ConfigOf(cfgs...), 0, (*ArcParser).Block)
}

func fixLines[T antlr.Tree](
	source string,
	cfg Config,
	bodyStart int,
	parseFn func(*ArcParser) T,
) (string, bool) {
	tree, stream, diag := parseSource(source, cfg, nil, bodyStart, parseFn)
	if diag != nil {
		return source, false
	}
	kept := comments(stream.GetAllTokens())
	runes := []rune(source)
	var (
		edits   []edit
		skipped bool
	)
	for _, v := range checkLayout(
		tree, runes, stream.GetAllTokens(), false, bodyStart > 0,
	) {
		if v.path && !cfg.FreeLines {
			skipped = true
			continue
		}
		edits = append(edits, v.edits...)
	}
	if len(edits) == 0 {
		return source, !skipped
	}
	fixed := applyEdits(runes, edits)
	cfg.FreeLines = false
	fixedTree, stream, diag := parseSource(fixed, cfg, nil, bodyStart, parseFn)
	if diag != nil || shape(fixedTree) != shape(tree) ||
		!slices.Equal(comments(stream.GetAllTokens()), kept) {
		return source, false
	}
	left := checkLayout(
		fixedTree, []rune(fixed), stream.GetAllTokens(), false, bodyStart > 0,
	)
	if slices.ContainsFunc(
		left,
		func(v violation) bool { return v.rule != ruleValue && !v.path },
	) {
		return source, false
	}
	return fixed, true
}

// comments returns the text of each comment of tokens, sorted.
func comments(tokens []antlr.Token) []string {
	var texts []string
	for _, t := range tokens {
		switch t.GetTokenType() {
		case ArcLexerSINGLE_LINE_COMMENT, ArcLexerMULTI_LINE_COMMENT:
			texts = append(texts, t.GetText())
		}
	}
	slices.Sort(texts)
	return texts
}

// shape returns a text that is equal for two trees that differ only in parentheses
// around a value, line ends, and commas between the items of a body.
func shape(tree antlr.Tree) string {
	if leaf, ok := tree.(antlr.TerminalNode); ok {
		return strconv.Quote(leaf.GetText())
	}
	if primary, ok := tree.(IPrimaryExpressionContext); ok &&
		primary.LPAREN() != nil && primary.Expression() != nil {
		return shape(primary.Expression())
	}
	_, body := tree.(IBodyContext)
	var parts []string
	for _, child := range tree.GetChildren() {
		if leaf, ok := child.(antlr.TerminalNode); ok {
			kind := leaf.GetSymbol().GetTokenType()
			if kind == ArcParserLINE_END || body && kind == ArcLexerCOMMA {
				continue
			}
		}
		parts = append(parts, shape(child))
	}
	if len(parts) == 1 {
		return parts[0]
	}
	return "(" + strings.Join(parts, " ") + ")"
}
