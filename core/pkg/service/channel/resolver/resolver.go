// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package resolver resolves the channels of a channel service into Arc symbols, and
// runs compiles that read channels against a consistent view of them.
package resolver

import (
	"context"
	"strings"
	"sync"

	"github.com/samber/lo"
	"github.com/synnaxlabs/arc"
	arcunits "github.com/synnaxlabs/arc/analyzer/units"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/unit"
)

// New returns a resolver that maps the channels of channels to Arc symbols by path,
// name, or key, for analyzing and compiling Arc expressions such as calculations. It
// looks up channels in snap, as the text of a record of reader names them: a name or a
// path starts at the top of the project reader or of Global, or of Global alone when
// reader is nil. A key finds a channel of any project. units are the units that the
// record names for its channels. A channel with none there has the unit of its new
// samples.
func New(
	channels *channel.Service,
	snap gorp.Snapshot,
	reader *project.Key,
	units ...channel.UnitUse,
) arc.SymbolResolver {
	return &symbolResolver{
		channels: channels, snap: snap, reader: reader, units: units,
	}
}

// Text is the text of a record that names channels, and where it reads the names.
type Text struct {
	// Source is the Arc text.
	Source string
	// Project is the project whose channels Source can name beside the global ones, or
	// nil for a global record.
	Project *project.Key
	// Output is the channel whose project the record takes, such as the output of a
	// calculation, or zero for a record that holds its own.
	Output channel.Key
}

// Source returns the resolver of the channels for a program of the project reader that
// names units.
type Source = func(reader *project.Key, units ...channel.UnitUse) arc.SymbolResolver

// ByReader returns a Source that returns New of channels and snap.
func ByReader(channels *channel.Service, snap gorp.Snapshot) Source {
	return func(reader *project.Key, units ...channel.UnitUse) arc.SymbolResolver {
		return New(channels, snap, reader, units...)
	}
}

// ForEvery returns a Source that returns r for every program.
func ForEvery(r arc.SymbolResolver) Source {
	return func(*project.Key, ...channel.UnitUse) arc.SymbolResolver { return r }
}

// NewSubject returns a resolver like New that sees only the channels that a subject can
// retrieve. A path passes only folders that the subject can retrieve. access returns
// whether the subject can retrieve a record, and the resolver calls it at each lookup.
func NewSubject(
	channels *channel.Service,
	snap gorp.Snapshot,
	reader *project.Key,
	access func(context.Context) (func(resource.ID) bool, error),
	units ...channel.UnitUse,
) arc.SymbolResolver {
	return &symbolResolver{
		channels: channels,
		snap:     snap,
		reader:   reader,
		access:   access,
		units:    units,
	}
}

// symbolResolver resolves cluster channels into Arc symbols by path, name, or key.
// Cluster channels can appear or disappear at runtime, so they cannot be snapshotted
// into the ambient prelude at analysis time.
type symbolResolver struct {
	channels *channel.Service
	snap     gorp.Snapshot
	// reader is the project of the record that holds the text, or nil for a global one.
	reader *project.Key
	// access returns a check of whether the subject of the resolver can retrieve a
	// record, or is nil when the resolver sees every channel and folder.
	access func(context.Context) (func(resource.ID) bool, error)
	// units holds the units that the program names for its channels.
	units []channel.UnitUse
}

var _ symbol.Resolver = (*symbolResolver)(nil)

// valueType returns the Arc type of the samples of ch, with the data type and the unit
// that a record with units reads ch in when Arc has that unit.
func valueType(ch channel.Channel, units []channel.UnitUse) types.Type {
	key, text := channel.UnitOf(ch, units)
	t := types.FromTelem(channel.DataTypeIn(ch, key))
	if !unit.Measures(ch.DataType) {
		return t
	}
	return arcunits.In(t, text)
}

func (r *symbolResolver) toSymbol(ch channel.Channel) *symbol.Symbol {
	return &symbol.Symbol{
		Name:       ch.Handle,
		Kind:       symbol.KindChannel,
		Type:       types.Chan(valueType(ch, r.units)),
		ID:         int(ch.Key()),
		Renameable: !r.channels.IsBuiltin(ch.Key()),
	}
}

