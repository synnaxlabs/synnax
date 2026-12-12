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
	"cmp"
	"context"
	"slices"

	"github.com/antlr4-go/antlr/v4"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/x/diagnostics"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/set"
)

// Reference is a name in Arc text that can name a channel: a bare identifier or a
// dotted sequence of identifiers, in code or in a placeholder of a format string.
type Reference struct {
	// Name is the name that the reference holds.
	Name parser.Name
	// Start is the offset in runes of the reference in the text.
	Start int
	// End is the offset in runes after the reference.
	End int
	// Line is the line of Start, counted from 1.
	Line int
	// Column is the column of Start in runes, counted from 0.
	Column int
}

// References returns the references of src, lexed with cfg, in the order of the text.
// It leaves out the names of imports, callees, unit suffixes, the names of named input
// values, and the keys of routing tables. It reads tokens only, so text that does not
// parse has references too.
func References(src string, cfg parser.Config) []Reference {
	lexer := parser.NewLexer(src, cfg)
	lexer.RemoveErrorListeners()
	code := lexer.GetAllTokens()
	refs := references(code, ImportNames(code))
	for _, inner := range Placeholders(code, cfg) {
		refs = append(refs, references(inner, make(set.Set[int]))...)
	}
	slices.SortFunc(
		refs,
		func(a, b Reference) int { return cmp.Compare(a.Start, b.Start) },
	)
	return refs
}

// references returns the references of tokens, leaving out the identifiers in skip. It
// adds to skip each identifier that names no symbol.
func references(tokens []antlr.Token, skip set.Set[int]) []Reference {
	for i, t := range tokens {
		if t.GetTokenType() == parser.ArcLexerIDENTIFIER && !readsSymbol(tokens, i) {
			skip.Add(i)
		}
	}
	var refs []Reference
	for _, n := range names(tokens, skip) {
		if n.Name.Callee {
			continue
		}
		first, last := tokens[n.Idents[0]], tokens[n.Idents[len(n.Idents)-1]]
		refs = append(refs, Reference{
			Name:   n.Name,
			Start:  first.GetStart(),
			End:    last.GetStop() + 1,
			Line:   first.GetLine(),
			Column: first.GetColumn(),
		})
	}
	return refs
}

// readsSymbol reports whether the identifier at i can name a symbol. A unit suffix, the
// name of a named input value, and the key of a routing table cannot.
func readsSymbol(tokens []antlr.Token, i int) bool {
	prev, ok := visible(tokens, i, -1)
	if !ok {
		return true
	}
	switch prev.GetTokenType() {
	case parser.ArcLexerINTEGER_LITERAL, parser.ArcLexerFLOAT_LITERAL:
		return prev.GetStop()+1 != tokens[i].GetStart()
	case parser.ArcLexerI8, parser.ArcLexerI16, parser.ArcLexerI32, parser.ArcLexerI64,
		parser.ArcLexerU8, parser.ArcLexerU16, parser.ArcLexerU32, parser.ArcLexerU64,
		parser.ArcLexerF32, parser.ArcLexerF64, parser.ArcLexerSTR, parser.ArcLexerBOOL:
		return false
	}
	next, ok := visible(tokens, i, 1)
	if !ok {
		return true
	}
	switch next.GetTokenType() {
	case parser.ArcLexerASSIGN:
		return !slices.Contains(
			[]int{parser.ArcLexerLPAREN, parser.ArcLexerCOMMA},
			prev.GetTokenType(),
		)
	case parser.ArcLexerCOLON:
		return !slices.Contains(
			[]int{parser.ArcLexerLBRACE, parser.ArcLexerCOMMA},
			prev.GetTokenType(),
		)
	}
	return true
}

// Bind returns the channel that Arc reads n as at scope, and true. It returns nil and
// true when no symbol takes n, and false when a symbol that is not a channel takes n or
// Arc reports another error at n. It returns the error of a lookup that fails.
func Bind(
	ctx context.Context,
	scope *symbol.Symbol,
	n parser.Name,
) (*symbol.Symbol, bool, error) {
	sym, err := scope.ResolveName(ctx, n, symbol.WithoutUsageTracking)
	if err == nil {
		if sym.Kind != symbol.KindChannel {
			return nil, false, nil
		}
		return sym, true, nil
	}
	if _, undefined := errors.AsType[*symbol.UndefinedSymbolError](err); undefined ||
		errors.Is(err, query.ErrNotFound) {
		return nil, true, nil
	}
	if errors.Is(err, diagnostics.ErrReported) ||
		diagnostics.Error(err, nil).Code != "" {
		return nil, false, nil
	}
	return nil, false, err
}
