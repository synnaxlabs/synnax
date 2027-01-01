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
	"maps"
	"reflect"
	"slices"
	"strings"

	"github.com/samber/lo"
	"github.com/synnaxlabs/arc/stl"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/channel/resolver"
	"github.com/synnaxlabs/synnax/pkg/service/channel/retired"
	channelv1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/handle"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	"golang.org/x/text/unicode/norm"
)

// storedProgram is an Arc or a calculation that uses an index.
type storedProgram struct {
	retired.Program
	// name names the record for a person.
	name string
	// held are the channels that its lists and its graph nodes hold.
	held []channel.Key
	// ambient holds the symbols that its text reads with no import.
	ambient []*symbol.Symbol
	// store stores the converted program. It is nil for a program of an import.
	store func(context.Context, retired.Result) error
}

// programs returns each Arc and calculation that uses an index of using, with the
// indexes that any of them uses. A text can name an index that no list of its record
// holds yet, so programs looks for the names in the texts. A program that sets a level
// also uses the index of each data channel that it holds (retired.Held).
func (p *retirePass) programs(
	ctx context.Context,
	using channel.Keys,
) ([]storedProgram, set.Set[channel.Key], error) {
	var indexes []channel.Channel
	if err := p.channels.NewRetrieve().
		Where(channel.MatchKeys(using...)).
		Entries(&indexes).
		Exec(ctx, p.tx); err != nil {
		return nil, nil, err
	}
	timing := make(map[channel.Key]channel.Keys)
	for _, index := range using {
		for _, user := range p.users[index] {
			timing[user] = append(timing[user], index)
		}
	}
	all, err := p.storedPrograms(ctx)
	if err != nil {
		return nil, nil, err
	}
	var (
		found []storedProgram
		named = make(set.Set[channel.Key])
		names = resolver.New(p.channels, p.tx, nil)
		inNFC = lo.SliceToMap(indexes, func(c channel.Channel) (channel.Key, string) {
			return c.Key(), norm.NFC.String(c.Handle)
		})
	)
	for _, prog := range all {
		used, err := prog.uses(ctx, inNFC, timing, names)
		if err != nil {
			return nil, nil, err
		}
		if len(used) > 0 {
			found = append(found, prog)
			named.Add(used.Slice()...)
		}
	}
	return found, named, nil
}

// uses returns the keys of indexes that prog can use: it holds or can name one, or it
// sets a level and holds a data channel of one. indexes holds the name of each index in
// NFC, and timing the indexes of each data channel.
func (prog storedProgram) uses(
	ctx context.Context,
	indexes map[channel.Key]string,
	timing map[channel.Key]channel.Keys,
	names symbol.Resolver,
) (set.Set[channel.Key], error) {
	leveled, err := retired.Held(
		ctx, prog.Program, retired.Facts{Names: names, Ambient: prog.ambient},
	)
	if err != nil {
		return nil, err
	}
	used := make(set.Set[channel.Key])
	for key := range leveled {
		used.Add(timing[key]...)
	}
	canName := prog.namer()
	for key, name := range indexes {
		if slices.Contains(prog.held, key) || canName(name) {
			used.Add(key)
		}
	}
	return used, nil
}

// namer returns a function that reports whether a text of prog can hold a path whose
// last segment is name, which is in NFC, as Arc compares names.
func (prog storedProgram) namer() func(name string) bool {
	texts := lo.Map(prog.Sources, func(src channelv1.Source, _ int) string {
		return norm.NFC.String(src.Text)
	})
	return func(name string) bool {
		return lo.SomeBy(texts, func(text string) bool { return canName(text, name) })
	}
}

// storedPrograms returns each Arc and calculation of the Core.
func (p *retirePass) storedPrograms(ctx context.Context) ([]storedProgram, error) {
	arcs, err := storedArcs(ctx, p.tx)
	if err != nil {
		return nil, err
	}
	programs := lo.Map(arcs, func(a arc.Arc, _ int) storedProgram {
		prog := arcProgram(p.arcs, a)
		prog.store = func(ctx context.Context, res retired.Result) error {
			return p.storeArc(ctx, a, res)
		}
		return prog
	})
	var calcs []calculation.Calculation
	if err = p.calculations.NewRetrieve().
		Entries(&calcs).
		Exec(ctx, p.tx); err != nil {
		return nil, err
	}
	for _, c := range calcs {
		output, err := p.path(ctx, c.Output)
		if err != nil {
			return nil, err
		}
		programs = append(programs, storedProgram{
			Sources: []channelv1.Source{{
				Text: c.Expression,
				Form: channelv1.FormCalculation,
			}},
			name:    output,
			held:    c.Reads,
			ambient: stl.NewSymbols(),
			store: func(ctx context.Context, res retired.Result) error {
				return p.storeCalculation(ctx, c, res)
			},
		})
	}
	return programs, nil
}

