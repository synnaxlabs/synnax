// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package calculation

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"uuid"

	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/gorp/migrate"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/channel/resolver"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	"go.uber.org/zap"
)

// textReferences are the references of the holders that name a channel in text or in a
// graph, which TimeUses lists by place.
var textReferences = set.New(
	gorp.ReferenceID{Table: string(resource.TypeArc), Name: "reads"},
	gorp.ReferenceID{Table: string(resource.TypeArc), Name: "writes"},
	gorp.ReferenceID{Table: string(resource.TypeArc), Name: "write_inputs"},
	gorp.ReferenceID{Table: string(resource.TypeCalculation), Name: "reads"},
	gorp.ReferenceID{Table: string(resource.TypeCalculation), Name: "primary"},
)

// HolderName returns the words that name the record of holder to a person, as snap
// holds it.
type HolderName func(
	ctx context.Context,
	snap gorp.Snapshot,
	holder gorp.Target,
) (string, error)

// TimeUse is one place where a text names a time channel that a v0.62 Core gave a
// calculated channel, or that calculated channel, or where a graph node input holds
// one of them.
type TimeUse struct {
	// Holder is the record of the text or the graph.
	Holder gorp.Target
	// Name is the name of the record, and Record that name after the kind of record.
	Name, Record string
	// At says where in the record the place is, such as "at line 2, column 5".
	At string
	// Starts names each task that starts the record with no person.
	Starts []string
}

// TimeUses holds the places that use each time channel, and those that use each
// calculated channel that has one, by the key of the channel.
type TimeUses map[channel.Key][]TimeUse

// ClockMigrationConfig is the configuration of ClockMigration.
type ClockMigrationConfig struct {
	// Status writes what the migration tells a person.
	//
	// [REQUIRED]
	Status *status.Service
	// Framer reads the stored samples by which pick chooses among several inputs.
	//
	// [REQUIRED]
	Framer *framer.Service
	// ErrorHandler gets each failed read of Framer that pick counts as no data, other
	// than a read that finds no channel. It must not block.
	//
	// [OPTIONAL] - Defaults to a log of the error at the Warn level.
	ErrorHandler func(error)
	// Name names the records in those statuses.
	//
	// [REQUIRED]
	Name HolderName
	// RecordOf returns the record that a holder of a channel stands for, such as the
	// task of a stored config.
	//
	// [REQUIRED]
	RecordOf func(holder gorp.Target) resource.ID
	// Uses holds each place that uses a time channel by name in text or in a graph. An
	// earlier migration of the same transaction fills it.
	//
	// [REQUIRED]
	Uses TimeUses
	// Views are the references of the records that only show a channel to a person.
	//
	// [REQUIRED]
	Views set.Set[gorp.ReferenceID]
	// Stream is the reference by which a stream to another product lists the channels
	// that it sends.
	//
	// [REQUIRED]
	Stream gorp.ReferenceID
	// Unlist takes a channel out of the list of the stream holder.
	//
	// [REQUIRED]
	Unlist func(
		ctx context.Context,
		tx gorp.Tx,
		holder gorp.Target,
		ch channel.Key,
	) error
}

// notUses are the references, other than those of ClockMigrationConfig, that hold a
// time channel without using its samples. Every other reference is a use, one that is
// added later included, so that the migration never deletes a channel in use.
var notUses = set.New(
	gorp.ReferenceID{Table: string(resource.TypeStatus), Name: "owner"},
	gorp.ReferenceID{Table: string(resource.TypeCalculation), Name: "output"},
)

// resetReference is the reference of a calculation to the channel that resets it.
var resetReference = gorp.ReferenceID{
	Table: string(resource.TypeCalculation),
	Name:  "operations.reset",
}

