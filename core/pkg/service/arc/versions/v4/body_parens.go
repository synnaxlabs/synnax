// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v4

import (
	"slices"
	"strings"

	"github.com/antlr4-go/antlr/v4"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/x/set"
)

// AddBodyParens puts () after the name and each use of a top-level body in src.
func AddBodyParens(src string, cfgs ...parser.Config) string {
	var (
		tokens = visibleTokens(src, parser.ConfigOf(cfgs...))
		names  = declaredBodies(tokens)
		at     = names.bare
	)
	for i, tok := range tokens {
		if names.uses(tokens, i) {
			at = append(at, tok.GetStop()+1)
		}
	}
	return insertParens(src, at)
}

// bodyNames holds the stages and sequences that the tokens of a text declare by name.
type bodyNames struct {
	// top holds the name of each top-level stage or sequence.
	top set.Set[string]
	// declared holds the index of each token that names a declaration.
	declared set.Set[int]
	// inner holds the names declared in each top-level brace.
	inner []set.Set[string]
	// brace holds the index in inner of the top-level brace of each token, or -1.
	brace []int
	// bare holds the rune offset after each top-level name with no parentheses.
	bare []int
}

// declaredBodies returns the stages and sequences that tokens declare by name.
func declaredBodies(tokens []antlr.Token) bodyNames {
	var (
		names = bodyNames{
			top:      make(set.Set[string]),
			declared: make(set.Set[int]),
			brace:    make([]int, len(tokens)),
		}
		depth = 0
	)
	for i, tok := range tokens {
		kind := tok.GetTokenType()
		if kind == parser.ArcLexerRBRACE && depth > 0 {
			depth--
		}
		names.brace[i] = -1
		if depth > 0 {
			names.brace[i] = len(names.inner) - 1
		}
		switch kind {
		case parser.ArcLexerLBRACE:
			if depth == 0 {
				names.inner = append(names.inner, make(set.Set[string]))
			}
			depth++
		case parser.ArcLexerSTAGE, parser.ArcLexerSEQUENCE:
			names.declare(tokens, i, depth > 0)
		}
	}
	return names
}

// declare records the name of the stage or sequence whose keyword is at i.
func (n *bodyNames) declare(tokens []antlr.Token, i int, inBrace bool) {
	if kindAt(tokens, i+1) != parser.ArcLexerIDENTIFIER {
		return
	}
	name := tokens[i+1]
	if inBrace {
		n.declared.Add(i + 1)
		n.inner[len(n.inner)-1].Add(name.GetText())
		return
	}
	// A name on a body that a flow holds is an error that () does not fix.
	if takesBody(kindAt(tokens, i-1)) {
		return
	}
	switch kindAt(tokens, i+2) {
	case parser.ArcLexerLBRACE:
		n.bare = append(n.bare, name.GetStop()+1)
	case parser.ArcLexerLPAREN:
	default:
		return
	}
	n.declared.Add(i + 1)
	n.top.Add(name.GetText())
}

// uses reports whether the token at i is a bare use of a top-level stage or sequence.
func (n *bodyNames) uses(tokens []antlr.Token, i int) bool {
	tok := tokens[i]
	if tok.GetTokenType() != parser.ArcLexerIDENTIFIER || n.declared.Contains(i) ||
		!n.top.Contains(tok.GetText()) || !takesBody(kindAt(tokens, i-1)) {
		return false
	}
	// A name that the same top-level body declares is a go to.
	if b := n.brace[i]; b >= 0 && n.inner[b].Contains(tok.GetText()) {
		return false
	}
	switch kindAt(tokens, i+1) {
	case parser.ArcLexerLPAREN, parser.ArcLexerDOT:
		return false
	}
	return true
}

