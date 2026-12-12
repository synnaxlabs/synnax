// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package compiler

import (
	"context"
	"slices"

	"github.com/samber/lo"
	"github.com/synnaxlabs/arc"
	acontext "github.com/synnaxlabs/arc/analyzer/context"
	"github.com/synnaxlabs/arc/analyzer/statement"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/stl"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/channel/resolver"
	"github.com/synnaxlabs/x/diagnostics"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
)

type cachingResolver struct {
	arc.SymbolResolver
	temp struct {
		names map[string]*symbol.Symbol
		// unstored holds analyzed channels that are not stored yet. A stored channel
		// with the same name resolves first.
		unstored map[string]*symbol.Symbol
	}
	unresolved set.Set[string]
	readErr    error
}

// Analyzer parses and type-checks calculated channel expressions. It caches previously
// analyzed channels so that later expressions can reference them by name without
// hitting the backing symbol resolver. A name that a stored channel holds resolves to
// that channel before an analyzed channel that is not stored yet. Analyzer is not safe
// for concurrent use.
type Analyzer struct {
	symbols  arc.SymbolResolver
	resolver *cachingResolver
	cfg      parser.Config
	// stl holds the Arc standard library symbols, built on the first analysis.
	// symbol.NewRoot copies them into each analysis, so later analyses reuse them.
	stl []*symbol.Symbol
}

// NewAnalyzer returns an Analyzer that falls back to symbolResolver for symbols not yet
// in the internal cache.
func NewAnalyzer(
	symbolResolver arc.SymbolResolver,
	cfgs ...parser.Config,
) *Analyzer {
	r := &cachingResolver{}
	r.temp.names = make(map[string]*symbol.Symbol)
	r.temp.unstored = make(map[string]*symbol.Symbol)
	return &Analyzer{
		symbols:  symbolResolver,
		resolver: r,
		cfg:      parser.ConfigOf(cfgs...),
	}
}

func (r *cachingResolver) Resolve(
	ctx context.Context,
	name string,
) (*symbol.Symbol, error) {
	if s, ok := r.temp.names[name]; ok {
		return s, nil
	}
	sym, resolveErr := r.SymbolResolver.Resolve(ctx, name)
	if errors.Is(resolveErr, query.ErrNotFound) {
		if s, ok := r.temp.unstored[name]; ok {
			return s, nil
		}
		r.unresolved.Add(name)
	} else if resolveErr != nil && r.readErr == nil {
		r.readErr = resolveErr
	}
	if resolveErr != nil {
		return nil, resolveErr
	}
	return sym, nil
}

// newRoot returns the root that a calculation's expression resolves in: the channels
// that symbols gives and the standard library with no module that a program can
// import, since a calculation imports none. cfg is how the expression is lexed. Its
// diagnostics name no channel that the expression does not, since a reader of them may
// not see each channel that symbols gives.
func newRoot(symbols arc.SymbolResolver, cfg parser.Config) *symbol.Symbol {
	return symbol.NewRoot(
		symbols,
		calculationSymbols(),
		symbol.WithParserConfig(cfg),
		symbol.WithChannelNamesHidden(true),
	)
}

func calculationSymbols() []*symbol.Symbol {
	return lo.Reject(stl.NewSymbols(), func(s *symbol.Symbol, _ int) bool {
		return s.Kind == symbol.KindModule && !s.Internal
	})
}

// AnalysisResult holds the output of a calculation analysis. When the expression fails
// analysis with diagnostics, Unresolved, Deps, and the scopes hold what the analysis
// resolved, and the other fields are zero. An expression that returns no value holds
// only its scopes.
type AnalysisResult struct {
	// ChanDataType is the inferred type of the expression when combined with
	// operations. For example, a derivative operation will convert the channels return
	// type to Float64.
	ChanDataType telem.DataType
	// ExpressionReturnType is the inferred type of the calculated expression itself.
	ExpressionReturnType types.Type
	// Deps lists the keys of channels read by the expression.
	Deps channel.Keys
	// Reads names each channel that the expression reads, by its key.
	Reads map[uint32]string
	// Unresolved lists symbol names that could not be resolved during analysis.
	Unresolved []string
	// root is the scope of the analysis, positioned in the wrapped block. It is nil
	// when the expression does not parse or a channel read fails.
	root *symbol.Symbol
}

