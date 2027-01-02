// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package service

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/synnaxlabs/arc/graph"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	arcversions "github.com/synnaxlabs/synnax/pkg/service/arc/versions"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/channel/resolver"
	"github.com/synnaxlabs/synnax/pkg/service/channel/retired"
	channelv1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/imex/report"
	"github.com/synnaxlabs/synnax/pkg/service/license"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/stringer"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
	"golang.org/x/text/unicode/norm"
)

// programImport moves the Arc of a v0.62 file off the index channels, as
// retirePass.convert moved each stored one.
type programImport struct {
	indexImport
	arcs *arc.Service
}

// retired returns the index channels that a, the Arc of a v0.62 file, can name, and
// how it moves off them.
func (i programImport) retired(
	ctx context.Context,
	tx gorp.Tx,
	a arc.Arc,
	opts imex.ImportOptions,
) (arc.RetiredIndexes, error) {
	p, err := i.open(ctx, tx, opts)
	if err != nil {
		return arc.RetiredIndexes{}, err
	}
	p.tx = tx
	names, err := p.bind(ctx, arcProgram(i.arcs, a))
	if err != nil {
		return arc.RetiredIndexes{}, err
	}
	return arc.RetiredIndexes{Names: names, Convert: p.convert}, nil
}

// open returns the pass of an import with opts, which reads snap.
func (i programImport) open(
	ctx context.Context,
	snap gorp.Snapshot,
	opts imex.ImportOptions,
) (importPass, error) {
	clocks, err := i.clocks(ctx, snap)
	if err != nil {
		return importPass{}, err
	}
	allows := allowsOf(opts)
	return importPass{
		programImport: i,
		opts:          opts,
		snap:          snap,
		clocks:        clocks,
		names: importNames{
			Resolver: resolver.New(i.channels, snap, nil),
			gone:     make(map[string]channel.Key),
			stands:   make(map[channel.Key]channel.Key),
			shared:   make(set.Set[string]),
		},
		allows: allows,
		readable: func(id resource.ID) bool {
			return allows(access.ActionRetrieve, id)
		},
	}, nil
}

// clocks returns the entries of channel.RetiredClocks, except those of the time
// channels that the upgrade made calculated channels under their own key. An Arc uses
// such a channel like any other.
func (i programImport) clocks(
	ctx context.Context,
	snap gorp.Snapshot,
) (map[channel.Key]channel.RetiredClock, error) {
	clocks, err := channel.RetiredClocks(ctx, snap)
	if err != nil || len(clocks) == 0 {
		return clocks, err
	}
	var calcs []calculation.Calculation
	if err = i.calculations.NewRetrieve().
		Where(calculation.MatchOutputs(slices.Collect(maps.Keys(clocks))...)).
		Entries(&calcs).
		Exec(ctx, snap); err != nil {
		return nil, err
	}
	for _, c := range calcs {
		delete(clocks, c.Output)
	}
	return clocks, nil
}

// planMove implements imex.ServiceConfig.PlanMove. A node of a graph Arc that uses an
// index channel moves as retired moves it. It plans nothing for the texts of an Arc,
// which hold names and no key.
func (i programImport) planMove(
	ctx context.Context,
	snap gorp.Snapshot,
	env imex.Envelope,
	opts imex.ImportOptions,
	target gorp.Target,
) (path string, moves bool, err error) {
	if !isArc(env) || !isV062(env) || target.Table != string(resource.TypeChannel) {
		return i.indexImport.planMove(ctx, snap, env, opts, target)
	}
	key, err := channel.ParseKey(target.Key)
	if err != nil {
		return "", false, err
	}
	p, err := i.open(ctx, snap, opts)
	if err != nil {
		return "", false, err
	}
	if _, ok := p.clocks[key]; !ok {
		return "", false, nil
	}
	a, err := arcversions.DecodeImExEnvelope(ctx, env)
	if err != nil {
		return "", false, err
	}
	if _, err = p.bind(ctx, arcProgram(p.arcs, a)); err != nil {
		return "", false, err
	}
	m, err := p.plan(ctx, a)
	if err != nil {
		// The import then keeps the Arc as it is, with a warning.
		return "", false, ctx.Err()
	}
	held := arcProgram(p.arcs, withProgram(a, m.Program)).held
	path, moves, err = m.target(ctx, p, key)
	// A node that sets a level moves to each data channel, and is no read.
	return path, moves || !slices.Contains(held, key), err
}