// ClockMigration returns the migration that retires the index that a v0.62 Core gave
// each calculated channel, its virtual <name>_time channel, and clears the index of the
// output. What becomes of the index depends on who holds it:
//
//   - A channel that no calculation writes takes its time from it: it stays an index
//     with every holder, and a warning names them.
//   - No record uses it: each view moves onto the clock of the calculation, the index of
//     the stored channel at the end of its chain, where pick chooses among several
//     inputs, and the index is deleted. A view keeps the deleted channel when the
//     calculation has no such clock.
//   - A record uses it, and it times one calculation: it stops being an index and
//     becomes the output of a new calculation of the times of that channel, under the
//     same key and name. Each view moves onto the clock, when there is one.
//   - A record uses it, and it times several calculations: it is deleted as when no
//     record uses it, and a warning names each use. It stays an index when a record
//     refuses the delete.
//
// An index that times one calculation gets a channel.RetiredClock, so an import of a
// v0.62 file finds the calculation that its name or key stood for.
//
// A stream loses each index that does not stay one from its list, with a warning.
// ClockMigration changes no text. It reads the tables of every record that holds a
// channel, so it runs after they open.
func (s *Service) ClockMigration(cfg ClockMigrationConfig) gorp.Migration {
	return migrate.New(
		"v63_retire_calculation_indexes",
		func(ctx context.Context, tx gorp.Tx, ins alamos.Instrumentation) error {
			facts, err := channel.IndexFacts(ctx, tx)
			if err != nil {
				return err
			}
			retired, err := s.retiredIndexes(ctx, tx, facts)
			if err != nil || len(retired) == 0 {
				return err
			}
			var alone channel.Keys
			for _, r := range retired {
				if len(r.calcs) == 1 {
					alone = append(alone, r.index.Key())
				}
			}
			if err = s.channels.NewWriter(tx).RecordUsers(ctx, alone); err != nil {
				return err
			}
			if cfg.ErrorHandler == nil {
				cfg.ErrorHandler = func(err error) {
					ins.L.Warn(
						"picked the primary of a calculation as if an input that "+
							"failed to read had no stored data",
						zap.Error(err),
					)
				}
			}
			p := clockPass{
				ClockMigrationConfig: cfg,
				svc:                  s,
				tx:                   tx,
				facts:                facts,
				statuses:             cfg.Status.NewWriter(tx),
			}
			// Every kept channel becomes a calculation before a clock is read, since a
			// chain can pass through one.
			for i := range retired {
				if err = p.settle(ctx, &retired[i]); err != nil {
					return err
				}
			}
			for _, r := range retired {
				if err = p.move(ctx, r); err != nil {
					return err
				}
			}
			warning, ok, err := p.report.status(ctx, tx, cfg.Name)
			if err != nil || !ok {
				return err
			}
			return p.statuses.Set(ctx, &warning)
		},
	)
}

// clockPass is one execution of ClockMigration.
type clockPass struct {
	ClockMigrationConfig
	svc      *Service
	tx       gorp.Tx
	facts    map[channel.Key]channel.IndexFact
	statuses status.Writer
	report   retireReport
}

// settle decides what becomes of r, clears the index of its outputs, and makes r a
// calculation when that is its fate.
func (p *clockPass) settle(ctx context.Context, r *retiredIndex) error {
	key := r.index.Key()
	_, effects, err := p.svc.channels.PlanDelete(ctx, p.tx, channel.Keys{key})
	if err != nil {
		return err
	}
	outputs := lo.Map(
		r.calcs,
		func(c Calculation, _ int) channel.Key { return c.Output },
	)
	if err = channel.ClearIndexFacts(ctx, p.tx, outputs); err != nil {
		return err
	}
	streams, others, uses := p.sortEffects(effects)
	// others starts with each channel that the index still times.
	timed := p.timed(*r)
	others = slices.Concat(timed, others)
	used := len(uses) > 0 || len(p.Uses[key]) > 0
	refused := slices.ContainsFunc(effects.Restricts, func(e gorp.DeleteEffect) bool {
		return slices.Contains(uses, e)
	})
	switch {
	case len(timed) > 0 || used && len(r.calcs) > 1 && refused:
		r.fate = fateIndex
		holders, err := p.holders(ctx, r.index, slices.Concat(streams, others))
		if err != nil {
			return err
		}
		p.report.indexes = append(
			p.report.indexes,
			keptIndex{name: r.index.Handle, holders: holders},
		)
		return nil
	case used && len(r.calcs) == 1:
		r.fate = fateCalculation
		if err = p.convert(ctx, *r, uses); err != nil {
			return err
		}
	default:
		r.effects = effects
	}
	return p.unlist(ctx, *r, streams)
}

