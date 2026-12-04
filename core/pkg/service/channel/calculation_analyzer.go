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
	"fmt"

	"github.com/samber/lo"
	"github.com/synnaxlabs/arc"
	acontext "github.com/synnaxlabs/arc/analyzer/context"
	"github.com/synnaxlabs/arc/analyzer/statement"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/stl"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/x/diagnostics"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
)

type resolver struct {
	arc.SymbolResolver
	temp struct {
		// stored holds the analyzed type of each stored channel by key.
		stored map[Key]types.Type
		// unstored holds analyzed channels that are not stored yet by path. A stored
		// channel at the same path resolves first.
		unstored map[string]*symbol.Symbol
	}
	unresolved set.Set[string]
	readErr    error
}

// CalculationAnalyzer parses and type-checks calculated channel expressions. Later
// expressions resolve the channels it analyzed with their analyzed types. A path that a
// stored channel is at resolves to that channel before an analyzed channel that is not
// stored yet. CalculationAnalyzer is not safe for concurrent use.
type CalculationAnalyzer struct {
	symbols  arc.SymbolResolver
	resolver *resolver
	cfg      parser.Config
	// snap reads the folders of the analyzed channels that are not stored yet.
	snap gorp.Snapshot
	// stl holds the Arc standard library symbols, built on the first analysis.
	// symbol.NewRoot copies them into each analysis, so later analyses reuse them.
	stl []*symbol.Symbol
}

// NewCalculationAnalyzer returns an Analyzer that resolves channels through
// symbolResolver. It cannot analyze a channel that is in a folder and not stored yet.
func NewCalculationAnalyzer(
	symbolResolver arc.SymbolResolver,
	cfgs ...parser.Config,
) *CalculationAnalyzer {
	r := &resolver{}
	r.temp.stored = make(map[Key]types.Type)
	r.temp.unstored = make(map[string]*symbol.Symbol)
	return &CalculationAnalyzer{
		symbols:  symbolResolver,
		resolver: r,
		cfg:      parser.ConfigOf(cfgs...),
	}
}

// newCalculationAnalyzer returns a CalculationAnalyzer that resolves channels and
// reads folders through snap.
func (s *Service) newCalculationAnalyzer(snap gorp.Snapshot) *CalculationAnalyzer {
	a := NewCalculationAnalyzer(s.NewArcSymbolResolver(snap), parser.Config{
		AllowDashedNames: !s.ShouldValidateNames(),
	})
	a.snap = snap
	return a
}

func (r *resolver) Resolve(ctx context.Context, name string) (*symbol.Symbol, error) {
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
	if t, ok := r.temp.stored[Key(sym.ID)]; ok {
		analyzed := *sym
		analyzed.Type = t
		return &analyzed, nil
	}
	return sym, nil
}

// NewCalculationRoot returns the root that a calculation's expression resolves in: the
// channels that resolver gives and the standard library with no module that a program
// can import, since a calculation imports none. cfg is how the expression is lexed.
func NewCalculationRoot(resolver arc.SymbolResolver, cfg parser.Config) *symbol.Symbol {
	return symbol.NewRoot(resolver, calculationSymbols(), symbol.WithParserConfig(cfg))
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
// *diagnostics.Diagnostics. A channel read that fails returns its error.
func (a *CalculationAnalyzer) Analyze(
	ctx context.Context,
	ch Channel,
) (CalculationAnalysisResult, error) {
	a.resolver.SymbolResolver = NewConsistentResolver(a.symbols)
	a.resolver.unresolved = make(set.Set[string])
	a.resolver.readErr = nil
	t, err := parser.ParseBlock(fmt.Sprintf("{%s}", ch.Expression), a.cfg)
	if err != nil {
		return CalculationAnalysisResult{}, err
	}
	if a.stl == nil {
		a.stl = calculationSymbols()
	}
	root := symbol.NewRoot(a.resolver, a.stl, symbol.WithParserConfig(a.cfg))
	aCtx := acontext.NewRoot(ctx, t, root).WithConfig(a.cfg)
	dataType := statement.AnalyzeFunctionBody(aCtx)
	if a.resolver.readErr != nil {
		return CalculationAnalysisResult{}, a.resolver.readErr
	}
	if !aCtx.Diagnostics.Ok() {
		return CalculationAnalysisResult{
			Unresolved: a.resolver.unresolved.Slice(),
		}, aCtx.Diagnostics
	}
	inferredDataType, ok := dataType.ToTelem()
	if !ok {
		aCtx.Diagnostics.Add(diagnostics.Errorf(
			t, "the expression of calculated channel %q returns no value", ch.Name,
		))
		return CalculationAnalysisResult{}, aCtx.Diagnostics
	}
	chanType := types.Chan(dataType)
	if ch.LocalKey != 0 {
		a.resolver.temp.stored[ch.Key()] = chanType
	} else if placeErr := a.placeUnstored(ctx, ch, chanType); placeErr != nil {
		return CalculationAnalysisResult{}, placeErr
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

// placeUnstored makes ch, which is not stored yet, resolve at its path with type t.
func (a *CalculationAnalyzer) placeUnstored(
	ctx context.Context,
	ch Channel,
	t types.Type,
) error {
	path := ch.Name
	if ch.Group != nil {
		if a.snap == nil {
			return errors.Newf(
				"cannot analyze channel %q: it is in a folder and not stored yet",
				ch.Name,
			)
		}
		paths, err := Paths(ctx, a.snap, []Channel{ch})
		if err != nil {
			return err
		}
		path = PathTexts(paths)[0]
	}
	a.resolver.temp.unstored[path] = &symbol.Symbol{
		Name: path,
		Kind: symbol.KindChannel,
		Type: t,
	}
	return nil
}