// importPass is the import of one Arc of a v0.62 file.
type importPass struct {
	programImport
	// tx takes what the import writes. It is nil for an import that is only planned.
	tx   gorp.Tx
	opts imex.ImportOptions
	// snap is what the import reads.
	snap   gorp.Snapshot
	clocks map[channel.Key]channel.RetiredClock
	// names resolves the names of the file.
	names importNames
	// allows reports whether the importer can do an action to a record, and readable
	// whether it can retrieve one.
	allows   func(access.Action, resource.ID) bool
	readable func(resource.ID) bool
}

// importNames resolves the names of a v0.62 file: those of the live channels, and the
// old name and path of each index channel that nothing else has.
type importNames struct {
	symbol.Resolver
	// gone holds the keys of the index channels by name and path in NFC.
	gone map[string]channel.Key
	// stands holds the index channel that each live channel at its old name is for.
	stands map[channel.Key]channel.Key
	// shared holds the names in NFC that an index channel had and that another index or
	// live channel has too. The import warns of each.
	shared set.Set[string]
}

// Resolve implements symbol.Resolver.
func (n importNames) Resolve(
	ctx context.Context,
	name string,
) (*symbol.Symbol, error) {
	sym, err := n.Resolver.Resolve(ctx, name)
	if err == nil {
		if clock, ok := n.stands[channel.Key(sym.ID)]; ok {
			return indexSymbol(name, clock), nil
		}
		return sym, nil
	}
	if clock, ok := n.gone[norm.NFC.String(name)]; ok &&
		errors.Is(err, query.ErrNotFound) {
		return indexSymbol(name, clock), nil
	}
	return nil, err
}

// indexSymbol returns the symbol of the index channel with key, as a v0.62 Core made
// it.
func indexSymbol(name string, key channel.Key) *symbol.Symbol {
	return &symbol.Symbol{
		Name: name,
		Kind: symbol.KindChannel,
		Type: types.Chan(types.TimeStamp()),
		ID:   int(key),
	}
}

// indexChannel returns the channel that the index of clock was.
func indexChannel(clock channel.RetiredClock) channel.Channel {
	return channel.Channel{
		RawKey:   clock.Key,
		Handle:   clock.Path[strings.LastIndexByte(clock.Path, channel.PathSeparator)+1:],
		DataType: telem.TimestampT,
	}
}

// bind fills p.names with each index channel that prog can name and that has a data
// channel, and returns those that no live channel stands for. A name that another
// channel holds too binds as it does with no index channel.
func (p importPass) bind(
	ctx context.Context,
	prog storedProgram,
) ([]channel.Channel, error) {
	var names []channel.Channel
	holders := make(map[string]int)
	canName := prog.namer()
	for _, key := range slices.Sorted(maps.Keys(p.clocks)) {
		index := indexChannel(p.clocks[key])
		if !canName(norm.NFC.String(index.Handle)) {
			continue
		}
		users, _, err := retrieveReadable(
			ctx, p.snap, p.clocks[key].Users, p.readable,
		)
		if err != nil {
			return nil, err
		}
		if len(users) > 0 {
			names = append(names, index)
			holders[index.Handle]++
		}
	}
	var gone []channel.Channel
	for _, index := range names {
		stand, others, err := p.standing(ctx, index)
		if err != nil {
			return nil, err
		}
		if stand == 0 {
			gone = append(gone, index)
		}
		path, name := norm.NFC.String(p.clocks[index.Key()].Path),
			norm.NFC.String(index.Handle)
		// At the top level the path is the name, which can be shared.
		if path != name {
			p.names.gone[path] = index.Key()
		}
		if others > 0 || holders[index.Handle] > 1 {
			p.names.shared.Add(name)
			continue
		}
		p.names.gone[name] = index.Key()
		if stand != 0 {
			p.names.stands[stand] = index.Key()
		}
	}
	return gone, nil
}

