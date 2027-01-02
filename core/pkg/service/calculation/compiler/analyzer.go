// Copyright 2027 Synnax Labs, Inc.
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
	arcunits "github.com/synnaxlabs/arc/analyzer/units"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/stl"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/channel/resolver"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/diagnostics"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
)

type cachingResolver struct {
	arc.SymbolResolver
	temp struct {
		// stored holds the analyzed type of the samples of each stored channel by key.
		stored map[channel.Key]types.Type
		// unstored holds analyzed channels that are not stored yet by place. A stored
		// channel at the same path resolves first.
		unstored map[unstoredPlace]*symbol.Symbol
	}
	// reader is the project of the output of the analysis, or nil for a global one.
	reader     *project.Key
	unresolved set.Set[string]
	readErr    error
	// resolved holds the key of each channel that the analysis resolved, in the order
	// of its first use.
	resolved channel.Keys
}

// unstoredPlace is the place of an analyzed channel that is not stored yet.
type unstoredPlace struct {
	// project is the project of the channel, or zero for a global one.
	project project.Key
	path    string
}

// Analyzer parses and type-checks the expressions of calculations. Later expressions
// resolve the outputs it analyzed with their analyzed types. A path that a stored
// channel is at resolves to that channel before an analyzed output that is not stored
// yet. Analyzer is not safe for concurrent use.
type Analyzer struct {
	symbols  resolver.Source
	resolver *cachingResolver
	// snap reads the folders of the analyzed outputs that are not stored yet, and the
	// channels that each analysis keeps.
	snap gorp.Snapshot
	// channels reads the channels that each analysis keeps.
	channels *channel.Service
	// lookups records the reads of the channels that each analysis keeps. It is nil
	// when no caller checks them again.
	lookups *resolver.Lookups
	// stl holds the Arc standard library symbols, built on the first analysis.
	// symbol.NewRoot copies them into each analysis, so later analyses reuse them.
	stl []*symbol.Symbol
	// allowed returns whether the reader of the diagnostics may retrieve a record. With
	// none, the diagnostics name no channel that the expression does not.
	allowed func(resource.ID) bool
}

// NewAnalyzer returns an Analyzer that resolves the channels of an expression through
// the resolver that symbols returns for the project of its output and the units of its
// calculation, such as those of resolver.ByReader. snap reads the folders of the
// outputs that are not stored yet. With a nil snap, the Analyzer cannot analyze an
// output that is in a folder and not stored yet.
func NewAnalyzer(
	symbols resolver.Source,
	snap gorp.Snapshot,
) *Analyzer {
	r := &cachingResolver{}
	r.temp.stored = make(map[channel.Key]types.Type)
	r.temp.unstored = make(map[unstoredPlace]*symbol.Symbol)
	return &Analyzer{
		symbols:  symbols,
		resolver: r,
		snap:     snap,
	}
}

// WithChannels makes a read, in its snapshot, the channels that an analysis keeps
// through channels, and record the reads in lookups for resolver.CompileConsistent.
// lookups may be nil when no caller checks the reads again. It returns a.
func (a *Analyzer) WithChannels(
	channels *channel.Service,
	lookups *resolver.Lookups,
) *Analyzer {
	a.channels, a.lookups = channels, lookups
	return a
}

// WithAllowed makes the diagnostics of a name the channels that the reader may see:
// those that allowed accepts, with each of their folders. Use it only when a search of
// the symbols of a finds only such channels. It returns a.
func (a *Analyzer) WithAllowed(allowed func(resource.ID) bool) *Analyzer {
	a.allowed = allowed
	return a
}

// reset readies r for an analysis that resolves channels through guard for reader.
func (r *cachingResolver) reset(guard *resolver.BareGuard, reader *project.Key) {
	r.SymbolResolver = guard
	r.reader = reader
	r.unresolved = make(set.Set[string])
	r.readErr = nil
	r.resolved = nil
}

// textOrder returns the keys of reads in the order that the analysis first resolved
// them.
func (r *cachingResolver) textOrder(reads map[uint32]string) channel.Keys {
	return lo.Filter(r.resolved, func(k channel.Key, _ int) bool {
		_, ok := reads[uint32(k)]
		return ok
	})
}

func (r *cachingResolver) Resolve(
	ctx context.Context,
	name string,
) (*symbol.Symbol, error) {
	sym, resolveErr := r.SymbolResolver.Resolve(ctx, name)
	if errors.Is(resolveErr, query.ErrNotFound) {
		if s, ok := r.unstored(name); ok {
			return s, nil
		}
		r.unresolved.Add(name)
	} else if resolveErr != nil && r.readErr == nil {
		r.readErr = resolveErr
	}
	if resolveErr != nil {
		return nil, resolveErr
	}
	if sym.Kind == symbol.KindChannel && !slices.Contains(
		r.resolved,
		channel.Key(sym.ID),
	) {
		r.resolved = append(r.resolved, channel.Key(sym.ID))
	}
	if t, ok := r.temp.stored[channel.Key(sym.ID)]; ok {
		analyzed := *sym
		analyzed.Type = types.Chan(arcunits.InUnitOf(t, sym.Type.Unwrap()))
		return &analyzed, nil
	}
	return sym, nil
}

