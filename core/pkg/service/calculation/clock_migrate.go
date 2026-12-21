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

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/gorp/migrate"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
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
// movable accepts, moves onto the clock of the calculation: the index of the stored
// channel at the end of its chain of primary inputs. A calculation with no such clock
// moves no record. Every other record keeps the removed channel or loses it by the
// delete rule of its reference. An index that a record refuses to lose stays, and times
// no output. One warning status lists each record that keeps, loses, or is deleted with
// a removed channel, each record whose text can name one, and each index that stays
// with every record that holds it. ClockMigration reads the tables of every record that
// holds a channel, so it runs after they open, and after PrimaryMigration.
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

// primaryClock returns the index of the stored channel at the end of the chain of
// primary inputs of c, or zero when the chain ends at no stored channel.
func (s *Service) primaryClock(
	ctx context.Context,
	tx gorp.Tx,
	c Calculation,
) (channel.Key, error) {
	source, err := s.primarySource(ctx, tx, c)
	if err != nil || source.Virtual {
		return 0, err
	}
	return source.Index(), nil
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
		"These records now use the channel that times their calculation. If their "+
			"text names the deleted channel, change the text: ",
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
			"channel. A calculated channel now takes the timestamps of its primary " +
			"input. " + strings.Join(parts, " "),
		Time: telem.Now(),
	}, true
}