// standing returns the live channel with the name of index that is for it, or 0: the
// index itself when it stays, or its calculated channel. It also returns the number of
// other channels with that name, in any folder.
func (p importPass) standing(
	ctx context.Context,
	index channel.Channel,
) (stand channel.Key, others int, err error) {
	kept, _, err := p.kept(ctx, p.snap, p.clocks[index.Key()], p.readable)
	if err != nil {
		return 0, 0, err
	}
	var live []channel.Channel
	if err = p.channels.NewRetrieve().
		Where(channel.MatchHandles(index.Handle)).
		Entries(&live).
		Exec(ctx, p.snap); err != nil {
		return 0, 0, err
	}
	for _, c := range live {
		if c.Key() == index.Key() || c.Key() == kept.Key() {
			stand = c.Key()
		} else {
			others++
		}
	}
	return stand, others, nil
}

// convert moves a off the index channels (retired.Convert), writes its graph as text
// (convertGraph), and reports what changed and what a person must change, as the
// upgrade did. When it cannot plan the move, or the Core refuses a new channel, a keeps
// its old time channels, with a warning. It fails when a write fails for another
// reason, or when a read fails while it writes the text.
func (p importPass) convert(ctx context.Context, a *arc.Arc) error {
	name := a.Base().Name
	m, err := p.plan(ctx, *a)
	var to map[channel.Key]channel.Key
	if err == nil && m.Parsed {
		to, err = p.create(ctx, m.extra)
		if err != nil &&
			!errors.IsAny(err, validate.ErrValidation, license.ErrLicense) {
			return err
		}
	}
	if err != nil {
		if ctx.Err() != nil {
			return err
		}
		if err = p.warn(
			ctx,
			name,
			"Failed to move to the time of a data channel",
			"The import kept the program of the file, so the Arc does not start when it "+
				"uses an old time channel. To read one, write `time.of` and a data "+
				"channel, such as `time.of(ai_0)`. The cause: "+
				stringer.Sentence(
					errors.MessageWithout(err, validate.ErrValidation),
				),
		); err != nil {
			return err
		}
		return p.convertGraph(ctx, a)
	}
	if m.Parsed {
		*a = withProgram(*a, retired.Retarget(m.Program, m.facts, to))
	}
	if st, ok := programStatus(name, m.Result); ok {
		if err = p.tell(ctx, st); err != nil {
			return err
		}
	}
	if err = p.reportUnknown(ctx, arcProgram(p.arcs, *a)); err != nil {
		return err
	}
	return p.convertGraph(ctx, a)
}

// convertGraph writes the graph of a as text, as newGraphMigration does. When the
// importer may not retrieve a channel of the graph or a folder above it, a stays as it
// is, with a warning that names no channel. It returns a failed read as it is.
func (p importPass) convertGraph(ctx context.Context, a *arc.Arc) error {
	inputs := p.arcs.NodeInputs(a.Base().Source)
	used := make([]channel.Key, len(inputs))
	for i, in := range inputs {
		used[i] = in.Channel
	}
	paths, err := p.channels.LinkPaths(ctx, p.tx, p.readable, used...)
	if err != nil {
		return err
	}
	if slices.Contains(slices.Collect(maps.Values(paths)), "") {
		err = errors.Wrap(
			graph.ErrNoText, "the importer may not read each channel that it uses",
		)
	} else {
		err = p.arcs.ConvertGraph(ctx, p.tx, a)
	}
	if errors.Is(err, graph.ErrNoText) {
		return p.tell(ctx, keptGraphStatus(a.Base().Name, err))
	}
	return err
}

