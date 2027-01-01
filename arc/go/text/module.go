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
	"context"
	"maps"
	"slices"
	"strings"

	"github.com/synnaxlabs/arc/analyzer/codes"
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/x/diagnostics"
	"github.com/synnaxlabs/x/set"
)

// Module is a module that a Loader reads.
type Module struct {
	// Text is the text of the module.
	Text Text
	// Channels resolves the channel names of Text. May be nil.
	Channels symbol.Resolver
}

// LoaderConfig configures a Loader.
type LoaderConfig struct {
	// Source returns the module at path, or an error wrapping ErrModuleNotFound.
	Source func(ctx context.Context, path string) (Module, error)
	// Paths returns the import path of each module the root can read. May be nil.
	Paths func(ctx context.Context) ([]string, error)
	// Ambient returns the prelude symbols for each module's root. May be nil.
	Ambient func() []*symbol.Symbol
	// Config is the parser configuration for each module.
	Config parser.Config
	// ChannelNamesHidden hides channel names from the hints of each module's root, as
	// symbol.WithChannelNamesHidden does.
	ChannelNamesHidden bool
}

// unit is a loaded module, holding its lowered program and the variable nodes an
// importer reads through.
type unit struct {
	ir       ir.IR
	varNodes map[*symbol.Symbol]varEntry
	// members maps the key of a copy of a body to the variables that it declares.
	members map[string]map[*symbol.Symbol]varEntry
	// names, lines, places, and hidden hold what the status labels of the scopes need.
	names  map[string]*symbol.Symbol
	lines  map[string]int
	places map[*ir.Scope]int
	hidden set.Set[*ir.Scope]
	// unbound holds each activation whose scope is in a module loaded before this one.
	unbound map[string][]ir.Activation
	// indirect holds the key of each node that writes a channel through an argument or
	// an alias.
	indirect set.Set[string]
}

// Loader resolves import paths to analyzed modules for one root. Each path loads
// once, whether it succeeds or fails. It is not safe for concurrent use.
type Loader struct {
	cfg    LoaderConfig
	units  map[string]*unit
	failed map[string]error
	// stack holds the paths under analysis, outermost first.
	stack []string
	// cycle holds the chain of the first import cycle found. Every module on it
	// reports the cycle instead of its own failure.
	cycle []string
}

var _ symbol.ModuleResolver = (*Loader)(nil)

// NewLoader returns a Loader that reads modules through cfg.
func NewLoader(cfg LoaderConfig) *Loader {
	return &Loader{
		cfg:    cfg,
		units:  make(map[string]*unit),
		failed: make(map[string]error),
	}
}

// Resolve implements symbol.Resolver. A module's own imports resolve through the
// same Loader.
func (l *Loader) Resolve(ctx context.Context, path string) (*symbol.Symbol, error) {
	if u, ok := l.units[path]; ok {
		return u.ir.Symbols, nil
	}
	if err, ok := l.failed[path]; ok {
		return nil, err
	}
	if slices.Contains(l.stack, path) {
		l.cycle = append(slices.Clone(l.stack), path)
		return nil, l.cycleError()
	}
	u, err := l.load(ctx, path)
	if err != nil {
		l.failed[path] = err
		return nil, err
	}
	l.units[path] = u
	return u.ir.Symbols, nil
}

func (l *Loader) load(ctx context.Context, path string) (*unit, error) {
	m, err := l.cfg.Source(ctx, path)
	if err != nil {
		return nil, err
	}
	l.stack = append(l.stack, path)
	defer func() { l.stack = l.stack[:len(l.stack)-1] }()
	parsed, diag := Parse(m.Text, l.cfg.Config)
	if diag != nil && !diag.Ok() {
		return nil, compileError(path, diag)
	}
	var ambient []*symbol.Symbol
	if l.cfg.Ambient != nil {
		ambient = l.cfg.Ambient()
	}
	root := symbol.NewRoot(
		m.Channels,
		ambient,
		symbol.WithModules(l),
		symbol.WithChannelNamesHidden(l.cfg.ChannelNamesHidden),
	)
	root.Name, root.UserDefined = path, true
	u, diag := analyzeUnit(ctx, parsed, root, true, []parser.Config{l.cfg.Config})
	if diag != nil && !diag.Ok() {
		if slices.Contains(l.cycle, path) {
			return nil, l.cycleError()
		}
		return nil, compileError(path, diag)
	}
	u.ir.Symbols.Kind, u.ir.Symbols.AST = symbol.KindModule, parsed.AST
	return &u, nil
}

// loaded returns every unit the Loader holds, ordered by path.
func (l *Loader) loaded() []*unit {
	units := make([]*unit, 0, len(l.units))
	for _, path := range slices.Sorted(maps.Keys(l.units)) {
		units = append(units, l.units[path])
	}
	return units
}

// loaderOf returns the Loader installed on root, nil when root resolves no modules.
func loaderOf(root *symbol.Symbol) *Loader {
	if l, ok := root.ModuleResolver().(*Loader); ok {
		return l
	}
	return nil
}

// LoadedPaths returns the import path of every module loaded through root, at any
// depth, sorted. It is nil when root resolves no modules.
func LoadedPaths(root *symbol.Symbol) []string {
	l := loaderOf(root)
	if l == nil {
		return nil
	}
	return slices.Sorted(maps.Keys(l.units))
}

// FailedPaths returns the import path of every module that root failed to load, at any
// depth, sorted. A path that holds no module counts. It is nil when root resolves no
// modules.
func FailedPaths(root *symbol.Symbol) []string {
	l := loaderOf(root)
	if l == nil {
		return nil
	}
	return slices.Sorted(maps.Keys(l.failed))
}

// link appends each unit's program to i. A module's top-level members join the
// root stratum.
func link(i *ir.IR, units []*unit) {
	for _, u := range units {
		i.Functions = append(i.Functions, u.ir.Functions...)
		i.Nodes = append(i.Nodes, u.ir.Nodes...)
		i.Edges = append(i.Edges, u.ir.Edges...)
		for _, stratum := range u.ir.Root.Strata {
			for _, m := range stratum {
				if len(i.Root.Strata) == 0 {
					i.Root.Strata = []ir.Members{nil}
				}
				i.Root.Strata[0] = append(i.Root.Strata[0], m)
			}
		}
	}
}

// compileError reports the first error of the module at path, with its position in
// the module.
func compileError(path string, diag *diagnostics.Diagnostics) error {
	first := diag.Errors()[0]
	return codes.ImportFailed.Errorf(
		"module %q does not compile: %d:%d %s",
		path,
		first.Range.Start.Line+1,
		first.Range.Start.Character,
		first.Message,
	)
}

func (l *Loader) cycleError() error {
	return codes.ImportFailed.Errorf("import cycle: %s", strings.Join(l.cycle, " -> "))
}

// Search implements symbol.Resolver. It returns the import paths that start with term.
func (l *Loader) Search(ctx context.Context, term string) ([]*symbol.Symbol, error) {
	if l.cfg.Paths == nil {
		return nil, nil
	}
	paths, err := l.cfg.Paths(ctx)
	if err != nil {
		return nil, err
	}
	var modules []*symbol.Symbol
	for _, path := range paths {
		if strings.HasPrefix(path, term) {
			modules = append(
				modules,
				&symbol.Symbol{Name: path, Kind: symbol.KindModule},
			)
		}
	}
	return modules, nil
}