// AddImportedBodyParens puts () after each bare module member that ends a flow in src.
func AddImportedBodyParens(src string, cfgs ...parser.Config) string {
	var (
		tokens  = visibleTokens(src, parser.ConfigOf(cfgs...))
		aliases = importAliases(tokens)
		at      []int
	)
	for i, tok := range tokens {
		if tok.GetTokenType() != parser.ArcLexerIDENTIFIER ||
			!aliases.Contains(tok.GetText()) ||
			kindAt(tokens, i+1) != parser.ArcLexerDOT ||
			kindAt(tokens, i+2) != parser.ArcLexerIDENTIFIER ||
			!startsFlowNode(tokens, i) {
			continue
		}
		// A member that an arrow follows sends a value, so it is not a body.
		switch kindAt(tokens, i+3) {
		case parser.ArcLexerLPAREN, parser.ArcLexerDOT,
			parser.ArcLexerARROW, parser.ArcLexerTRANSITION:
			continue
		}
		at = append(at, tokens[i+2].GetStop()+1)
	}
	return insertParens(src, at)
}

// startsFlowNode reports whether the token at i comes after an arrow or a routing key.
func startsFlowNode(tokens []antlr.Token, i int) bool {
	switch kindAt(tokens, i-1) {
	case parser.ArcLexerARROW, parser.ArcLexerTRANSITION:
		return true
	case parser.ArcLexerCOLON:
	default:
		return false
	}
	switch kindAt(tokens, i-2) {
	case parser.ArcLexerIDENTIFIER, parser.ArcLexerTRUE, parser.ArcLexerFALSE:
	default:
		return false
	}
	switch kindAt(tokens, i-3) {
	case parser.ArcLexerLBRACE, parser.ArcLexerCOMMA:
		return true
	}
	return false
}

// takesBody reports whether a name after a token of type t can use a stage or sequence.
func takesBody(t int) bool {
	switch t {
	case parser.ArcLexerARROW, parser.ArcLexerTRANSITION, parser.ArcLexerCOLON,
		parser.ArcLexerINLINE, parser.ArcLexerDECLARE:
		return true
	}
	return false
}

// importAliases returns the name that each import in tokens gives its module.
func importAliases(tokens []antlr.Token) set.Set[string] {
	aliases := make(set.Set[string])
	for i := 0; i < len(tokens); i++ {
		if tokens[i].GetTokenType() != parser.ArcLexerIMPORT {
			continue
		}
		block := kindAt(tokens, i+1) == parser.ArcLexerLPAREN
		if block {
			i++
		}
		for {
			alias, end := importItem(tokens, i+1)
			if end == i+1 {
				break
			}
			aliases.Add(alias)
			i = end - 1
			if !block {
				break
			}
		}
	}
	return aliases
}

// importItem returns the module name of the import item at i and the index after it.
func importItem(tokens []antlr.Token, i int) (string, int) {
	switch kindAt(tokens, i) {
	case parser.ArcLexerIDENTIFIER, parser.ArcLexerAUTHORITY:
	default:
		return "", i
	}
	alias := tokens[i].GetText()
	i++
	for _, lead := range []int{parser.ArcLexerDOT, parser.ArcLexerAS} {
		for kindAt(tokens, i) == lead &&
			kindAt(tokens, i+1) == parser.ArcLexerIDENTIFIER {
			alias = tokens[i+1].GetText()
			i += 2
		}
	}
	return alias, i
}

// kindAt returns the type of tokens[i], or antlr.TokenInvalidType past either end.
func kindAt(tokens []antlr.Token, i int) int {
	if i < 0 || i >= len(tokens) {
		return antlr.TokenInvalidType
	}
	return tokens[i].GetTokenType()
}

// insertParens returns src with () put in at each rune offset of at.
func insertParens(src string, at []int) string {
	if len(at) == 0 {
		return src
	}
	slices.Sort(at)
	var (
		runes  = []rune(src)
		out    strings.Builder
		copied = 0
	)
	for _, offset := range at {
		out.WriteString(string(runes[copied:offset]))
		out.WriteString("()")
		copied = offset
	}
	out.WriteString(string(runes[copied:]))
	return out.String()
}
