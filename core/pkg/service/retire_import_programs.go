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

	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/channel/resolver"
	"github.com/synnaxlabs/synnax/pkg/service/channel/retired"
	channelv1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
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
	clocks, err := channel.RetiredClocks(ctx, tx)
	if err != nil {
		return arc.RetiredIndexes{}, err
	}
	allows := allowsOf(opts)
	p := importPass{
		programImport: i,
		allows:        allows,
		pass: retirePass{
			indexRetirement: indexRetirement{arcs: i.arcs, statuses: i.statuses},
			tx:              tx,
		},
		clocks: clocks,
		names: importNames{
			Resolver: resolver.New(i.channels, tx),
			gone:     make(map[string]channel.Key),
			stands:   make(map[channel.Key]channel.Key),
		},
		readable: func(id resource.ID) bool {
			return allows(access.ActionRetrieve, id)
		},
	}
	names, err := p.bind(ctx, p.pass.arcProgram(a))
	return arc.RetiredIndexes{Names: names, Convert: p.convert}, err
}

// importPass is the import of one Arc of a v0.62 file.
type importPass struct {
	programImport
	pass   retirePass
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
		Name:        clock.Path[strings.LastIndexByte(clock.Path, channel.PathSeparator)+1:],
		Leaseholder: clock.Key.Lease(),
		LocalKey:    clock.Key.LocalKey(),
		DataType:    telem.TimestampT,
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
	for _, key := range slices.Sorted(maps.Keys(p.clocks)) {
		index := indexChannel(p.clocks[key])
		if !prog.canName(index.Name) {
			continue
		}
		users, _, err := retrieveReadable(
			ctx, p.pass.tx, p.clocks[key].Users, p.readable,
		)
		if err != nil {
			return nil, err
		}
		if len(users) > 0 {
			names = append(names, index)
			holders[index.Name]++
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
		path := norm.NFC.String(p.clocks[index.Key()].Path)
		if others == 0 && holders[index.Name] == 1 {
			p.names.gone[norm.NFC.String(index.Name)] = index.Key()
			if stand != 0 {
				p.names.stands[stand] = index.Key()
			}
		}
		p.names.gone[path] = index.Key()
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
	kept, _, err := p.kept(ctx, p.pass.tx, p.clocks[index.Key()], p.readable)
	if err != nil {
		return 0, 0, err
	}
	var live []channel.Channel
	if err = p.channels.NewRetrieve().
		Where(channel.MatchNames(index.Name)).
		Entries(&live).
		Exec(ctx, p.pass.tx); err != nil {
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

// convert moves a off the index channels (retired.Convert), and reports what changed
// and what a person must change, as the upgrade did. When it cannot, a stays as it was,
// with a warning.
func (p importPass) convert(ctx context.Context, a *arc.Arc) error {
	name := a.Base().Name
	converted, res, err := p.move(ctx, *a)
	if err != nil {
		if ctx.Err() != nil {
			return err
		}
		return p.warn(ctx, name, "Failed to move to the time of a data channel",
			"The import kept the text of the file, so the Arc does not start when it "+
				"uses an old time channel. To read one, write `time.of` and a data "+
				"channel, such as `time.of(ai_0)`. The cause: "+err.Error())
	}
	*a = converted
	if err = p.pass.reportProgram(ctx, name, res); err != nil {
		return err
	}
	return p.reportUnknown(ctx, p.pass.arcProgram(*a))
}

// move returns a with each use of an index channel replaced, and what replaced it. The
// channel for the times that a writes with no data is its last write.
func (p importPass) move(
	ctx context.Context,
	a arc.Arc,
) (arc.Arc, retired.Result, error) {
	prog := p.pass.arcProgram(a)
	timing := make(map[channel.Key]channel.Keys)
	indexes := make([]channel.Channel, 0, len(p.clocks))
	for _, key := range slices.Sorted(maps.Keys(p.clocks)) {
		indexes = append(indexes, indexChannel(p.clocks[key]))
		for _, user := range p.clocks[key].Users {
			timing[user] = append(timing[user], key)
		}
	}
	unchanged := retired.Result{Program: prog.Program, Parsed: true}
	used, err := prog.uses(ctx, indexes, timing, p.names)
	if err != nil || len(used) == 0 {
		return a, unchanged, err
	}
	facts := retired.Facts{
		Channels: make(map[channel.Key]retired.Channel, len(used)),
		Names:    p.names,
		Ambient:  prog.ambient,
	}
	for key := range used {
		ch, err := p.index(ctx, p.clocks[key])
		if err != nil {
			return a, unchanged, err
		}
		if len(ch.Users) > 0 {
			facts.Channels[key] = ch
		}
	}
	res, err := retired.Convert(ctx, prog.Program, facts)
	if err != nil || !res.Parsed {
		return a, res, err
	}
	to, err := p.extra(ctx, res.Extra)
	if err != nil {
		return a, unchanged, err
	}
	res.Program = retired.Retarget(res.Program, facts, to)
	return withProgram(a, res.Program), res, nil
}

// index returns what the conversion needs to know about the index channel of clock.
func (p importPass) index(
	ctx context.Context,
	clock channel.RetiredClock,
) (retired.Channel, error) {
	ch, err := p.channel(ctx, p.pass.tx, clock, p.readable)
	if err != nil || len(ch.Users) == 0 {
		return ch, err
	}
	// A status names the channel by this path, and the importer may not see its folder.
	ch.Path = indexChannel(clock).Name
	_, paths, err := retrieveReadable(
		ctx, p.pass.tx, channel.Keys{clock.Key}, p.readable,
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
	ch.Extra, err = p.pathOf(ctx, c)
	return ch, err
}

// extraChannel returns the channel that takes the times that a program writes to index
// with no data: the one that the upgrade created, when no other channel has its name,
// or else a new one beside a data channel of index, which has no key yet.
func (p importPass) extraChannel(
	ctx context.Context,
	index retired.Channel,
) (channel.Channel, error) {
	name := indexChannel(p.clocks[index.Key]).Name
	var live []channel.Channel
	if err := p.channels.NewRetrieve().
		Where(channel.MatchNames(name+"_extra")).
		Entries(&live).
		Exec(ctx, p.pass.tx); err != nil {
		return channel.Channel{}, err
	}
	if len(live) == 1 && live[0].DataType == telem.TimestampT &&
		p.readable(live[0].ResourceID()) {
		return live[0], nil
	}
	source, _ := index.Source(nil)
	users, _, err := retrieveReadable(
		ctx, p.pass.tx, channel.Keys{source.Key}, p.readable,
	)
	if err != nil {
		return channel.Channel{}, err
	}
	place, _, err := p.channels.VacantPlace(
		ctx, p.pass.tx, beside(source.Path, name+"_extra"),
	)
	return channel.Channel{
		Name:     place.Name,
		Group:    place.Group,
		DataType: telem.TimestampT,
		Virtual:  users[0].Virtual,
	}, err
}

// pathOf returns the path of c, which can have no record yet.
func (p importPass) pathOf(ctx context.Context, c channel.Channel) (string, error) {
	paths, err := channel.Paths(ctx, p.pass.tx, []channel.Channel{c})
	if err != nil {
		return "", err
	}
	return channel.PathTexts(paths)[0], nil
}

// extra returns the key of the channel at Extra of each of indexes, and creates each
// one that has no record.
func (p importPass) extra(
	ctx context.Context,
	indexes []retired.Channel,
) (map[channel.Key]channel.Key, error) {
	to := make(map[channel.Key]channel.Key, len(indexes))
	var (
		created []channel.Channel
		of      []channel.Key
	)
	for _, index := range indexes {
		if index.Stays {
			continue
		}
		c, err := p.extraChannel(ctx, index)
		if err != nil {
			return nil, err
		}
		if c.Key() != 0 {
			to[index.Key] = c.Key()
			continue
		}
		if !p.allows(access.ActionCreate, channel.ResourceID(0)) {
			return nil, errors.New(
				"the Arc writes times that need a new channel, and " +
					"you may not create channels",
			)
		}
		if g := c.Group; g != nil &&
			!p.allows(access.ActionUpdate, group.ResourceID(*g)) {
			return nil, errors.New("the Arc writes times that need a new channel in " +
				"the folder of the data channel, and you may not change the folder")
		}
		created, of = append(created, c), append(of, index.Key)
	}
	if err := p.channels.NewWriter(p.pass.tx).CreateMany(ctx, &created); err != nil {
		return nil, err
	}
	for n, c := range created {
		to[of[n]] = c.Key()
	}
	return to, nil
}

// reportUnknown warns of each name in prog that no channel has.
func (p importPass) reportUnknown(ctx context.Context, prog storedProgram) error {
	var places []string
	seen := make(set.Set[string])
	for _, src := range prog.Sources {
		a, ok, err := channelv1.Rewriter{Ambient: prog.ambient}.Analyze(
			ctx, src, p.names,
		)
		if err != nil {
			return err
		}
		if !ok {
			continue
		}
		modules := make(set.Set[string])
		if ast, ok := a.AST.(parser.IProgramContext); ok {
			for _, e := range parser.Imports(ast) {
				modules.Add(e.Alias, e.Path)
			}
		}
		for _, ref := range text.References(src.Text, parser.Config{}) {
			column := ref.Column
			if ref.Line == 1 {
				column += a.Shift
			}
			sym, bound, err := text.Bind(
				ctx, symbol.ScopeAt(a.Scope, ref.Line, column), ref.Name,
			)
			if err != nil {
				return err
			}
			name := ref.Name.String()
			if !bound || sym != nil || seen.Contains(name) ||
				modules.Contains(ref.Name.Head) {
				continue
			}
			held, err := p.channels.NewRetrieve().
				Where(channel.MatchNames(name)).
				Exists(ctx, p.pass.tx)
			if err != nil {
				return err
			}
			if held {
				// The import warned that several channels have the name.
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

func (p importPass) warn(ctx context.Context, name, message, description string) error {
	return p.statuses.NewWriter(p.pass.tx).Set(ctx, &status.Status[any]{
		Name:        name,
		Variant:     status.VariantWarning,
		Message:     message,
		Description: description,
		Time:        telem.Now(),
	})
}
