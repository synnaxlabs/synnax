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
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	"golang.org/x/text/unicode/norm"
)

// storedProgram is an Arc or a calculation that uses an index.
type storedProgram struct {
	retired.Program
	// name names the record for a person, and kind says what it is.
	name, kind string
	// held are the channels that its lists and its graph nodes hold.
	held []channel.Key
	// ambient holds the symbols that its text reads with no import.
	ambient []*symbol.Symbol
	// store stores the converted program.
	store func(context.Context, retired.Result) error
}

// programs returns each Arc and calculation that uses an index of retiring, with the
// indexes that any of them uses. A text can name an index that no list of its record
// holds yet, so programs looks for the names in the texts. A program that sets a level
// also uses the index of each data channel that it holds (retired.Held).
func (p *retirePass) programs(
	ctx context.Context,
	retiring channel.Keys,
) ([]storedProgram, set.Set[channel.Key], error) {
	var indexes []channel.Channel
	if err := p.channels.NewRetrieve().
		Where(channel.MatchKeys(retiring...)).
		Entries(&indexes).
		Exec(ctx, p.tx); err != nil {
		return nil, nil, err
	}
	timing := make(map[channel.Key]channel.Keys)
	for _, index := range retiring {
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
		names = resolver.New(p.channels, p.tx)
	)
	for _, prog := range all {
		leveled, err := retired.Held(
			ctx, prog.Program, retired.Facts{Names: names, Ambient: prog.ambient},
		)
		if err != nil {
			return nil, nil, err
		}
		used := make(set.Set[channel.Key])
		for key := range leveled {
			used.Add(timing[key]...)
		}
		for _, index := range indexes {
			if slices.Contains(prog.held, index.Key()) || lo.SomeBy(
				prog.Sources,
				func(src channelv1.Source) bool { return canName(src.Text, index.Name) },
			) {
				used.Add(index.Key())
			}
		}
		if len(used) > 0 {
			found = append(found, prog)
			named.Add(used.Slice()...)
		}
	}
	return found, named, nil
}

// storedPrograms returns each Arc and calculation of the Core.
func (p *retirePass) storedPrograms(ctx context.Context) ([]storedProgram, error) {
	arcs, err := storedArcs(ctx, p.tx)
	if err != nil {
		return nil, err
	}
	programs := lo.Map(arcs, func(a arc.Arc, _ int) storedProgram {
		return p.arcProgram(a)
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
			Program: retired.Program{Sources: []channelv1.Source{{
				Text: c.Expression,
				Form: channelv1.FormCalculation,
			}}},
			name:    output,
			kind:    "calculated channel",
			held:    c.Reads,
			ambient: stl.NewSymbols(),
			store: func(ctx context.Context, res retired.Result) error {
				return p.storeCalculation(ctx, c, res)
			},
		})
	}
	return programs, nil
}

// arcProgram returns the program of a.
func (p *retirePass) arcProgram(a arc.Arc) storedProgram {
	b := a.Base()
	prog := storedProgram{
		Sources: arc.Texts(a.Type(), b.Source),
		name:    b.Name,
		kind:    "Arc",
		held:    slices.Concat(b.Reads, b.Writes),
		ambient: storedArcSymbols(),
		store: func(ctx context.Context, res retired.Result) error {
			return p.storeArc(ctx, a, res)
		},
	}
	if src, ok := b.Source.Variant.(arc.GraphSource); ok {
		prog.Graph = &src.Graph
		for _, in := range p.arcs.NodeInputs(b.Source) {
			prog.held = append(prog.held, in.Channel)
		}
	}
	return prog
}