// retrieve returns a query that sees only what the subject of r can retrieve.
func (r *symbolResolver) retrieve(ctx context.Context) (channel.Retrieve, error) {
	q := r.channels.NewRetrieve().InUnit(lo.FromPtr(r.reader))
	if r.access == nil {
		return q, nil
	}
	allowed, err := r.access(ctx)
	if err != nil {
		return channel.Retrieve{}, err
	}
	return q.Allow(allowed).Where(channel.Match(func(
		_ gorp.Context,
		_ channel.Retrieve,
		ch *channel.Channel,
	) (bool, error) {
		return allowed(ch.ResourceID()), nil
	})), nil
}

// Resolve resolves a single cluster channel by path, which with no '.' is the channel
// with that handle at the top level. Digits are never a key. A resolved path is the
// name of its symbol. Arc text is case-sensitive, so a path in another case resolves
// nothing, and the error gives the path as the Core stores it.
func (r *symbolResolver) Resolve(
	ctx context.Context,
	name string,
) (*symbol.Symbol, error) {
	q, err := r.retrieve(ctx)
	if err != nil {
		return nil, err
	}
	var ch channel.Channel
	if err = q.Where(channel.MatchPaths(name)).
		Entry(&ch).
		Exec(ctx, r.snap); err != nil {
		if errors.Is(err, query.ErrNotFound) {
			return nil, errors.Wrapf(query.ErrNotFound, "no channel at %q", name)
		}
		return nil, err
	}
	paths, err := channel.Paths(ctx, r.snap, []channel.Channel{ch})
	if err != nil {
		return nil, err
	}
	if path := channel.PathTexts(paths)[0]; path != name {
		return nil, errors.Wrapf(
			query.ErrNotFound, "no channel at %q, but there is one at %q", name, path,
		)
	}
	sym := r.toSymbol(ch)
	if strings.IndexByte(name, channel.PathSeparator) >= 0 {
		sym.Name = name
	}
	return sym, nil
}

// ResolveKey resolves the cluster channel with key.
func (r *symbolResolver) ResolveKey(
	ctx context.Context,
	key uint32,
) (*symbol.Symbol, error) {
	q, err := r.retrieve(ctx)
	if err != nil {
		return nil, err
	}
	var ch channel.Channel
	if err = q.Where(channel.MatchKeys(channel.Key(key))).
		Entry(&ch).
		Exec(ctx, r.snap); err != nil {
		return nil, err
	}
	return r.toSymbol(ch), nil
}

// Search fuzzy-searches the cluster channels that are not built-in by name. The name of
// each symbol is the path of its channel. A channel of a project other than the reader
// of r is left out, since no path of the reader names it. So is a channel in a folder
// that the subject of r cannot retrieve, since its path names that folder.
func (r *symbolResolver) Search(
	ctx context.Context,
	name string,
) ([]*symbol.Symbol, error) {
	q, err := r.retrieve(ctx)
	if err != nil {
		return nil, err
	}
	var results []channel.Channel
	if err = q.
		Where(channel.MatchBuiltin(false)).
		Where(r.matchReader()).
		Search(name).
		Entries(&results).Exec(ctx, r.snap); err != nil {
		return nil, err
	}
	results, paths, err := r.visiblePaths(ctx, results)
	if err != nil {
		return nil, err
	}
	symbols := make([]*symbol.Symbol, len(results))
	for i, ch := range results {
		symbols[i] = r.toSymbol(ch)
		symbols[i].Name = paths[i]
	}
	return symbols, nil
}

// matchReader returns a filter for the channels that the reader of r can name.
func (r *symbolResolver) matchReader() channel.Filter {
	reader := lo.FromPtr(r.reader)
	return channel.Match(func(
		_ gorp.Context,
		_ channel.Retrieve,
		ch *channel.Channel,
	) (bool, error) {
		return ch.Project == nil || *ch.Project == reader, nil
	})
}