// programMove is how the import moves an Arc.
type programMove struct {
	retired.Result
	facts retired.Facts
	// extra holds the channel for the times that the Arc writes to each index channel
	// with no data. It has no key when the import makes it.
	extra map[channel.Key]channel.Channel
}

// target returns the path of the one channel that each use of the index channel with
// key moves to. It returns "" when there are several, when the importer may not
// retrieve a folder on it, or when a new sample can change it before the import. It
// returns false when nothing that reads or writes the index channel moves.
func (m programMove) target(
	ctx context.Context,
	p importPass,
	key channel.Key,
) (path string, moves bool, err error) {
	var to channel.Keys
	for _, r := range m.Reads {
		if r.Channel.Key == key {
			to = append(to, r.Source.Key)
		}
	}
	extra, writes := m.extra[key]
	to = to.Unique()
	switch {
	case writes && len(to) == 0:
		path, err = visiblePath(ctx, p.snap, extra, p.readable)
	case !writes && len(to) == 1 && len(m.facts.Channels[key].Users) == 1:
		var c channel.Channel
		if err = p.channels.NewRetrieve().
			Where(channel.MatchKeys(to...)).
			Entry(&c).
			Exec(ctx, p.snap); err == nil {
			path, err = visiblePath(ctx, p.snap, c, p.readable)
		}
	}
	return path, writes || len(to) > 0, err
}

// plan returns how a moves off the index channels, and writes nothing. It returns an
// error that wraps access.ErrDenied when a needs a channel that the importer may not
// create.
func (p importPass) plan(ctx context.Context, a arc.Arc) (programMove, error) {
	prog := arcProgram(p.arcs, a)
	timing := make(map[channel.Key]channel.Keys)
	indexes := make(map[channel.Key]string, len(p.clocks))
	for key, clock := range p.clocks {
		indexes[key] = norm.NFC.String(indexChannel(clock).Handle)
		for _, user := range clock.Users {
			timing[user] = append(timing[user], key)
		}
	}
	m := programMove{Program: prog.Program, Parsed: true}
	used, err := prog.uses(ctx, indexes, timing, p.names)
	if err != nil {
		return programMove{}, err
	}
	if len(used) == 0 {
		return m, nil
	}
	m.facts = retired.Facts{
		Channels: make(map[channel.Key]retired.Channel, len(used)),
		Names:    p.names,
		Ambient:  prog.ambient,
	}
	for key := range used {
		ch, err := p.index(ctx, p.clocks[key])
		if err != nil {
			return programMove{}, err
		}
		if len(ch.Users) > 0 {
			m.facts.Channels[key] = ch
		}
	}
	if m.Result, err = retired.Convert(ctx, prog.Program, m.facts); err != nil {
		return programMove{}, err
	}
	if m.extra, err = p.extra(ctx, m.Extra); err != nil {
		return programMove{}, err
	}
	return m, nil
}

// index returns what the conversion needs to know about the index channel of clock.
func (p importPass) index(
	ctx context.Context,
	clock channel.RetiredClock,
) (retired.Channel, error) {
	ch, err := p.channel(ctx, p.snap, clock, p.readable)
	if err != nil || len(ch.Users) == 0 {
		return ch, err
	}
	// A status names the channel by this path, and the importer may not see its folder.
	ch.Path = indexChannel(clock).Handle
	_, paths, err := retrieveReadable(
		ctx, p.snap, channel.Keys{clock.Key}, p.readable,
	)
	if err != nil {
		return retired.Channel{}, err
	}
	if ch.Stays = len(paths) > 0; ch.Stays {
		if paths[0] != clock.Path {
			ch.Extra = paths[0]
		}
		return ch, nil
	}
	c, err := p.extraChannel(ctx, ch)
	if err != nil {
		return retired.Channel{}, err
	}
	if ch.Extra, err = p.pathOf(ctx, c); err != nil {
		return retired.Channel{}, err
	}
	return ch, nil
}

