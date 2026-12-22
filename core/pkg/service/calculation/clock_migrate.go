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

	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/gorp/migrate"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
)

// textReferences are the references to a channel whose holders also name it in text
// that a person types, which no retarget changes.
var textReferences = set.New(
	gorp.ReferenceID{Table: string(resource.TypeArc), Name: "reads"},
	gorp.ReferenceID{Table: string(resource.TypeArc), Name: "writes"},
	gorp.ReferenceID{Table: string(resource.TypeCalculation), Name: "reads"},
)

// ClockMigration returns the migration that removes the index that a v0.62 Core gave
// each calculated channel, its virtual <name>_time channel, and clears the index of
// the output. Each record that holds the removed index, through a reference that
// movable accepts, moves onto the clock of the input that timed the calculation: the
// index of the stored channel at the end of its chain, where pick chooses among
// several inputs. A calculation with no such clock moves no record. Every other record
// keeps the removed channel or loses it by the delete rule of its reference. An index
// that a record refuses to lose stays, and times no output. One warning status lists
// each record that keeps, loses, or is deleted with a removed channel, each record
// whose text can name one, and each index that stays with every record that holds it.
// ClockMigration reads the tables of every record that holds a channel, so it runs
// after they open.
func (s *Service) ClockMigration(
	statuses *status.Service,
	movable func(gorp.ReferenceID) bool,
) gorp.Migration {
	return migrate.New(
		"v63_retire_calculation_indexes",
		func(ctx context.Context, tx gorp.Tx, _ alamos.Instrumentation) error {
			retired, err := s.retiredIndexes(ctx, tx)
			if err != nil || len(retired) == 0 {
				return err
			}
			var (
				report retireReport
				moves  = make(map[channel.Key]channel.Key)
				w      = s.channels.NewWriter(tx)
			)
			for _, r := range retired {
				_, effects, err := s.channels.PlanDelete(
					ctx,
					tx,
					channel.Keys{r.index.Key()},
				)
				if err != nil {
					return err
				}
				if err = s.clearIndex(ctx, tx, r); err != nil {
					return err
				}
				if refusals := refusalsOf(effects, r.outputs); len(refusals) > 0 {
					report.refused = append(report.refused, refusedIndex{
						index:    r.index.Name,
						refusals: refusals,
						others: slices.Concat(
							effects.Weak,
							effects.Detaches,
							effects.Cascades,
						),
					})
					continue
				}
				report.add(r, effects, movable)
				if r.clock == 0 {
					if err = w.Delete(ctx, r.index.Key(), false); err != nil {
						return err
					}
					continue
				}
				moves[r.index.Key()] = r.clock
			}
			if err = w.Replace(ctx, moves, movable); err != nil {
				return err
			}
			warning, ok := report.status()
			if !ok {
				return nil
			}
			return statuses.NewWriter(tx).Set(ctx, &warning)
		},
	)
}

// retiredIndex is the virtual index of one or more calculated channels, with the clock
// that its holders move to, or zero for none.
type retiredIndex struct {
	index channel.Channel
	clock channel.Key
	// outputs are the calculated channels that index times.
	outputs set.Set[gorp.Target]
}

// retiredIndexes returns, sorted by key, each virtual index that times the output of a
// calculation, as tx holds them. Its clock is the clock that every calculation it times
// shares, or zero when they do not share one.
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
		clock, err := s.primaryClock(ctx, tx, c)
		if err != nil {
			return nil, err
		}
		r, seen := retired[idx.Key()]
		if !seen {
			r = retiredIndex{
				index:   idx,
				clock:   clock,
				outputs: set.New[gorp.Target](),
			}
		} else if r.clock != clock {
			r.clock = 0
		}
		r.outputs.Add(gorp.NewTarget(string(resource.TypeChannel), out.Key()))
		retired[idx.Key()] = r
	}
	return slices.SortedFunc(maps.Values(retired), func(a, b retiredIndex) int {
		return cmp.Compare(a.index.Key(), b.index.Key())
	}), nil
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