// unstored returns the analyzed channel at path that is not stored yet, in the project
// of r or in Global.
func (r *cachingResolver) unstored(path string) (*symbol.Symbol, bool) {
	at := unstoredPlace{project: lo.FromPtr(r.reader), path: path}
	if s, ok := r.temp.unstored[at]; ok {
		return s, true
	}
	s, ok := r.temp.unstored[unstoredPlace{path: path}]
	return s, ok
}

// analysisRoot returns the root of one analysis. Its diagnostics name no channel that
// the expression does not, unless a has a reader (WithAllowed).
func (a *Analyzer) analysisRoot() *symbol.Symbol {
	if a.stl == nil {
		a.stl = calculationSymbols()
	}
	return symbol.NewRoot(
		a.resolver,
		a.stl,
		symbol.WithChannelNamesHidden(a.allowed == nil),
	)
}

// newRoot returns the root that the expression of a calculation resolves in: the
// channels that symbols gives, the symbols of calculationSymbols, and extra. Its
// diagnostics name no channel that the expression does not, since no reader filters
// symbols.
func newRoot(
	symbols arc.SymbolResolver,
	extra ...*symbol.Symbol,
) *symbol.Symbol {
	return symbol.NewRoot(
		symbols,
		append(calculationSymbols(), extra...),
		symbol.WithChannelNamesHidden(true),
	)
}

// calculationSymbols returns the symbols that a calculation can use beside channels:
// the standard library with no module that a program can import, since a calculation
// imports none, and the time module of timeModule.
func calculationSymbols() []*symbol.Symbol {
	return append(
		lo.Reject(stl.NewSymbols(), func(s *symbol.Symbol, _ int) bool {
			return s.Kind == symbol.KindModule && !s.Internal
		}),
		timeModule(),
	)
}

