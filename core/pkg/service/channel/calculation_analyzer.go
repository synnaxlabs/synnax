// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package channel

import (
	"context"

	"github.com/samber/lo"
	"github.com/synnaxlabs/arc"
	acontext "github.com/synnaxlabs/arc/analyzer/context"
	"github.com/synnaxlabs/arc/analyzer/statement"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/stl"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/diagnostics"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
)

type resolver struct {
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

// CalculationAnalyzer parses and type-checks calculated channel expressions. It caches
// previously analyzed channels so that later expressions can reference them by name
// without hitting the backing symbol resolver. A name that a stored channel holds
// resolves to that channel before an analyzed channel that is not stored yet.
// CalculationAnalyzer is not safe for concurrent use.
type CalculationAnalyzer struct {
	symbols  arc.SymbolResolver
	resolver *resolver
	cfg      parser.Config
	// stl holds the Arc standard library symbols, built on the first analysis.
	// symbol.NewRoot copies them into each analysis, so later analyses reuse them.
	stl []*symbol.Symbol
}

// NewCalculationAnalyzer returns an Analyzer that falls back to symbolResolver for
// symbols not yet in the internal cache.
func NewCalculationAnalyzer(
	symbolResolver arc.SymbolResolver,
	cfgs ...parser.Config,
) *CalculationAnalyzer {
	r := &resolver{}
	r.temp.names = make(map[string]*symbol.Symbol)
	r.temp.unstored = make(map[string]*symbol.Symbol)
	return &CalculationAnalyzer{
		symbols:  symbolResolver,
		resolver: r,
		cfg:      parser.ConfigOf(cfgs...),
	}
}

func (r *resolver) Resolve(ctx context.Context, name string) (*symbol.Symbol, error) {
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

// NewCalculationRoot returns the root that a calculation's expression resolves in: the
// channels that resolver gives and the standard library with no module that a program
// can import, since a calculation imports none. cfg is how the expression is lexed. Its
// diagnostics name no channel that the expression does not, since a reader of them may
// not see each channel that resolver gives.
func NewCalculationRoot(resolver arc.SymbolResolver, cfg parser.Config) *symbol.Symbol {
	return symbol.NewRoot(
		resolver,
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

// CalculationAnalysisResult holds the output of a calculation analysis. On error,
// Unresolved may be populated even though ChanDataType and Deps are zero-valued.
type CalculationAnalysisResult struct {
	// ChanDataType is the inferred type of the expression when combined with
	// operations. For example, a derivative operation will convert the channels return
	// type to Float64.
	ChanDataType telem.DataType
	// ExpressionReturnType is the inferred type of the calculated expression itself.
	ExpressionReturnType types.Type
	// Deps lists the keys of channels read by the expression.
	Deps Keys
	// Unresolved lists symbol names that could not be resolved during analysis.
	Unresolved []string
}

// Analyze parses the channel's expression, infers its return type, and extracts the set
// of channel dependencies. The analyzed channel is cached so that subsequent calls can
// reference it by name. An expression that fails analysis returns
// *diagnostics.Diagnostics, with positions in the expression, which name no channel
// that the expression does not. A channel read that fails returns its error.
func (a *CalculationAnalyzer) Analyze(
	ctx context.Context,
	ch Channel,
) (CalculationAnalysisResult, error) {
	a.resolver.SymbolResolver = NewConsistentResolver(a.symbols)
	a.resolver.unresolved = make(set.Set[string])
	a.resolver.readErr = nil
	t, err := parser.ParseBlock(parser.WrapBlock(ch.Expression), a.cfg)
	if err != nil {
		return CalculationAnalysisResult{}, parser.UnwrapDiagnostics(err, ch.Expression)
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
		return CalculationAnalysisResult{}, a.resolver.readErr
	}
	if !aCtx.Diagnostics.Ok() {
		return CalculationAnalysisResult{
			Unresolved: a.resolver.unresolved.Slice(),
		}, parser.UnwrapDiagnostics(aCtx.Diagnostics, ch.Expression)
	}
	inferredDataType, ok := dataType.ToTelem()
	if !ok {
		aCtx.Diagnostics.Add(diagnostics.Errorf(
			t, "the expression of calculated channel %q returns no value", ch.Name,
		))
		return CalculationAnalysisResult{}, parser.UnwrapDiagnostics(
			aCtx.Diagnostics,
			ch.Expression,
		)
	}
	s := &symbol.Symbol{
		Name: ch.Name,
		Kind: symbol.KindChannel,
		Type: types.Chan(dataType),
	}
	if ch.LocalKey == 0 {
		a.resolver.temp.unstored[s.Name] = s
	} else {
		s.ID = int(ch.Key())
		a.resolver.temp.names[s.Name] = s
	}
	var deps Keys
	funcScope, scopeErr := aCtx.Scope.GetChildByParserRule(t)
	if scopeErr == nil {
		for k := range funcScope.Channels.Read {
			deps = append(deps, Key(k))
		}
	}
	if lo.ContainsBy(ch.Operations, func(op Operation) bool {
		return op.Type == OperationTypeDerivative
	}) {
		inferredDataType = telem.Float64T
	}
	return CalculationAnalysisResult{
		ChanDataType:         inferredDataType,
		Deps:                 deps,
		ExpressionReturnType: dataType,
	}, nil
}