// arcProgram returns the program of a, with no store.
func arcProgram(arcs *arc.Service, a arc.Arc) storedProgram {
	b := a.Base()
	prog := storedProgram{
		Sources: arc.Texts(a.Type(), b.Source),
		name:    b.Name,
		held:    slices.Concat(b.Reads, b.Writes),
		ambient: storedArcSymbols(),
	}
	if src, ok := b.Source.Variant.(arc.GraphSource); ok {
		prog.Graph = &src.Graph
		for _, in := range arcs.NodeInputs(b.Source) {
			prog.held = append(prog.held, in.Channel)
		}
	}
	return prog
}

// canName reports whether text can hold a path whose last segment is name, both in NFC.
// A text can escape a quote or a backslash, so one that holds a backslash can name each
// channel with one of the two in its name.
func canName(text, name string) bool {
	return strings.Contains(text, name) ||
		strings.ContainsAny(name, `'\`) && strings.Contains(text, `\`)
}

// convert replaces each index of retiring in the text and the graph nodes of each Arc
// and calculation (retired.Convert), and stores each program that changed. A status
// tells what changed in a program, and what a person must change when it no longer
// compiles. convert returns the indexes that need a channel for the times that a
// program writes with no data, which p.extra then must hold before the call of the
// returned function, the store.
func (p *retirePass) convert(
	ctx context.Context,
	retiring channel.Keys,
) (needed channel.Keys, store func(context.Context) error, err error) {
	programs, named, err := p.programs(
		ctx, slices.Concat(retiring, p.stays.Slice()),
	)
	if err != nil {
		return nil, nil, err
	}
	facts := retired.Facts{
		Channels: make(map[channel.Key]retired.Channel, len(named)),
		Names:    resolver.New(p.channels, p.tx, nil),
	}
	for _, key := range slices.Sorted(maps.Keys(named)) {
		ch, err := p.retiredChannel(ctx, key)
		if err != nil {
			return nil, nil, err
		}
		if ch.Stays = p.stays.Contains(key); !ch.Stays {
			extra, err := p.channels.NewWriter(p.tx).ExtraHandle(ctx, key)
			if err != nil {
				return nil, nil, err
			}
			ch.Extra = sibling(ch.Path, extra)
		}
		facts.Channels[key] = ch
	}
	results, err := convertAll(ctx, programs, facts)
	if err != nil {
		return nil, nil, err
	}
	moved, err := p.leaveNames(ctx, retiring, results, facts)
	if err != nil {
		return nil, nil, err
	}
	// Each program must follow a channel that stays to its new name.
	if moved {
		if results, err = convertAll(ctx, programs, facts); err != nil {
			return nil, nil, err
		}
	}
	for _, res := range results {
		for _, ch := range res.Extra {
			if !ch.Stays {
				needed = append(needed, ch.Key)
			}
		}
	}
	return needed.Unique(), func(ctx context.Context) error {
		for i, prog := range programs {
			if err := p.storeProgram(ctx, prog, results[i], facts); err != nil {
				return err
			}
		}
		return nil
	}, nil
}

// leaveNames gives the channel of each stop of results a new name in p.gone, and in
// facts when the channel stays. It reports whether one stays. No channel of
// Writer.CreateExtra for an index of retiring takes one of the names.
func (p *retirePass) leaveNames(
	ctx context.Context,
	retiring channel.Keys,
	results []retired.Result,
	facts retired.Facts,
) (moved bool, err error) {
	stopped := make(set.Set[channel.Key])
	for _, res := range results {
		for _, s := range res.Stops {
			stopped.Add(s.Channel.Key)
		}
	}
	if len(stopped) == 0 {
		return false, nil
	}
	w := p.channels.NewWriter(p.tx)
	promised := make(set.Set[channel.Handle], len(retiring))
	for _, key := range retiring {
		extra, err := w.ExtraHandle(ctx, key)
		if err != nil {
			return false, err
		}
		promised.Add(handle.Fold(extra))
	}
	for key := range stopped {
		if p.gone[key], err = w.FreeHandle(ctx, key, promised); err != nil {
			return false, err
		}
		if ch := facts.Channels[key]; ch.Stays {
			ch.Extra = sibling(ch.Path, p.gone[key])
			facts.Channels[key] = ch
			moved = true
		}
	}
	return moved, nil
}

// sibling returns the path of handle in the folder of the channel at path.
func sibling(path string, handle channel.Handle) string {
	return path[:strings.LastIndexByte(path, channel.PathSeparator)+1] + handle
}

// convertAll returns what retired.Convert makes of each of programs under facts.
func convertAll(
	ctx context.Context,
	programs []storedProgram,
	facts retired.Facts,
) ([]retired.Result, error) {
	results := make([]retired.Result, len(programs))
	for i, prog := range programs {
		facts.Ambient = prog.ambient
		res, err := retired.Convert(ctx, prog.Program, facts)
		if err != nil {
			return nil, err
		}
		results[i] = res
	}
	return results, nil
}

// storeProgram stores prog as res converted it, when that changed it, and reports res.
func (p *retirePass) storeProgram(
	ctx context.Context,
	prog storedProgram,
	res retired.Result,
	facts retired.Facts,
) error {
	if res.Parsed {
		to := make(map[channel.Key]channel.Key, len(res.Extra))
		for _, ch := range res.Extra {
			if !ch.Stays {
				to[ch.Key] = p.extra[ch.Key]
			}
		}
		facts.Ambient = prog.ambient
		res.Program = retired.Retarget(res.Program, facts, to)
		if !reflect.DeepEqual(res.Program, prog.Program) {
			if err := prog.store(ctx, res); err != nil {
				return err
			}
		}
	}
	st, ok := programStatus(prog.name, res)
	if !ok {
		return nil
	}
	return p.statuses.NewWriter(p.tx).Set(ctx, &st)
}

// retiredChannel returns what the conversion of a text needs to know about the index
// with key.
func (p *retirePass) retiredChannel(
	ctx context.Context,
	key channel.Key,
) (retired.Channel, error) {
	if ch, ok := p.retired[key]; ok {
		return ch, nil
	}
	path, err := p.path(ctx, key)
	if err != nil {
		return retired.Channel{}, err
	}
	ch := retired.Channel{Key: key, Path: path}
	for _, user := range p.users[key] {
		u := retired.User{Key: user}
		if u.Path, err = p.path(ctx, user); err != nil {
			return retired.Channel{}, err
		}
		// The newest sample picks between users.
		if len(p.users[key]) > 1 && !p.facts[user].Virtual {
			if u.Last, err = lastStamp(ctx, p.ins, p.framer, user); err != nil {
				return retired.Channel{}, err
			}
		}
		ch.Users = append(ch.Users, u)
	}
	p.retired[key] = ch
	return ch, nil
}

// storeArc stores a with the texts and the graph of res. FillLists fills the lists of a
// after the migrations.
func (p *retirePass) storeArc(
	ctx context.Context,
	a arc.Arc,
	res retired.Result,
) error {
	a = withProgram(a, res.Program)
	return gorp.WrapWriter[arc.Key, *arc.Arc](p.tx).Set(ctx, &a)
}

// withProgram returns a with the texts and the graph of prog.
func withProgram(a arc.Arc, prog retired.Program) arc.Arc {
	b := a.Base()
	switch v := b.Source.Variant.(type) {
	case arc.TextSource:
		v.Text = text.Text{Doc: text.Create(prog.Sources[0].Text)}
		b.Source.Variant = v
	case arc.GraphSource:
		v.Graph = *prog.Graph
		b.Source.Variant = v
	}
	a.SetBase(b)
	return a
}

// storeCalculation stores c with the expression of res, and with the data channels that
// it now reads in place of the indexes.
func (p *retirePass) storeCalculation(
	ctx context.Context,
	c calculation.Calculation,
	res retired.Result,
) error {
	c.Expression = res.Program.Sources[0].Text
	reads := set.New(c.Reads...)
	for _, r := range res.Reads {
		reads.Remove(r.Channel.Key)
		reads.Add(r.Source.Key)
	}
	c.Reads = slices.Sorted(maps.Keys(reads))
	return gorp.WrapWriter[calculation.Key, *calculation.Calculation](p.tx).Set(ctx, &c)
}

// programStatus returns the status for res, the conversion of the program with name,
// and false when there is nothing to tell.
func programStatus(name string, res retired.Result) (status.Status[any], bool) {
	description := retired.Description(res)
	if description == "" {
		return status.Status[any]{}, false
	}
	variant, message := status.VariantInfo, "Moved to the time of a data channel"
	switch {
	case !res.Parsed:
		variant, message = status.VariantWarning, "Failed to read the text"
	case len(res.Stops) > 0:
		variant, message = status.VariantError, "Stopped until you change the text"
		if res.Program.Graph != nil {
			message = "Stopped until you change the Arc"
		}
	case len(res.Limits) > 0:
		variant, message = status.VariantWarning, "Check a control authority"
	case len(res.Stays) > 0 || lo.SomeBy(res.Reads, retired.Read.Apart):
		variant, message = status.VariantWarning, "Check a time channel"
	}
	return status.Status[any]{
		Name:        name,
		Variant:     variant,
		Message:     message,
		Description: description,
		Time:        telem.Now(),
	}, true
}
