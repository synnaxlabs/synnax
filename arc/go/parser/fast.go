// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package parser

import "github.com/antlr4-go/antlr/v4"

// parseFast parses stream with SLL prediction through a continuationStream. At the
// depth limit it returns exceeded. At the first syntax error it returns false, and the
// caller then parses again with full prediction.
//
// When it succeeds, its tree is the tree that LL prediction gives. At a '-', '(' or
// '[', an additive or postfix expression can continue, or it can end before a new item
// that starts with that token. LL continues the expression when that gives a valid
// parse. The fast parse always continues it, so a success shows that the continuation
// is valid.
func parseFast[T any](
	stream *antlr.CommonTokenStream,
	limit *depthLimit,
	parseFn func(*ArcParser) T,
) (result T, exceeded *depthExceeded, ok bool) {
	fast := &continuationStream{CommonTokenStream: stream, at: -1}
	parser := NewArcParser(fast)
	fast.parser = parser
	parser.RemoveErrorListeners()
	parser.SetErrorHandler(bailStrategy{antlr.NewDefaultErrorStrategy()})
	parser.AddParseListener(limit)
	parser.GetInterpreter().SetPredictionMode(antlr.PredictionModeSLL)
	defer func() {
		if r := recover(); r != nil {
			switch v := r.(type) {
			case bailed:
				ok = false
			case depthExceeded:
				exceeded, ok = &v, true
			default:
				panic(r)
			}
		}
	}()
	limit.depth = 0
	return parseFn(parser), nil, true
}

// bailed is the panic value of bailStrategy.
type bailed struct{}

// bailStrategy stops the fast parse at its first syntax error. The runtime's
// BailErrorStrategy does not stop the parse in Go.
type bailStrategy struct{ *antlr.DefaultErrorStrategy }

func (bailStrategy) Sync(antlr.Parser) {}

func (bailStrategy) ReportError(antlr.Parser, antlr.RecognitionException) {
	panic(bailed{})
}

func (bailStrategy) Recover(
	antlr.Parser,
	antlr.RecognitionException,
) {
	panic(bailed{})
}

func (bailStrategy) RecoverInline(antlr.Parser) antlr.Token { panic(bailed{}) }

// continuationStream is the token stream of the fast parse. When a prediction starts
// where an additive or postfix expression can continue, it shows the next token to the
// prediction as a token that only the continuation accepts: '-' as '+', '(' as
// CALL_LPAREN and '[' as INDEX_LBRACKET. An item can start with '-', '(' or '[', so
// without this the prediction reads to the end of the expression, and a parse costs
// time quadratic in the length of a chain.
type continuationStream struct {
	*antlr.CommonTokenStream
	parser *ArcParser
	// at is the index of the shown token, or -1.
	at    int
	shown int
}

// Mark starts a prediction.
func (s *continuationStream) Mark() int {
	s.at = -1
	if shown, ok := s.continuation(); ok {
		s.at, s.shown = s.Index(), shown
	}
	return s.CommonTokenStream.Mark()
}

// Release ends a prediction.
func (s *continuationStream) Release(marker int) {
	s.at = -1
	s.CommonTokenStream.Release(marker)
}

func (s *continuationStream) LA(i int) int {
	if i > 0 && s.Index()+i-1 == s.at {
		return s.shown
	}
	return s.CommonTokenStream.LA(i)
}

func (s *continuationStream) continuation() (int, bool) {
	next := s.CommonTokenStream.LA(1)
	switch s.parser.GetParserRuleContext().GetRuleIndex() {
	case ArcParserRULE_additiveExpression:
		return ArcParserPLUS, next == ArcParserMINUS
	case ArcParserRULE_postfixExpression:
		switch next {
		case ArcParserLPAREN:
			return ArcParserCALL_LPAREN, true
		case ArcParserLBRACKET:
			return ArcParserINDEX_LBRACKET, true
		}
	}
	return 0, false
}