// sortEffects sorts the effects of the delete of an index: streams are those of a Core
// stream, and others are the rest, less those of a channel, which p.timed gives. uses
// holds the effects in others that use the samples of the index.
func (p *clockPass) sortEffects(
	effects gorp.DeleteEffects,
) (streams, others, uses []gorp.DeleteEffect) {
	for _, e := range slices.Concat(
		effects.Restricts,
		effects.Weak,
		effects.Detaches,
		effects.Cascades,
	) {
		id := gorp.ReferenceID{Table: e.Holder.Table, Name: e.Reference}
		switch {
		case e.Holder.Table == string(resource.TypeChannel):
		case id == p.Stream:
			streams = append(streams, e)
		default:
			others = append(others, e)
			if !p.Views.Contains(id) && !notUses.Contains(id) {
				uses = append(uses, e)
			}
		}
	}
	return streams, others, uses
}

// timed returns an effect for each channel that the index of r times and that no
// calculation of r writes, in key order.
func (p *clockPass) timed(r retiredIndex) []gorp.DeleteEffect {
	var out []gorp.DeleteEffect
	for _, key := range slices.Sorted(maps.Keys(p.facts)) {
		f := p.facts[key]
		holder := gorp.NewTarget(string(resource.TypeChannel), key)
		if f.IsIndex || f.Index != r.index.Key() || r.outputs.Contains(holder) {
			continue
		}
		out = append(out, gorp.DeleteEffect{Holder: holder, Reference: "index"})
	}
	return out
}

// convert makes the index of r the output of a calculation of the times of the channel
// that it timed, and tells a person so.
func (p *clockPass) convert(
	ctx context.Context,
	r retiredIndex,
	uses []gorp.DeleteEffect,
) error {
	timed := r.calcs[0]
	name, err := p.svc.channelText(ctx, p.tx, timed.Output)
	if err != nil {
		return err
	}
	kept := r.index
	if err = channel.ClearIndexFacts(ctx, p.tx, channel.Keys{kept.Key()}); err != nil {
		return err
	}
	c := Calculation{
		Key:        uuid.New(),
		Output:     kept.Key(),
		Expression: timesOf(name),
		Operations: []Operation{},
		Reads:      []channel.Key{timed.Output},
	}
	if err = gorp.WrapWriter[Key, *Calculation](p.tx).Set(ctx, &c); err != nil {
		return err
	}
	return p.explain(ctx, r, name, c.Expression, uses)
}

// explain tells a person that the index of r, which timed the channel name, is now a
// calculated channel of expression, and which of uses, and which text, use it.
func (p *clockPass) explain(
	ctx context.Context,
	r retiredIndex,
	name, expression string,
	uses []gorp.DeleteEffect,
) error {
	timed := r.calcs[0]
	holders, err := p.holders(ctx, r.index, uses)
	if err != nil {
		return err
	}
	result, err := p.svc.analyze(ctx, p.tx, p.svc.newAnalyzer(
		p.tx,
		resolver.ByReader(p.svc.channels, p.tx),
		nil,
	), timed)
	if err != nil {
		return err
	}
	differ := ""
	if len(result.Deps) > 1 {
		differ = " Its times can differ from the times in the earlier version."
	}
	woken, err := p.woken(ctx, r.index.Key(), timed.Output, uses)
	if err != nil {
		return err
	}
	variant, wakes := status.VariantInfo, describeWakes(name, woken)
	if wakes != "" {
		variant = status.VariantWarning
	}
	return p.statuses.Set(ctx, &Status{
		Name:    r.index.Handle,
		Variant: variant,
		Message: "Kept as a calculated channel",
		Description: fmt.Sprintf(
			"An earlier version wrote the times of `%s` to this channel. It is now "+
				"the calculated channel `%s`, because these use it: %s.%s%s",
			name,
			expression,
			strings.Join(holders, ", "),
			differ,
			wakes,
		),
		Time: telem.Now(),
	})
}