// visiblePaths returns each of channels whose folders the subject of r can retrieve,
// and the path of each.
func (r *symbolResolver) visiblePaths(
	ctx context.Context,
	channels []channel.Channel,
) ([]channel.Channel, []string, error) {
	paths, err := channel.Paths(ctx, r.snap, channels)
	if err != nil {
		return nil, nil, err
	}
	texts := channel.PathTexts(paths)
	if r.access == nil {
		return channels, texts, nil
	}
	allowed, err := r.access(ctx)
	if err != nil {
		return nil, nil, err
	}
	var (
		visible      = make([]channel.Channel, 0, len(channels))
		visibleTexts = make([]string, 0, len(channels))
	)
	for i, ch := range channels {
		if paths[i].Visible(allowed) {
			visible = append(visible, ch)
			visibleTexts = append(visibleTexts, texts[i])
		}
	}
	return visible, visibleTexts, nil
}

// NewConsistent returns a resolver that answers each name and key the way r first
// answered it. Arc resolves a name several times in one analysis or compile, and a
// rename that commits part way through would otherwise give that pass both answers.
// Use one per analysis or compile. It is safe for concurrent use.
func NewConsistent(r arc.SymbolResolver) arc.SymbolResolver {
	return &consistentResolver{
		SymbolResolver: r,
		resolved:       make(map[lookup]resolution),
	}
}

// NewChecked returns a consistent resolver that looks up the channels of channels in
// snap for reader in units, as New does, and records each name and key it looks up in
// lookups, for CompileConsistent.
func NewChecked(
	channels *channel.Service,
	snap gorp.Snapshot,
	reader *project.Key,
	lookups *Lookups,
	units ...channel.UnitUse,
) arc.SymbolResolver {
	return &consistentResolver{
		SymbolResolver: New(channels, snap, reader, units...),
		resolved:       make(map[lookup]resolution),
		record: func(l lookup, first resolution) {
			lookups.Record(func(ctx context.Context, snap gorp.Snapshot) (bool, error) {
				return first.same(l.run(ctx, New(channels, snap, reader, units...)))
			})
		},
	}
}

// lookup is one lookup of a consistent resolver: by key, or else by name.
type lookup struct {
	name  string
	key   uint32
	byKey bool
}

func (l lookup) run(ctx context.Context, r arc.SymbolResolver) (*symbol.Symbol, error) {
	if l.byKey {
		return r.ResolveKey(ctx, l.key)
	}
	return r.Resolve(ctx, l.name)
}

type resolution struct {
	sym *symbol.Symbol
	err error
}

// same reports whether a second lookup, which returned sym and err, gives the answer of
// res: the same symbol ID, type, and name, or not found both times. It returns err when
// the second lookup fails for another reason.
func (res resolution) same(sym *symbol.Symbol, err error) (bool, error) {
	notFound := errors.Is(err, query.ErrNotFound)
	if err != nil && !notFound {
		return false, err
	}
	if res.err != nil || notFound {
		return notFound && errors.Is(res.err, query.ErrNotFound), nil
	}
	return res.sym.ID == sym.ID &&
		res.sym.Name == sym.Name &&
		types.Equal(res.sym.Type, sym.Type), nil
}

type consistentResolver struct {
	arc.SymbolResolver
	// record is called once for each name and key that the resolver looks up. It is nil
	// when the resolver records nothing.
	record   func(l lookup, first resolution)
	mu       sync.Mutex
	resolved map[lookup]resolution
}

func (r *consistentResolver) Resolve(
	ctx context.Context,
	name string,
) (*symbol.Symbol, error) {
	return r.resolve(ctx, lookup{name: name})
}

func (r *consistentResolver) ResolveKey(
	ctx context.Context,
	key uint32,
) (*symbol.Symbol, error) {
	return r.resolve(ctx, lookup{key: key, byKey: true})
}

func (r *consistentResolver) resolve(
	ctx context.Context,
	l lookup,
) (*symbol.Symbol, error) {
	r.mu.Lock()
	res, ok := r.resolved[l]
	if !ok {
		res.sym, res.err = l.run(ctx, r.SymbolResolver)
		r.resolved[l] = res
		if r.record != nil {
			r.record(l, res)
		}
	}
	r.mu.Unlock()
	if res.err != nil {
		return nil, res.err
	}
	sym := *res.sym
	return &sym, nil
}
