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
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/stl"
	"github.com/synnaxlabs/arc/symbol"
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
// A stream loses each index that does not stay one from its list, with a warning.
// ClockMigration changes no text. It reads the tables of every record that holds a
// channel, so it runs after they open.
func (s *Service) ClockMigration(cfg ClockMigrationConfig) gorp.Migration {
	return migrate.New(
		"v63_retire_calculation_indexes",
		func(ctx context.Context, tx gorp.Tx, _ alamos.Instrumentation) error {
			retired, err := s.retiredIndexes(ctx, tx)
			if err != nil || len(retired) == 0 {
				return err
			}
			p := clockPass{
				ClockMigrationConfig: cfg,
				svc:                  s,
				tx:                   tx,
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
	if err = p.svc.clearIndex(ctx, p.tx, *r); err != nil {
		return err
	}
	var (
		all = slices.Concat(
			effects.Restricts,
			effects.Weak,
			effects.Detaches,
			effects.Cascades,
		)
		streams, others, uses []gorp.DeleteEffect
		timing                bool
	)
	for _, e := range all {
		id := gorp.ReferenceID{Table: e.Holder.Table, Name: e.Reference}
		switch {
		case r.outputs.Contains(e.Holder):
		case id == p.Stream:
			streams = append(streams, e)
		default:
			others = append(others, e)
			if p.Views.Contains(id) || notUses.Contains(id) {
				continue
			}
			uses = append(uses, e)
			timing = timing || e.Holder.Table == string(resource.TypeChannel)
		}
	}
	used := len(uses) > 0 || len(p.Uses[key]) > 0
	refused := slices.ContainsFunc(effects.Restricts, func(e gorp.DeleteEffect) bool {
		return slices.Contains(uses, e)
	})
	switch {
	case timing || used && len(r.calcs) > 1 && refused:
		r.fate = fateIndex
		holders, err := p.holders(ctx, r.index, slices.Concat(streams, others))
		if err != nil {
			return err
		}
		p.report.indexes = append(
			p.report.indexes,
			keptIndex{name: r.index.Name, holders: holders},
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

// convert makes the index of r the output of a calculation of the times of the channel
// that it timed, and tells a person so.
func (p *clockPass) convert(
	ctx context.Context,
	r retiredIndex,
	uses []gorp.DeleteEffect,
) error {
	timed := r.calcs[0]
	name, err := p.text(ctx, timed.Output)
	if err != nil {
		return err
	}
	kept := r.index
	kept.IsIndex, kept.LocalIndex = false, 0
	if err = gorp.WrapWriter[channel.Key, *channel.Channel](p.tx).
		Set(ctx, &kept); err != nil {
		return err
	}
	c := Calculation{
		Key:        uuid.New(),
		Output:     kept.Key(),
		Expression: "return time.of(" + name + ")",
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
	result, err := analyze(ctx, p.svc.newAnalyzer(
		p.tx,
		resolver.New(p.svc.channels, p.tx),
		nil,
	), timed)
	if err != nil {
		return err
	}
	differ := ""
	if len(result.Deps) > 1 {
		differ = " Its times can differ from the times in the earlier version."
	}
	woken, both, err := p.woken(ctx, r.index.Key(), timed.Output, uses)
	if err != nil {
		return err
	}
	variant, wakes := status.VariantInfo, describeWakes(name, woken, both)
	if wakes != "" {
		variant = status.VariantWarning
	}
	return p.statuses.Set(ctx, &Status{
		Name:    r.index.Name,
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
// can act more often, or an empty string. woken and both are as woken returns them, and
// name is the channel that the kept one timed.
func describeWakes(name string, woken, both []string) string {
	var text string
	if len(woken) > 0 {
		text = fmt.Sprintf(
			" An earlier version sent these times only while something read `%s`. "+
				"These do not read it, so they can act more often now: %s. Each now "+
				"acts on every sample, also when another statement calls the same "+
				"function.",
			name,
			strings.Join(woken, ", "),
		)
	}
	if len(both) > 0 {
		text += fmt.Sprintf(
			" These use `%s` too: %s. The two channels now come one after the other, "+
				"so a statement that waits for both can act twice for each sample.",
			name,
			strings.Join(both, ", "),
		)
	}
	return text
}

// woken returns the name of each Arc and task that uses index and does not use output,
// the channel that it timed, with the tasks that start each Arc. A v0.62 Core sent the
// times only while something read output, so these can get samples that they did not.
// both names the Arcs that use the two channels. A v0.62 Core sent the two in one
// frame, so a statement that waits for both acted once for each sample.
func (p *clockPass) woken(
	ctx context.Context,
	index, output channel.Key,
	uses []gorp.DeleteEffect,
) (woken, both []string, err error) {
	_, held, err := p.svc.channels.PlanDelete(ctx, p.tx, channel.Keys{output})
	if err != nil {
		return nil, nil, err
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
	for _, u := range p.Uses[index] {
		if u.Holder.Table != string(resource.TypeArc) {
			continue
		}
		words := u.Record + " " + u.At
		if len(u.Starts) > 0 {
			words += " (started by `" + strings.Join(u.Starts, "`, `") + "`)"
		}
		if reads.Contains(u.Holder) {
			both = append(both, words)
		} else {
			woken = append(woken, words)
		}
	}
	for _, e := range uses {
		if p.RecordOf(e.Holder).Type != resource.TypeTask || reads.Contains(e.Holder) {
			continue
		}
		words, err := p.Name(ctx, p.tx, e.Holder)
		if err != nil {
			return nil, nil, err
		}
		woken = append(woken, words)
	}
	slices.Sort(woken)
	slices.Sort(both)
	return slices.Compact(woken), slices.Compact(both), nil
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
			Name:    r.index.Name,
			Variant: status.VariantWarning,
			Message: "Stopped sending a time channel",
			Description: fmt.Sprintf(
				"The upgrade took `%s` out of the channels that %s sends, because the "+
					"channel no longer times a calculated channel. A task that sends "+
					"no other channel does not start until you add one.",
				r.index.Name,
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
	clock, err := p.svc.sharedClock(ctx, p.tx, r.calcs)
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
		name, err := p.text(ctx, c.Output)
		if err != nil {
			return err
		}
		outputs[i] = "`" + name + "`"
	}
	names := strings.Join(outputs, ", ")
	instead := "To act on each new value, use " + names + "."
	if clock != 0 {
		name, err := p.text(ctx, clock)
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
				r.index.Name,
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
	for _, u := range p.Uses[index.Key()] {
		placed.Add(u.Holder)
		out = append(out, u.Record+" "+u.At)
	}
	for _, e := range effects {
		id := gorp.ReferenceID{Table: e.Holder.Table, Name: e.Reference}
		if textReferences.Contains(id) && placed.Contains(e.Holder) {
			continue
		}
		words, err := p.Name(ctx, p.tx, e.Holder)
		if err != nil {
			return nil, err
		}
		out = append(
			out,
			fmt.Sprintf("%s (%s)", words, strings.ReplaceAll(e.Reference, "_", " ")),
		)
	}
	slices.Sort(out)
	return slices.Compact(out), nil
}

// text returns the text by which Arc names the channel with key: its path, in quotes
// when Arc reads the path only in quotes or a symbol of the language takes it.
func (p *clockPass) text(ctx context.Context, key channel.Key) (string, error) {
	chs, err := p.svc.channelsByKey(ctx, p.tx, channel.Keys{key})
	if err != nil {
		return "", err
	}
	paths, err := channel.Paths(ctx, p.tx, []channel.Channel{chs[key]})
	if err != nil {
		return "", err
	}
	return parser.ChannelText(channel.PathTexts(paths)[0], func(path string) bool {
		head, _, _ := strings.Cut(path, ".")
		return slices.ContainsFunc(stl.NewSymbols(), func(s *symbol.Symbol) bool {
			return s.Name == head
		})
	}), nil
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
// calculation, as tx holds them.
func (s *Service) retiredIndexes(
	ctx context.Context,
	tx gorp.Tx,
) ([]retiredIndex, error) {
	var calcs []Calculation
	if err := gorp.BindValues(s.table.NewRetrieve(), &calcs).
		Exec(ctx, tx); err != nil {
		return nil, err
	}
	if len(calcs) == 0 {
		return nil, nil
	}
	keys := make(channel.Keys, len(calcs))
	for i, c := range calcs {
		keys[i] = c.Output
	}
	chs, err := s.channelsByKey(ctx, tx, keys)
	if err != nil {
		return nil, err
	}
	var indexKeys channel.Keys
	for _, c := range calcs {
		if out, ok := chs[c.Output]; ok && !out.IsIndex && out.LocalIndex != 0 {
			indexKeys = append(indexKeys, out.Index())
		}
	}
	indexes, err := s.channelsByKey(ctx, tx, indexKeys)
	if err != nil {
		return nil, err
	}
	retired := make(map[channel.Key]retiredIndex, len(indexes))
	for _, c := range calcs {
		out, ok := chs[c.Output]
		if !ok || out.IsIndex || out.LocalIndex == 0 {
			continue
		}
		idx, ok := indexes[out.Index()]
		if !ok || !idx.Virtual || !idx.IsIndex {
			continue
		}
		r, seen := retired[idx.Key()]
		if !seen {
			r = retiredIndex{index: idx, outputs: set.New[gorp.Target]()}
		}
		r.calcs = append(r.calcs, c)
		r.outputs.Add(gorp.NewTarget(string(resource.TypeChannel), out.Key()))
		retired[idx.Key()] = r
	}
	return slices.SortedFunc(maps.Values(retired), func(a, b retiredIndex) int {
		return cmp.Compare(a.index.Key(), b.index.Key())
	}), nil
}

// sharedClock returns the index that primaryClock returns for each of calcs, or zero
// when it differs between two of them.
func (s *Service) sharedClock(
	ctx context.Context,
	tx gorp.Tx,
	calcs []Calculation,
) (channel.Key, error) {
	var clock channel.Key
	for i, c := range calcs {
		next, err := s.primaryClock(ctx, tx, c)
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
func (s *Service) primaryClock(
	ctx context.Context,
	tx gorp.Tx,
	c Calculation,
) (channel.Key, error) {
	passed := set.New(c.Output)
	for {
		reads, err := s.timingReads(ctx, tx, c)
		if err != nil {
			return 0, err
		}
		chs, err := s.channelsByKey(ctx, tx, reads)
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
			clocks, err := s.Clocks(ctx, tx, reads)
			if err != nil {
				return 0, err
			}
			if source, err = s.pick(ctx, inputs, clocks); err != nil {
				return 0, err
			}
		}
		if passed.Contains(source.Key()) {
			return 0, nil
		}
		passed.Add(source.Key())
		calcs, err := s.Outputs(ctx, tx, source.Key())
		if err != nil {
			return 0, err
		}
		next, calculated := calcs[source.Key()]
		if !calculated {
			if source.Virtual {
				return 0, nil
			}
			return source.Index(), nil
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

// clearIndex clears the index of each output of r.
func (s *Service) clearIndex(ctx context.Context, tx gorp.Tx, r retiredIndex) error {
	var timed []channel.Channel
	if err := s.channels.NewRetrieve().
		Where(s.channels.MatchIndexes(r.index.Key())).
		Entries(&timed).
		Exec(ctx, tx); err != nil {
		return err
	}
	entries := make([]*channel.Channel, 0, len(timed))
	for i := range timed {
		target := gorp.NewTarget(string(resource.TypeChannel), timed[i].Key())
		if r.outputs.Contains(target) {
			timed[i].LocalIndex = 0
			entries = append(entries, &timed[i])
		}
	}
	if len(entries) == 0 {
		return nil
	}
	return gorp.WrapWriter[channel.Key, *channel.Channel](tx).Set(ctx, entries...)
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
	name := r.index.Name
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

// lastSamples returns the last n stored samples of each of keys before end, or fewer
// when fewer exist. Each series of a data channel comes with the stamps of its index
// for the same alignments, unless keys holds the index.
func lastSamples(
	ctx context.Context,
	frm *framer.Service,
	keys channel.Keys,
	end telem.TimeStamp,
	n int64,
) (framer.Frame, error) {
	it, err := frm.OpenIterator(ctx, framer.IteratorConfig{
		Keys:      keys,
		Bounds:    telem.TimeRange{Start: telem.TimeStampMin, End: end},
		ChunkSize: n,
	})
	if err != nil {
		return framer.Frame{}, err
	}
	var fr framer.Frame
	if it.SeekLast() && it.Prev(framer.IteratorAutoSpan) {
		fr = it.Value()
	}
	if err = errors.Combine(it.Error(), it.Close()); err != nil {
		return framer.Frame{}, err
	}
	return fr, nil
}

// medianInterval returns the median interval between the stamps of series, a read of an
// index, or of the clocks of a channel with no index, in the stretch of its newest
// sample: the samples on the clock of the newest stamp whose alignments share the
// domain of the newest sample there. It returns false when the stretch holds fewer than
// 2 samples.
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

// timeKey returns the key whose read gives the stamps of ch, a stored channel: its
// index, or ch itself when it has none.
func timeKey(ch channel.Channel) channel.Key {
	if idx := ch.Index(); idx != 0 {
		return idx
	}
	return ch.Key()
}

// stampsOf returns the stamps of ch, a stored channel, in fr, a read of timeKey(ch).
// The clocks of its segments give the stamps of a channel with no index.
func stampsOf(fr framer.Frame, ch channel.Channel) []telem.Series {
	if ch.Index() == 0 {
		return fr.TimeOf(ch.Key()).Series
	}
	return fr.Get(ch.Index()).Series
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
func (s *Service) pick(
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
		fr, err := lastSamples(
			ctx,
			s.framer,
			channel.Keys{timeKey(in)},
			telem.TimeStampMax,
			rateSamples,
		)
		if err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return channel.Channel{}, ctxErr
			}
			if !errors.Is(err, query.ErrNotFound) {
				s.handleError(errors.Wrapf(
					err,
					"failed to read the timestamps of channel %s to pick the clock that "+
						"replaces the index of a calculation",
					in.Name,
				))
			}
			continue
		}
		span, ok := medianInterval(stampsOf(fr, in))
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