// describeWakes returns the sentences that name the users of a kept time channel that
// can act more often, or an empty string. woken is as woken returns it, and name is the
// channel that the kept one timed.
func describeWakes(name string, woken []string) string {
	if len(woken) == 0 {
		return ""
	}
	return fmt.Sprintf(
		" An earlier version sent these times only while something read `%s`. "+
			"These do not read it, so they can act more often now: %s. Each now "+
			"acts on every sample, also when another statement calls the same "+
			"function.",
		name,
		strings.Join(woken, ", "),
	)
}

// woken returns the name of each Arc and task that uses index and does not use output,
// the channel that it timed, with the tasks that start each Arc. A v0.62 Core sent the
// times only while something read output, so these can get samples that they did not.
func (p *clockPass) woken(
	ctx context.Context,
	index, output channel.Key,
	uses []gorp.DeleteEffect,
) ([]string, error) {
	_, held, err := p.svc.channels.PlanDelete(ctx, p.tx, channel.Keys{output})
	if err != nil {
		return nil, err
	}
	reads := set.New[gorp.Target]()
	for _, e := range slices.Concat(
		held.Restricts, held.Weak, held.Detaches, held.Cascades,
	) {
		if e.Target == gorp.NewTarget(string(resource.TypeChannel), output) {
			reads.Add(e.Holder)
		}
	}
	for _, u := range p.Uses[output] {
		reads.Add(u.Holder)
	}
	var woken []string
	for _, u := range p.Uses[index] {
		if u.Holder.Table != string(resource.TypeArc) || reads.Contains(u.Holder) {
			continue
		}
		words := u.Record + " " + u.At
		// An Arc and its own task have one name.
		if others := lo.Without(u.Starts, u.Name); len(others) > 0 {
			words += " (started by `" + strings.Join(others, "`, `") + "`)"
		} else if len(u.Starts) > 0 {
			words += " (starts by itself)"
		}
		woken = append(woken, words)
	}
	for _, e := range uses {
		if p.RecordOf(e.Holder).Type != resource.TypeTask || reads.Contains(e.Holder) {
			continue
		}
		words, err := p.Name(ctx, p.tx, e.Holder)
		if err != nil {
			return nil, err
		}
		woken = append(woken, words)
	}
	slices.Sort(woken)
	return slices.Compact(woken), nil
}

// unlist takes the index of r out of the list of each of streams, and tells a person.
func (p *clockPass) unlist(
	ctx context.Context,
	r retiredIndex,
	streams []gorp.DeleteEffect,
) error {
	for _, e := range streams {
		if err := p.Unlist(ctx, p.tx, e.Holder, r.index.Key()); err != nil {
			return err
		}
		holder, err := p.Name(ctx, p.tx, e.Holder)
		if err != nil {
			return err
		}
		if err = p.statuses.Set(ctx, &Status{
			Name:    r.index.Handle,
			Variant: status.VariantWarning,
			Message: "Stopped sending a time channel",
			Description: fmt.Sprintf(
				"The upgrade took `%s` out of the channels that %s sends, because the "+
					"channel no longer times a calculated channel. A task that sends "+
					"no other channel does not start until you add one.",
				r.index.Handle,
				holder,
			),
			Time: telem.Now(),
		}); err != nil {
			return err
		}
	}
	return nil
}

// move moves the views of r onto its clock, and deletes the index when its fate is
// that.
func (p *clockPass) move(ctx context.Context, r retiredIndex) error {
	if r.fate == fateIndex {
		return nil
	}
	clock, err := p.sharedClock(ctx, r.calcs)
	if err != nil {
		return err
	}
	w := p.svc.channels.NewWriter(p.tx)
	moves := map[channel.Key]channel.Key{r.index.Key(): clock}
	if r.fate == fateCalculation {
		if clock == 0 {
			return nil
		}
		return w.Retarget(ctx, moves, p.Views.Contains)
	}
	moved := func(id gorp.ReferenceID) bool {
		return clock != 0 && (p.Views.Contains(id) || id == resetReference)
	}
	p.report.add(r, moved)
	if err = p.reportUses(ctx, r, clock); err != nil {
		return err
	}
	if clock == 0 {
		return w.Delete(ctx, r.index.Key(), false)
	}
	return w.Replace(ctx, moves, moved)
}