// recordedExtra returns the channel that the upgrade or an import made for the times
// that time no channel of clock, or false when there is none, or none that still holds
// times.
func (p importPass) recordedExtra(
	ctx context.Context,
	clock channel.RetiredClock,
) (channel.Channel, bool, error) {
	if clock.Extra == nil {
		return channel.Channel{}, false, nil
	}
	live, _, err := retrieveReadable(
		ctx,
		p.snap,
		channel.Keys{*clock.Extra},
		func(resource.ID) bool { return true },
	)
	if err != nil || len(live) == 0 || live[0].DataType != telem.TimestampT {
		return channel.Channel{}, false, err
	}
	return live[0], true, nil
}

// extraChannel returns the channel that takes the times that a program writes to index
// with no data: the recorded one, or a new one beside the first data channel of index,
// which has no key yet. It never takes a channel by its name, which can hold other
// data.
func (p importPass) extraChannel(
	ctx context.Context,
	index retired.Channel,
) (channel.Channel, error) {
	clock := p.clocks[index.Key]
	if c, ok, err := p.recordedExtra(ctx, clock); err != nil ||
		ok && p.readable(c.ResourceID()) {
		return c, err
	}
	name := indexChannel(clock).Handle
	beside := index.Users[0]
	users, _, err := retrieveReadable(
		ctx, p.snap, channel.Keys{beside.Key}, p.readable,
	)
	if err != nil {
		return channel.Channel{}, err
	}
	place, _, err := p.channels.VacantPlace(
		ctx, p.snap, sibling(beside.Path, name+"_extra"),
	)
	if err != nil {
		return channel.Channel{}, err
	}
	return channel.Channel{
		Handle:   place.Handle,
		Group:    place.Group,
		DataType: telem.TimestampT,
		Virtual:  users[0].Virtual,
	}, nil
}

// pathOf returns the path of c, which can have no record yet.
func (p importPass) pathOf(ctx context.Context, c channel.Channel) (string, error) {
	paths, err := channel.Paths(ctx, p.snap, []channel.Channel{c})
	if err != nil {
		return "", err
	}
	return channel.PathTexts(paths)[0], nil
}

// extra returns the channel at Extra of each of indexes that is gone. It returns an
// error that wraps access.ErrDenied for one with no record that the importer may not
// create.
func (p importPass) extra(
	ctx context.Context,
	indexes []retired.Channel,
) (map[channel.Key]channel.Channel, error) {
	extra := make(map[channel.Key]channel.Channel, len(indexes))
	for _, index := range indexes {
		if index.Stays {
			continue
		}
		c, err := p.extraChannel(ctx, index)
		if err != nil {
			return nil, err
		}
		extra[index.Key] = c
		if c.Key() != 0 {
			continue
		}
		if !p.allows(access.ActionCreate, channel.ResourceID(0)) {
			return nil, errors.Wrap(access.ErrDenied, "the import needs the right to "+
				"create channels to make one for the times that the Arc writes")
		}
		if g := c.Group; g != nil &&
			!p.allows(access.ActionUpdate, group.ResourceID(*g)) {
			return nil, errors.Wrap(access.ErrDenied, "the import needs the right to "+
				"change the folder of the data channel to make a channel there for "+
				"the times that the Arc writes")
		}
	}
	return extra, nil
}

