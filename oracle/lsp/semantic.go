// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package lsp

import (
	"context"
	"strings"
	"unicode/utf16"

	"github.com/antlr4-go/antlr/v4"
	"github.com/synnaxlabs/oracle/parser"
	"github.com/synnaxlabs/x/lsp"
	xmath "github.com/synnaxlabs/x/math"
	"github.com/synnaxlabs/x/set"
	"go.lsp.dev/protocol"
)

const (
	semanticTokenTypeKeyword = iota
	semanticTokenTypeType
	semanticTokenTypeClass
	semanticTokenTypeProperty
	semanticTokenTypeDecorator
	semanticTokenTypeString
	semanticTokenTypeNumber
	semanticTokenTypeComment
	semanticTokenTypeFunction
)

var semanticTokenTypes = []string{
	"keyword",
	"type",
	"class",
	"property",
	"decorator",
	"string",
	"number",
	"comment",
	"function",
}

var primitiveTypes = set.New(
	"uuid", "string", "bool",
	"int8", "int16", "int32", "int64",
	"uint8", "uint16", "uint32", "uint64",
	"float32", "float64",
	"timestamp", "timespan", "time_range",
	"record", "bytes",
)

func (s *Server) SemanticTokensFull(
	_ context.Context,
	params *protocol.SemanticTokensParams,
) (*protocol.SemanticTokens, error) {
	doc, ok := s.getDocument(params.TextDocument.URI)
	if !ok {
		return &protocol.SemanticTokens{Data: []uint32{}}, nil
	}
	tokens := extractSemanticTokens(doc.Content)
	return &protocol.SemanticTokens{Data: tokens}, nil
}

func extractSemanticTokens(content string) []uint32 {
	input := antlr.NewInputStream(content)
	lexer := parser.NewOracleLexer(input)
	stream := antlr.NewCommonTokenStream(lexer, antlr.TokenDefaultChannel)
	stream.Fill()
	allTokens := stream.GetAllTokens()

	lines := strings.Split(content, "\n")
	var tokens []lsp.Token
	// prev is the type of the previous token that is not a comment, or -1 at the start.
	prev := -1
	// prevName reports whether the previous token that is not a comment is the name of
	// a definition, so a soft keyword can follow it.
	var prevName bool
	for i, t := range allTokens {
		typ := t.GetTokenType()
		if typ == antlr.TokenEOF {
			continue
		}
		nameStart := prev == -1 ||
			prev == parser.OracleLexerNEWLINE ||
			prev == parser.OracleLexerLBRACE
		tokenType := mapTokenType(
			typ,
			t.GetText(),
			prev == parser.OracleLexerAT,
			nameStart,
		)
		// A field typed by the filter schema, such as `name filter.String`, also puts
		// filter after a name.
		soft := t.GetText() == "filter" || t.GetText() == "const"
		if prevName && typ == parser.OracleLexerIDENT && soft &&
			!followedBy(allTokens, i, parser.OracleLexerDOT) {
			keyword := uint32(semanticTokenTypeKeyword)
			tokenType = &keyword
		}
		if typ != parser.OracleLexerLINE_COMMENT &&
			typ != parser.OracleLexerBLOCK_COMMENT {
			prevName = nameStart && typ == parser.OracleLexerIDENT
			prev = typ
		}
		if tokenType == nil {
			continue
		}
		line := t.GetLine() - 1
		startChar := utf16Len(string([]rune(lines[line])[:t.GetColumn()]))
		// A client may not support a token that spans lines, so a block comment
		// gives one token per line.
		for i, text := range strings.Split(t.GetText(), "\n") {
			text = strings.TrimSuffix(text, "\r")
			if i > 0 {
				startChar = 0
			}
			if text != "" {
				tokens = append(tokens, lsp.Token{
					Line:      xmath.MustNarrow[uint32](line + i),
					StartChar: startChar,
					Length:    utf16Len(text),
					TokenType: *tokenType,
				})
			}
		}
	}
	return lsp.EncodeSemanticTokens(tokens)
}

func utf16Len(s string) uint32 {
	var n int
	for _, r := range s {
		n += utf16.RuneLen(r)
	}
	return xmath.MustNarrow[uint32](n)
}

func followedBy(tokens []antlr.Token, i, typ int) bool {
	return i+1 < len(tokens) && tokens[i+1].GetTokenType() == typ
}

// mapTokenType returns the semantic token type for a lexer token, or nil when the token
// is not highlighted. An identifier at nameStart (after a newline or an opening brace)
// is a name, so it is never a primitive type.
func mapTokenType(antlrType int, text string, prevWasAt, nameStart bool) *uint32 {
	var tokenType uint32
	switch antlrType {
	case parser.OracleLexerSTRUCT, parser.OracleLexerENUM, parser.OracleLexerIMPORT,
		parser.OracleLexerEXTENDS, parser.OracleLexerMAP, parser.OracleLexerUNION,
		parser.OracleLexerACTION:
		tokenType = semanticTokenTypeKeyword
	case parser.OracleLexerAT:
		tokenType = semanticTokenTypeDecorator
	case parser.OracleLexerSTRING_LIT:
		tokenType = semanticTokenTypeString
	case parser.OracleLexerINT_LIT, parser.OracleLexerFLOAT_LIT,
		parser.OracleLexerDURATION_LIT, parser.OracleLexerRATE_LIT:
		tokenType = semanticTokenTypeNumber
	case parser.OracleLexerBOOL_LIT:
		tokenType = semanticTokenTypeKeyword
	case parser.OracleLexerLINE_COMMENT, parser.OracleLexerBLOCK_COMMENT:
		tokenType = semanticTokenTypeComment
	case parser.OracleLexerIDENT:
		switch {
		case prevWasAt:
			tokenType = semanticTokenTypeFunction
		case !nameStart && primitiveTypes.Contains(text):
			tokenType = semanticTokenTypeType
		default:
			tokenType = semanticTokenTypeProperty
		}
	default:
		return nil
	}
	return &tokenType
}