// reportUses writes a warning for each text and node input that uses the deleted index
// of r. clock is the clock of its calculations, or zero.
func (p *clockPass) reportUses(
	ctx context.Context,
	r retiredIndex,
	clock channel.Key,
) error {
	uses := p.Uses[r.index.Key()]
	if len(uses) == 0 {
		return nil
	}
	outputs := make([]string, len(r.calcs))
	for i, c := range r.calcs {
		name, err := p.svc.channelText(ctx, p.tx, c.Output)
		if err != nil {
			return err
		}
		outputs[i] = "`" + name + "`"
	}
	names := strings.Join(outputs, ", ")
	instead := "To act on each new value, use " + names + "."
	if clock != 0 {
		name, err := p.svc.channelText(ctx, p.tx, clock)
		if err != nil {
			return err
		}
		instead += " To act on each sample of the input, use `" + name + "`."
	}
	for _, u := range uses {
		started := ""
		if len(u.Starts) > 0 {
			started = " These tasks start it without a person: `" +
				strings.Join(u.Starts, "`, `") + "`."
		}
		if err := p.statuses.Set(ctx, &Status{
			Name:    u.Name,
			Variant: status.VariantWarning,
			Message: "Uses a deleted time channel",
			Description: fmt.Sprintf(
				"%s uses `%s` %s. An earlier version wrote the times of %s to that "+
					"channel. One calculated channel cannot give the times of them "+
					"all, so the upgrade deleted it. Until you change this place, it "+
					"does not compile, or it gets no data.%s %s",
				u.Record,
				r.index.Handle,
				u.At,
				names,
				started,
				instead,
			),
			Time: telem.Now(),
		}); err != nil {
			return err
		}
	}
	return nil
}

// holders returns, in order, the words for each place of a text or a graph that uses
// index, and for each record of effects that no such place names.
func (p *clockPass) holders(
	ctx context.Context,
	index channel.Channel,
	effects []gorp.DeleteEffect,
) ([]string, error) {
	var out []string
	placed := set.New[gorp.Target]()
	// places holds each reference through which a record holds index.
	places := make(map[gorp.Target][]string)
	for _, u := range p.Uses[index.Key()] {
		placed.Add(u.Holder)
		out = append(out, u.Record+" "+u.At)
	}
	for _, e := range effects {
		id := gorp.ReferenceID{Table: e.Holder.Table, Name: e.Reference}
		if textReferences.Contains(id) && placed.Contains(e.Holder) {
			continue
		}
		places[e.Holder] = append(
			places[e.Holder],
			strings.ReplaceAll(e.Reference, "_", " "),
		)
	}
	for holder, at := range places {
		words, err := p.Name(ctx, p.tx, holder)
		if err != nil {
			return nil, err
		}
		slices.Sort(at)
		out = append(
			out,
			fmt.Sprintf("%s (%s)", words, strings.Join(slices.Compact(at), ", ")),
		)
	}
	slices.Sort(out)
	return slices.Compact(out), nil
}

// indexFate is what becomes of a retired index.
type indexFate uint8

const (
	// The zero fate deletes the index.
	_ indexFate = iota
	// fateCalculation makes the index a calculated channel.
	fateCalculation
	// fateIndex leaves the channel an index.
	fateIndex
)

// retiredIndex is the virtual index of one or more calculated channels.
type retiredIndex struct {
	index channel.Channel
	// calcs are the calculations whose outputs index times, and outputs those outputs.
	calcs   []Calculation
	outputs set.Set[gorp.Target]
	fate    indexFate
	// effects are what the delete of an index with the zero fate does.
	effects gorp.DeleteEffects
}