// create creates each of extra that has no key, and returns the key of each. It records
// each new channel, so the next import finds it. It leaves the record as it is when the
// recorded channel still holds times but the importer may not see it, or when a copy to
// it is still to do.
func (p importPass) create(
	ctx context.Context,
	extra map[channel.Key]channel.Channel,
) (map[channel.Key]channel.Key, error) {
	var (
		to      = make(map[channel.Key]channel.Key, len(extra))
		created []channel.Channel
		of      []channel.Key
	)
	for _, index := range slices.Sorted(maps.Keys(extra)) {
		if c := extra[index]; c.Key() != 0 {
			to[index] = c.Key()
		} else {
			created, of = append(created, c), append(of, index)
		}
	}
	if len(created) == 0 {
		return to, nil
	}
	w := p.channels.NewWriter(p.tx)
	if err := w.CreateMany(ctx, &created); err != nil {
		return nil, err
	}
	for n, c := range created {
		clock := p.clocks[of[n]]
		to[clock.Key] = c.Key()
		_, held, err := p.recordedExtra(ctx, clock)
		if err != nil {
			return nil, err
		}
		if held || clock.CopyOwed() {
			continue
		}
		if err = w.RecordExtra(ctx, clock.Key, c.Key()); err != nil {
			return nil, err
		}
	}
	return to, nil
}

// reportUnknown warns of each name in prog that no channel has.
func (p importPass) reportUnknown(ctx context.Context, prog storedProgram) error {
	var places []string
	seen := make(set.Set[string])
	for _, src := range prog.Sources {
		refs, err := p.unknown(ctx, src, prog.ambient)
		if err != nil {
			return err
		}
		for _, ref := range refs {
			name := ref.Name.String()
			if seen.Contains(name) {
				continue
			}
			seen.Add(name)
			place := fmt.Sprintf("`%s` on line %d", name, ref.Line)
			if src.Function != "" {
				place += " of function `" + src.Function + "`"
			}
			places = append(places, place)
		}
	}
	if len(places) == 0 {
		return nil
	}
	return p.warn(ctx, prog.name, "Names a channel that this Core does not have",
		"The Arc does not start until you change this: "+strings.Join(places, "; ")+
			". Create the channel. If it was a time channel, write `time.of` and a "+
			"data channel in its place, such as `time.of(ai_0)`.")
}

// unknown returns each reference in src that binds to nothing and whose name no channel
// has. It returns none for a text that does not analyze.
func (p importPass) unknown(
	ctx context.Context,
	src channelv1.Source,
	ambient []*symbol.Symbol,
) ([]text.Reference, error) {
	a, ok, err := channelv1.Rewriter{Ambient: ambient}.Analyze(ctx, src, p.names)
	if err != nil || !ok {
		return nil, err
	}
	modules := make(set.Set[string])
	if ast, ok := a.AST.(parser.IProgramContext); ok {
		for _, e := range parser.Imports(ast) {
			modules.Add(e.Alias, e.Path)
		}
	}
	var unknown []text.Reference
	for _, ref := range text.References(src.Text, parser.Config{}) {
		column := ref.Column
		if ref.Line == 1 {
			column += a.Shift
		}
		sym, bound, err := text.Bind(
			ctx, symbol.ScopeAt(a.Scope, ref.Line, column), ref.Name,
		)
		if err != nil {
			return nil, err
		}
		// The import warned of each name of shared.
		name := ref.Name.String()
		if !bound || sym != nil || modules.Contains(ref.Name.Head) ||
			p.names.shared.Contains(norm.NFC.String(name)) {
			continue
		}
		held, err := p.channels.NewRetrieve().
			Where(channel.MatchHandles(name)).
			Exists(ctx, p.snap)
		if err != nil {
			return nil, err
		}
		// The import warned that several channels have the name.
		if !held {
			unknown = append(unknown, ref)
		}
	}
	return unknown, nil
}

func (p importPass) warn(ctx context.Context, name, message, description string) error {
	return p.tell(ctx, status.Status[any]{
		Name:        name,
		Variant:     status.VariantWarning,
		Message:     message,
		Description: description,
	})
}

func (p importPass) tell(ctx context.Context, st status.Status[any]) error {
	return report.Write(ctx, p.tx, p.opts, p.statuses, p.ins, st)
}