// Scoped reports whether r holds the scopes of the expression. It is false when the
// expression does not parse or a channel read fails.
func (r AnalysisResult) Scoped() bool { return r.root != nil }

// ScopeAt returns the scope of the analysis at a line of the expression, counted from
// 1, and a column in runes, counted from 0. It returns nil when r is not Scoped.
func (r AnalysisResult) ScopeAt(line, column int) *symbol.Symbol {
	if r.root == nil {
		return nil
	}
	// The "{" of parser.WrapBlock shifts the first line one column right.
	if line == 1 {
		column++
	}
	return symbol.ScopeAt(r.root, line, column)
}

// AnalyzeExpression parses expression as the calculation that writes output, infers its
// return type, and extracts the set of channel dependencies. A derivative operation
// makes the output a float64 channel. The output is cached so that later calls can
// reference it by name. An expression that fails analysis returns
// *diagnostics.Diagnostics, with positions in the expression, which name no channel
// that the expression does not. A channel read that fails returns its error.
func (a *Analyzer) AnalyzeExpression(
	ctx context.Context,
	output channel.Channel,
	expression string,
	derivative bool,
) (AnalysisResult, error) {
	a.resolver.SymbolResolver = resolver.NewConsistent(a.symbols)
	a.resolver.unresolved = make(set.Set[string])
	a.resolver.readErr = nil
	t, err := parser.ParseBody(expression, a.cfg)
	if err != nil {
		return AnalysisResult{}, parser.UnwrapDiagnostics(err, expression)
	}
	if a.stl == nil {
		a.stl = calculationSymbols()
	}
	root := symbol.NewRoot(
		a.resolver,
		a.stl,
		symbol.WithParserConfig(a.cfg),
		symbol.WithChannelNamesHidden(true),
	)
	aCtx := acontext.NewRoot(ctx, t, root).WithConfig(a.cfg)
	dataType := statement.AnalyzeFunctionBody(aCtx)
	if a.resolver.readErr != nil {
		return AnalysisResult{}, a.resolver.readErr
	}
	if !aCtx.Diagnostics.Ok() {
		return AnalysisResult{
			Deps:       reads(aCtx, t),
			Unresolved: a.resolver.unresolved.Slice(),
			root:       root,
		}, parser.UnwrapDiagnostics(aCtx.Diagnostics, expression)
	}
	inferredDataType, ok := dataType.ToTelem()
	if !ok {
		aCtx.Diagnostics.Add(diagnostics.Errorf(
			t, "the expression of calculated channel %q returns no value", output.Name,
		))
		return AnalysisResult{root: root},
			parser.UnwrapDiagnostics(aCtx.Diagnostics, expression)
	}
	s := &symbol.Symbol{
		Name: output.Name,
		Kind: symbol.KindChannel,
		Type: types.Chan(dataType),
	}
	if output.LocalKey == 0 {
		a.resolver.temp.unstored[s.Name] = s
	} else {
		s.ID = int(output.Key())
		a.resolver.temp.names[s.Name] = s
	}
	readNames := readsOf(aCtx, t)
	if derivative {
		inferredDataType = telem.Float64T
	}
	return AnalysisResult{
		ChanDataType:         inferredDataType,
		Deps:                 keysOf(readNames),
		Reads:                readNames,
		ExpressionReturnType: dataType,
		root:                 root,
	}, nil
}

// reads returns the keys of the channels that the analysis of block t resolved, in
// order.
func reads(
	aCtx acontext.Context[parser.IBlockContext],
	t parser.IBlockContext,
) channel.Keys {
	return keysOf(readsOf(aCtx, t))
}

// readsOf returns the channels that the analysis of block t resolved, by key.
func readsOf(
	aCtx acontext.Context[parser.IBlockContext],
	t parser.IBlockContext,
) map[uint32]string {
	funcScope, err := aCtx.Scope.GetChildByParserRule(t)
	if err != nil {
		return nil
	}
	return funcScope.Channels.Read
}

// keysOf returns the keys of names, in order.
func keysOf(names map[uint32]string) channel.Keys {
	keys := make(channel.Keys, 0, len(names))
	for k := range names {
		keys = append(keys, channel.Key(k))
	}
	slices.Sort(keys)
	return keys
}