// retiredIndexes returns, sorted by key, each virtual index that times the output of a
// calculation, as tx holds them. facts holds the fact of each channel of tx.
func (s *Service) retiredIndexes(
	ctx context.Context,
	tx gorp.Tx,
	facts map[channel.Key]channel.IndexFact,
) ([]retiredIndex, error) {
	var calcs []Calculation
	if err := gorp.BindValues(s.table.NewRetrieve(), &calcs).
		Exec(ctx, tx); err != nil {
		return nil, err
	}
	if len(calcs) == 0 {
		return nil, nil
	}
	var indexKeys channel.Keys
	for _, c := range calcs {
		if out := facts[c.Output]; !out.IsIndex && out.Index != 0 {
			indexKeys = append(indexKeys, out.Index)
		}
	}
	indexes, err := s.channelsByKey(ctx, tx, indexKeys)
	if err != nil {
		return nil, err
	}
	retired := make(map[channel.Key]retiredIndex, len(indexes))
	for _, c := range calcs {
		out := facts[c.Output]
		if out.IsIndex || out.Index == 0 {
			continue
		}
		idx, ok := indexes[out.Index]
		if !ok || !idx.Virtual || !facts[out.Index].IsIndex {
			continue
		}
		r, seen := retired[idx.Key()]
		if !seen {
			r = retiredIndex{index: idx, outputs: set.New[gorp.Target]()}
		}
		r.calcs = append(r.calcs, c)
		r.outputs.Add(gorp.NewTarget(string(resource.TypeChannel), out.Key))
		retired[idx.Key()] = r
	}
	return slices.SortedFunc(maps.Values(retired), func(a, b retiredIndex) int {
		return cmp.Compare(a.index.Key(), b.index.Key())
	}), nil
}

// sharedClock returns the index that primaryClock returns for each of calcs, or zero
// when it differs between two of them.
func (p *clockPass) sharedClock(
	ctx context.Context,
	calcs []Calculation,
) (channel.Key, error) {
	var clock channel.Key
	for i, c := range calcs {
		next, err := p.primaryClock(ctx, c)
		if err != nil || i > 0 && next != clock {
			return 0, err
		}
		clock = next
	}
	return clock, nil
}

// primaryClock returns the index of the stored channel at the end of the chain of c, or
// zero when the chain ends at no stored channel. Each step of the chain is the one
// input that times a calculation, or of several the one that pick returns.
func (p *clockPass) primaryClock(
	ctx context.Context,
	c Calculation,
) (channel.Key, error) {
	passed := set.New(c.Output)
	for {
		reads, err := p.svc.timingReads(ctx, p.tx, c)
		if err != nil {
			return 0, err
		}
		chs, err := p.svc.channelsByKey(ctx, p.tx, reads)
		if err != nil {
			return 0, err
		}
		inputs := make([]channel.Channel, 0, len(reads))
		for _, k := range reads {
			if ch, ok := chs[k]; ok {
				inputs = append(inputs, ch)
			}
		}
		if len(inputs) == 0 {
			return 0, nil
		}
		source := inputs[0]
		if len(inputs) > 1 {
			clocks, err := p.svc.Clocks(ctx, p.tx, reads)
			if err != nil {
				return 0, err
			}
			if source, err = p.pick(ctx, inputs, clocks); err != nil {
				return 0, err
			}
		}
		if passed.Contains(source.Key()) {
			return 0, nil
		}
		passed.Add(source.Key())
		calcs, err := p.svc.Outputs(ctx, p.tx, source.Key())
		if err != nil {
			return 0, err
		}
		next, calculated := calcs[source.Key()]
		if !calculated {
			if source.Virtual {
				return 0, nil
			}
			facts, err := channel.IndexFactsOf(ctx, p.tx, channel.Keys{source.Key()})
			return facts[source.Key()].Index, err
		}
		c = next
	}
}

// channelsByKey returns the channels with keys that tx holds, by key.
func (s *Service) channelsByKey(
	ctx context.Context,
	tx gorp.Tx,
	keys channel.Keys,
) (map[channel.Key]channel.Channel, error) {
	if len(keys) == 0 {
		return nil, nil
	}
	var chs []channel.Channel
	if err := s.channels.NewRetrieve().
		Where(channel.MatchKeys(keys...)).
		SkipMissingKeys().
		Entries(&chs).
		Exec(ctx, tx); err != nil {
		return nil, err
	}
	out := make(map[channel.Key]channel.Channel, len(chs))
	for _, ch := range chs {
		out[ch.Key()] = ch
	}
	return out, nil
}