// AnalysisResult holds the output of a calculation analysis. When the expression fails
// analysis with diagnostics, Unresolved, Deps, and the scopes hold what the analysis
// resolved, and the other fields are zero. Other errors give a zero result.
type AnalysisResult struct {
	// ChanDataType is the data type of the output: float64 for a derivative, else the
	// return type of the expression.
	ChanDataType telem.DataType
	// ExpressionReturnType is the inferred type of the calculated expression itself.
	ExpressionReturnType types.Type
	// Deps lists the keys of channels read by the expression.
	Deps channel.Keys
	// TextOrder lists the keys of Deps in the order of their first use in the
	// expression.
	TextOrder channel.Keys
	// Reads names each channel that the expression reads, by its key.
	Reads map[uint32]string
	// Unresolved lists symbol names that could not be resolved during analysis.
	Unresolved []string
	// Stateful is true when the expression declares a variable that keeps its value
	// from one output to the next.
	Stateful bool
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
// return type, and extracts the set of channel dependencies. The names in expression
// read the channels of the project of output and of Global. A derivative makes the
// output a float64 channel. Later calls resolve the output with its analyzed type, in
// the unit of the channel. units holds the units that the calculation names. kept
// holds the channels that the stored calculation reads: an expression whose bare name
// reads another channel in place of one of kept fails, as resolver.BareGuard describes.
// Analyzing with kept needs WithChannels. An expression that fails analysis returns
// *diagnostics.Diagnostics, with positions in the expression. A channel read that fails
// returns its error.
func (a *Analyzer) AnalyzeExpression(
	ctx context.Context,
	output channel.Channel,
	expression string,
	derivative bool,
	units []channel.UnitUse,
	kept ...channel.Key,
) (AnalysisResult, error) {
	guard, err := a.guard(ctx, output.Project, units, kept)
	if err != nil {
		return AnalysisResult{}, err
	}
	a.resolver.reset(guard, output.Project)
	t, parseErr := parser.ParseBody(expression)
	if t == nil {
		return AnalysisResult{}, parser.UnwrapDiagnostics(parseErr, expression)
	}
	root := a.analysisRoot()
	guard.Bind(root)
	aCtx := acontext.NewRoot(ctx, t, root)
	dataType := statement.AnalyzeFunctionBody(aCtx)
	inferredDataType, hasValue := dataType.ToTelem()
	noValue := diagnostics.Errorf(
		t, "the expression of calculated channel %q returns no value", output.Name,
	)
	if parseErr != nil {
		if !hasValue && aCtx.Diagnostics.Ok() {
			aCtx.Diagnostics.Add(noValue)
		}
		aCtx.Diagnostics.Merge(*parseErr)
	}
	if a.resolver.readErr != nil {
		return AnalysisResult{}, a.resolver.readErr
	}
	failed, err := refusal(ctx, aCtx, guard)
	if err != nil {
		return AnalysisResult{}, err
	}
	if failed != nil {
		return AnalysisResult{
			Deps:       reads(aCtx, t),
			Unresolved: a.resolver.unresolved.Slice(),
			root:       root,
		}, parser.UnwrapDiagnostics(failed, expression)
	}
	if !hasValue {
		aCtx.Diagnostics.Add(noValue)
		return AnalysisResult{
			Deps: reads(aCtx, t),
			root: root,
		}, parser.UnwrapDiagnostics(aCtx.Diagnostics, expression)
	}
	placed := arcunits.In(dataType, "")
	if derivative {
		inferredDataType, placed = telem.Float64T, types.F64()
	}
	if err = a.place(ctx, output, placed); err != nil {
		return AnalysisResult{}, err
	}
	readNames := readsOf(aCtx, t)
	return AnalysisResult{
		ChanDataType:         inferredDataType,
		Deps:                 keysOf(readNames),
		TextOrder:            a.resolver.textOrder(readNames),
		Reads:                readNames,
		ExpressionReturnType: dataType,
		Stateful:             declaresState(root),
		root:                 root,
	}, nil
}

// place makes later calls resolve output with samples of the type t.
func (a *Analyzer) place(
	ctx context.Context,
	output channel.Channel,
	t types.Type,
) error {
	if !output.Key().Assigned() {
		return a.placeUnstored(ctx, output, t)
	}
	a.resolver.temp.stored[output.Key()] = t
	return nil
}

// declaresState returns true when scope or a scope in it declares a stateful variable.
func declaresState(scope *symbol.Symbol) bool {
	return scope.Kind == symbol.KindStatefulVariable ||
		slices.ContainsFunc(scope.Children(), declaresState)
}

// guard returns the channel resolver of an analysis for reader, with the units that the
// calculation names, that keeps the channels with keys kept.
func (a *Analyzer) guard(
	ctx context.Context,
	reader *project.Key,
	units []channel.UnitUse,
	kept []channel.Key,
) (*resolver.BareGuard, error) {
	if len(kept) > 0 && a.channels == nil {
		return nil, errors.New(
			"cannot analyze an expression that keeps channels with no channel service",
		)
	}
	lookups := a.lookups
	if lookups == nil {
		lookups = new(resolver.Lookups)
	}
	return resolver.NewBareGuard(
		ctx,
		a.channels,
		a.snap,
		lookups,
		resolver.NewConsistent(a.symbols(reader, units...)),
		kept,
		a.allowed,
	)
}

// refusal returns the diagnostics of the analysis, or else those of the check of guard
// over the channels that the analysis resolved by name. It returns nil for both when
// the analysis passes, and an error when the check fails to read.
func refusal(
	ctx context.Context,
	aCtx acontext.Context[parser.IBlockContext],
	guard *resolver.BareGuard,
) (*diagnostics.Diagnostics, error) {
	if !aCtx.Diagnostics.Ok() {
		return aCtx.Diagnostics, nil
	}
	err := guard.Check(ctx, nil)
	if err == nil {
		return nil, nil
	}
	if diag, ok := errors.AsType[*diagnostics.Diagnostics](err); ok {
		return diag, nil
	}
	return nil, err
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
	return lo.Must(aCtx.Scope.GetChildByParserRule(t)).Channels.Read
}

// keysOf returns the keys of names, sorted.
func keysOf(names map[uint32]string) channel.Keys {
	keys := make(channel.Keys, 0, len(names))
	for k := range names {
		keys = append(keys, channel.Key(k))
	}
	slices.Sort(keys)
	return keys
}

// placeUnstored makes output, which is not stored yet, resolve at its path with samples
// of the type t. An output in a folder that does not exist has no path, so it places
// none.
func (a *Analyzer) placeUnstored(
	ctx context.Context,
	output channel.Channel,
	t types.Type,
) error {
	path := output.Name
	if output.Group != nil {
		if a.snap == nil {
			return errors.Newf(
				"cannot analyze channel %q: it is in a folder and not stored yet",
				output.Name,
			)
		}
		paths, err := channel.Paths(ctx, a.snap, []channel.Channel{output})
		if errors.Is(err, query.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		path = channel.PathTexts(paths)[0]
	}
	_, unit := channel.UnitOf(output, nil)
	at := unstoredPlace{project: lo.FromPtr(output.Project), path: path}
	a.resolver.temp.unstored[at] = &symbol.Symbol{
		Name: path,
		Kind: symbol.KindChannel,
		Type: types.Chan(arcunits.In(t, unit)),
	}
	return nil
}