// canName reports whether text can hold a path whose last segment is name. Arc compares
// names in NFC. A text can escape a quote or a backslash, so one that holds a backslash
// can name each channel with one of the two in its name.
func canName(text, name string) bool {
	return strings.Contains(norm.NFC.String(text), norm.NFC.String(name)) ||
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
	programs, named, err := p.programs(ctx, retiring)
	if err != nil {
		return nil, nil, err
	}
	facts := retired.Facts{
		Channels: make(map[channel.Key]retired.Channel, len(named)),
		Names:    resolver.New(p.channels, p.tx),
	}
	for _, key := range slices.Sorted(maps.Keys(named)) {
		ch, err := p.retiredChannel(ctx, key)
		if err != nil {
			return nil, nil, err
		}
		name, err := p.channels.NewWriter(p.tx).ExtraName(ctx, key)
		if err != nil {
			return nil, nil, err
		}
		last := strings.LastIndexByte(ch.Path, channel.PathSeparator)
		ch.Extra = ch.Path[:last+1] + name
		facts.Channels[key] = ch
	}
	results, err := p.convertKeeping(ctx, programs, facts)
	if err != nil {
		return nil, nil, err
	}
	for _, res := range results {
		for _, ch := range res.Extra {
			needed = append(needed, ch.Key)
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

// convertKeeping returns what retired.Convert makes of each of programs. A read that no
// replacement fits, such as a channel that a function takes, needs the channel itself,
// so convertKeeping keeps each such channel and marks it in facts.Channels. A program
// can write a kept channel, so one that must stop would go on. Each channel that such a
// program uses is gone for every program: no channel takes its name (p.gone).
func (p *retirePass) convertKeeping(
	ctx context.Context,
	programs []storedProgram,
	facts retired.Facts,
) ([]retired.Result, error) {
	results, err := convertAll(ctx, programs, facts)
	if err != nil {
		return nil, err
	}
	read := make(set.Set[channel.Key])
	for i, res := range results {
		for _, s := range res.Stops {
			if s.Read {
				read.Add(s.Channel.Key)
			} else if _, ok := p.gone[s.Channel.Key]; !ok {
				p.gone[s.Channel.Key] = fmt.Sprintf(
					"the %s `%s`", programs[i].kind, programs[i].name,
				)
			}
		}
	}
	read.Remove(slices.Concat(lo.Keys(p.kept), lo.Keys(p.gone))...)
	if len(read) > 0 {
		if err = p.createKept(ctx, read); err != nil {
			return nil, err
		}
	}
	found := false
	for key, ch := range facts.Channels {
		if _, ok := p.kept[key]; ok && !lo.HasKey(p.gone, key) {
			ch.Kept, found = true, true
			facts.Channels[key] = ch
		}
	}
	if found {
		if results, err = convertAll(ctx, programs, facts); err != nil {
			return nil, err
		}
	}
	for _, res := range results {
		p.blame(res.Stops)
	}
	return results, nil
}

// blame marks each read in stops, those of one program, that only stops since another
// program must stop on the same index.
func (p *retirePass) blame(stops []retired.Stop) {
	own := make(set.Set[channel.Key])
	for _, s := range stops {
		if !s.Read {
			own.Add(s.Channel.Key)
		}
	}
	for i, s := range stops {
		if s.Read && !own.Contains(s.Channel.Key) {
			stops[i].Channel.StoppedBy = p.gone[s.Channel.Key]
		}
	}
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
		to := lo.OmitByKeys(p.kept, lo.Keys(p.gone))
		for _, ch := range res.Extra {
			to[ch.Key] = p.extra[ch.Key]
		}
		res.Program = retired.Retarget(res.Program, facts, to)
		if !reflect.DeepEqual(res.Program, prog.Program) {
			if err := prog.store(ctx, res); err != nil {
				return err
			}
		}
	}
	return p.reportProgram(ctx, prog.name, res)
}

// retiredChannel returns what the conversion of a text needs to know about the index
// with key.
func (p *retirePass) retiredChannel(
	ctx context.Context,
	key channel.Key,
) (retired.Channel, error) {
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
			if u.Last, err = p.lastStamp(ctx, user); err != nil {
				return retired.Channel{}, err
			}
		}
		ch.Users = append(ch.Users, u)
	}
	return ch, nil
}

// storeArc stores a with the texts and the graph of res. FillLists fills the lists of a
// after the migrations.
func (p *retirePass) storeArc(
	ctx context.Context,
	a arc.Arc,
	res retired.Result,
) error {
	b := a.Base()
	switch v := b.Source.Variant.(type) {
	case arc.TextSource:
		v.Text = text.Text{Doc: text.Create(res.Program.Sources[0].Text)}
		b.Source.Variant = v
	case arc.GraphSource:
		v.Graph = *res.Program.Graph
		b.Source.Variant = v
	}
	a.SetBase(b)
	return gorp.WrapWriter[arc.Key, *arc.Arc](p.tx).Set(ctx, &a)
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

// reportProgram writes a status for res, the conversion of the program with name.
func (p *retirePass) reportProgram(
	ctx context.Context,
	name string,
	res retired.Result,
) error {
	description := retired.Description(res)
	if description == "" {
		return nil
	}
	variant, message := status.VariantInfo, "Moved to the time of a data channel"
	switch {
	case !res.Parsed:
		variant, message = status.VariantWarning, "Failed to read the text"
	case len(res.Stops) > 0:
		variant, message = status.VariantError, "Stopped until you change the text"
	case len(res.Limits) > 0:
		variant, message = status.VariantWarning, "Check a control authority"
	}
	return p.statuses.NewWriter(p.tx).Set(ctx, &status.Status[any]{
		Name:        name,
		Variant:     variant,
		Message:     message,
		Description: description,
		Time:        telem.Now(),
	})
}