// staying returns each of effects whose holder stays on the deleted index, other than
// the text of an Arc or a calculation. moved reports whether the migration moves the
// holders of a reference.
func staying(
	effects []gorp.DeleteEffect,
	moved func(gorp.ReferenceID) bool,
) []gorp.DeleteEffect {
	return slices.DeleteFunc(
		slices.Clone(effects),
		func(e gorp.DeleteEffect) bool {
			id := gorp.ReferenceID{Table: e.Holder.Table, Name: e.Reference}
			return textReferences.Contains(id) || moved(id)
		},
	)
}

// keptIndex is an index that stays one.
type keptIndex struct {
	name string
	// holders names each record and place that holds it.
	holders []string
}

// heldIndex is a holder of the index named index, through the reference of effect.
type heldIndex struct {
	effect gorp.DeleteEffect
	index  string
}

// retireReport collects the records that the warning of ClockMigration lists.
type retireReport struct {
	// kept hold a removed index through a weak reference that did not move.
	kept []heldIndex
	// lost lose a removed index by the delete rule of their reference.
	lost []heldIndex
	// deleted are deleted with a removed index.
	deleted []heldIndex
	// indexes are the indexes that stay.
	indexes []keptIndex
}

// add records each holder that the delete of the index of r leaves on it. moved reports
// whether the migration moves the holders of a reference.
func (rep *retireReport) add(r retiredIndex, moved func(gorp.ReferenceID) bool) {
	name := r.index.Handle
	rep.kept = append(rep.kept, held(staying(r.effects.Weak, moved), name)...)
	rep.lost = append(rep.lost, held(staying(r.effects.Detaches, moved), name)...)
	rep.deleted = append(rep.deleted, held(staying(r.effects.Cascades, moved), name)...)
}

// held returns each of effects as a holder of index.
func held(effects []gorp.DeleteEffect, index string) []heldIndex {
	out := make([]heldIndex, len(effects))
	for i, e := range effects {
		out[i] = heldIndex{effect: e, index: index}
	}
	return out
}

// status returns the warning that lists the records of rep by the words of name, and
// false when rep lists none.
func (rep *retireReport) status(
	ctx context.Context,
	tx gorp.Tx,
	name HolderName,
) (Status, bool, error) {
	var parts []string
	sentence := func(lead string, holders []heldIndex) error {
		if len(holders) == 0 {
			return nil
		}
		texts := make([]string, len(holders))
		for i, h := range holders {
			words, err := name(ctx, tx, h.effect.Holder)
			if err != nil {
				return err
			}
			place := strings.ReplaceAll(h.effect.Reference, "_", " ")
			texts[i] = fmt.Sprintf("%s (%s, `%s`)", words, place, h.index)
		}
		parts = append(parts, lead+strings.Join(texts, ", ")+".")
		return nil
	}
	if err := errors.Join(
		sentence("These records keep the deleted channel: ", rep.kept),
		sentence("These records lost the deleted channel: ", rep.lost),
		sentence("These records were deleted with the channel: ", rep.deleted),
	); err != nil {
		return Status{}, false, err
	}
	for _, i := range rep.indexes {
		parts = append(parts, fmt.Sprintf(
			"The upgrade kept `%s`, but the calculation no longer writes to it. These "+
				"use it: %s.",
			i.name,
			strings.Join(i.holders, ", "),
		))
	}
	if len(parts) == 0 {
		return Status{}, false, nil
	}
	return Status{
		Name:    "Calculated channels",
		Variant: status.VariantWarning,
		Message: "Retired the time channels of calculated channels",
		Description: "A calculated channel now takes the timestamps of its input, or " +
			"has timestamps of its own when it reads several. It writes to no " +
			"`_time` channel. " + strings.Join(parts, " "),
		Time: telem.Now(),
	}, true, nil
}

// rateSamples is how many of the newest stored samples of an input rate it: the median
// of their 16 intervals.
const rateSamples = 17