// refusalsOf returns each holder that refuses the delete that effects plans, other than
// outputs, the calculated channels whose index the migration clears. Another channel
// that the index times refuses, since something other than a calculation can write its
// time.
func refusalsOf(
	effects gorp.DeleteEffects,
	outputs set.Set[gorp.Target],
) []gorp.DeleteEffect {
	var out []gorp.DeleteEffect
	for _, e := range effects.Restricts {
		if !outputs.Contains(e.Holder) {
			out = append(out, e)
		}
	}
	return out
}

// refusedIndex is an index that stays because the records in refusals refuse its
// delete.
type refusedIndex struct {
	index    string
	refusals []gorp.DeleteEffect
	// others are the other records that hold the index, which also stay on it.
	others []gorp.DeleteEffect
}

// retireReport collects the records that the warning of ClockMigration lists.
type retireReport struct {
	// kept hold a removed index through a weak reference that did not move.
	kept []string
	// lost lose a removed index by the delete rule of their reference.
	lost []string
	// deleted are deleted with a removed index.
	deleted []string
	// text moved, but their text can still name a removed index.
	text []string
	// refused are the indexes that stay.
	refused []refusedIndex
}

// add records each holder in effects, the plan of the delete of r, that the migration
// does not move through movable.
func (rep *retireReport) add(
	r retiredIndex,
	effects gorp.DeleteEffects,
	movable func(gorp.ReferenceID) bool,
) {
	for _, list := range []struct {
		effects []gorp.DeleteEffect
		into    *[]string
	}{
		{effects.Weak, &rep.kept},
		{effects.Detaches, &rep.lost},
		{effects.Cascades, &rep.deleted},
	} {
		for _, e := range list.effects {
			id := gorp.ReferenceID{Table: e.Holder.Table, Name: e.Reference}
			moved := r.clock != 0 && movable(id)
			switch {
			case !moved:
				*list.into = append(*list.into, holderText(e, r.index.Name))
			case textReferences.Contains(id):
				rep.text = append(rep.text, holderText(e, r.index.Name))
			}
		}
	}
}

// holderText returns the text that names the holder of e, which holds the index named
// index.
func holderText(e gorp.DeleteEffect, index string) string {
	return fmt.Sprintf(
		"%s %s (%s, `%s`)",
		e.Holder.Table,
		e.Holder.Key,
		e.Reference,
		index,
	)
}

// holderTexts returns the holderText of each effect in effects.
func holderTexts(effects []gorp.DeleteEffect, index string) []string {
	out := make([]string, len(effects))
	for i, e := range effects {
		out[i] = holderText(e, index)
	}
	return out
}

// status returns the warning that lists the records of rep, and false when rep lists
// none.
func (rep *retireReport) status() (Status, bool) {
	var parts []string
	sentence := func(lead string, holders []string) {
		if len(holders) > 0 {
			parts = append(parts, lead+strings.Join(holders, ", ")+".")
		}
	}
	sentence("These records keep the deleted channel: ", rep.kept)
	sentence("These records lost the deleted channel: ", rep.lost)
	sentence("These records were deleted with the channel: ", rep.deleted)
	sentence(
		"These records now use the timestamps of an input of the calculation. If "+
			"their text names the deleted channel, change the text. If they also read "+
			"the calculated channel, use its own timestamps: ",
		rep.text,
	)
	for _, r := range rep.refused {
		sentence(
			fmt.Sprintf("The upgrade kept `%s`, but the calculation no longer writes "+
				"to it. These records refuse its delete: ", r.index),
			holderTexts(r.refusals, r.index),
		)
		sentence(
			fmt.Sprintf("These records also stay on `%s`: ", r.index),
			holderTexts(r.others, r.index),
		)
	}
	if len(parts) == 0 {
		return Status{}, false
	}
	return Status{
		Name:    "Calculated channels",
		Variant: status.VariantWarning,
		Message: "Deleted the time channels of calculated channels",
		Description: "The upgrade deleted the `_time` channel of each calculated " +
			"channel. A calculated channel now takes the timestamps of its input, or " +
			"has timestamps of its own when it reads several. " +
			strings.Join(parts, " "),
		Time: telem.Now(),
	}, true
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