// newestStamps returns the stamps of the newest rateSamples stored samples of the
// channel with key, or of fewer when fewer exist.
func (p *clockPass) newestStamps(
	ctx context.Context,
	key channel.Key,
) ([]telem.Series, error) {
	it, err := p.Framer.OpenIterator(ctx, framer.IteratorConfig{
		Keys:      channel.Keys{key},
		Bounds:    telem.TimeRange{Start: telem.TimeStampMin, End: telem.TimeStampMax},
		ChunkSize: rateSamples,
	})
	if err != nil {
		return nil, err
	}
	var fr framer.Frame
	if it.SeekLast() && it.Prev(framer.IteratorAutoSpan) {
		fr = it.Value()
	}
	if err = errors.Combine(it.Error(), it.Close()); err != nil {
		return nil, err
	}
	return fr.TimeOf(key).Series, nil
}

// medianInterval returns the median interval between the stamps of series, the stamps
// of a channel, in the stretch of its newest sample: the samples on the clock of the
// newest stamp whose alignments share the domain of the newest sample there. It returns
// false when the stretch holds fewer than 2 samples.
func medianInterval(series []telem.Series) (telem.TimeSpan, bool) {
	var (
		newest telem.Alignment
		last   telem.TimeStamp
		clock  uint32
		found  bool
	)
	// Alignments on two clocks do not compare, so the stamps pick the clock.
	for _, s := range series {
		if s.Len() == 0 {
			continue
		}
		if at := s.ValueAt[telem.TimeStamp](-1); !found || at > last {
			last, clock, found = at, s.Clock, true
		}
	}
	if !found {
		return 0, false
	}
	for _, s := range series {
		if s.Len() > 0 && s.Clock == clock {
			newest = max(newest, s.AlignmentBounds().Upper-1)
		}
	}
	var stamps []telem.TimeStamp
	for _, s := range series {
		if s.Clock != clock {
			continue
		}
		for i := range int(s.Len()) {
			if s.Alignment.AddSamples(uint32(i)).DomainIndex() == newest.DomainIndex() {
				stamps = append(stamps, s.ValueAt[telem.TimeStamp](i))
			}
		}
	}
	if len(stamps) < 2 {
		return 0, false
	}
	intervals := make([]telem.TimeSpan, len(stamps)-1)
	for i := range intervals {
		intervals[i] = telem.TimeSpan(stamps[i+1] - stamps[i])
	}
	slices.Sort(intervals)
	n := len(intervals)
	low, high := intervals[(n-1)/2], intervals[n/2]
	return low + (high-low)/2, true
}

// pick returns the one of inputs that a v0.62 index of a calculation moves to: the
// input with the smallest median interval in its newest stored stretch, the first on a
// tie. When no input has stored data, it is the first input that is not virtual, or
// else the first with a clock, or else the first. inputs are the reads of the
// calculation in the order of their first use in its text, and at least one. clocks
// holds the clocks that Clocks returns for them. An input whose read finds no stored
// channel has no stored data, and so does one whose read fails for another reason,
// which pick gives to the error handler. It returns the error of ctx when a read fails
// after ctx ends.
func (p *clockPass) pick(
	ctx context.Context,
	inputs []channel.Channel,
	clocks map[channel.Key]channel.Key,
) (channel.Channel, error) {
	var (
		best     channel.Channel
		bestSpan telem.TimeSpan
	)
	for _, in := range inputs {
		if in.Virtual {
			continue
		}
		stamps, err := p.newestStamps(ctx, in.Key())
		if err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return channel.Channel{}, ctxErr
			}
			if !errors.Is(err, query.ErrNotFound) {
				p.ErrorHandler(errors.Wrapf(
					err,
					"failed to read the timestamps of channel %s to pick the clock that "+
						"replaces the index of a calculation",
					in.Handle,
				))
			}
			continue
		}
		span, ok := medianInterval(stamps)
		if ok && (best.Key() == 0 || span < bestSpan) {
			best, bestSpan = in, span
		}
	}
	if best.Key() != 0 {
		return best, nil
	}
	if in, ok := lo.Find(inputs, func(ch channel.Channel) bool {
		return !ch.Virtual
	}); ok {
		return in, nil
	}
	if in, ok := lo.Find(inputs, func(ch channel.Channel) bool {
		return clocked(ch, clocks)
	}); ok {
		return in, nil
	}
	return inputs[0], nil
}
