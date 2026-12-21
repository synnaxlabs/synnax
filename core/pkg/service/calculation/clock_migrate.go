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
// delete rule of its reference. An index that a record refuses to lose stays, with the
// index of each output that it times. One warning status lists each record that keeps,
// loses, or is deleted with a removed channel, each record whose text can name one,
// and each index that stays. ClockMigration reads the tables of every record that holds
// a channel, so it runs after they open, and after PrimaryMigration.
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
				if refusals := refusalsOf(effects); len(refusals) > 0 {
					report.refused = append(report.refused, refusedIndex{
						index:    r.index.Name,
						refusals: refusals,
					})
					continue
				}
				if err = s.clearIndex(ctx, tx, r.index.Key()); err != nil {
					return err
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
	byOutput := make(map[channel.Key]Calculation, len(calcs))
	var keys channel.Keys
	for _, c := range calcs {
		byOutput[c.Output] = c
		keys = append(keys, c.Output)
		if c.Primary != nil {
			keys = append(keys, *c.Primary)
		}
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
	clocks := make(map[channel.Key]channel.Key, len(indexes))
	for _, c := range calcs {
		out, ok := chs[c.Output]
		if !ok || out.IsIndex || out.LocalIndex == 0 {
			continue
		}
		idx, ok := indexes[out.Index()]
		if !ok || !idx.Virtual || !idx.IsIndex {
			continue
		}
		clock := chainClock(c, byOutput, chs)
		if prev, seen := clocks[idx.Key()]; seen && prev != clock {
			clock = 0
		}
		clocks[idx.Key()] = clock
	}
	out := make([]retiredIndex, 0, len(clocks))
	for k, clock := range clocks {
		out = append(out, retiredIndex{index: indexes[k], clock: clock})
	}
	slices.SortFunc(out, func(a, b retiredIndex) int {
		return cmp.Compare(a.index.Key(), b.index.Key())
	})
	return out, nil
}

// chainClock returns the index of the channel at the end of the chain of primary inputs
// of c, the first channel of the chain that no calculation in byOutput writes, from the
// channels in chs. It returns zero when the chain ends at no channel, at a virtual
// channel, or comes back to a calculation it passed.
func chainClock(
	c Calculation,
	byOutput map[channel.Key]Calculation,
	chs map[channel.Key]channel.Channel,
) channel.Key {
	passed := set.New(c.Output)
	for c.Primary != nil && !passed.Contains(*c.Primary) {
		p := *c.Primary
		passed.Add(p)
		if next, ok := byOutput[p]; ok {
			c = next
			continue
		}
		ch, ok := chs[p]
		if !ok || ch.Virtual {
			return 0
		}
		return ch.Index()
	}
	return 0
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

// clearIndex clears the index of each channel that index times.
func (s *Service) clearIndex(ctx context.Context, tx gorp.Tx, index channel.Key) error {
	var timed []channel.Channel
	if err := s.channels.NewRetrieve().
		Where(s.channels.MatchIndexes(index)).
		Entries(&timed).
		Exec(ctx, tx); err != nil || len(timed) == 0 {
		return err
	}
	entries := make([]*channel.Channel, len(timed))
	for i := range timed {
		timed[i].LocalIndex = 0
		entries[i] = &timed[i]
	}
	return gorp.WrapWriter[channel.Key, *channel.Channel](tx).Set(ctx, entries...)
}

// refusalsOf returns each holder that refuses the delete that effects plans, other than
// a channel that the index times, whose index the migration clears.
func refusalsOf(effects gorp.DeleteEffects) []gorp.DeleteEffect {
	var out []gorp.DeleteEffect
	for _, e := range effects.Restricts {
		if e.Holder.Table == string(resource.TypeChannel) && e.Reference == "index" {
			continue
		}
		out = append(out, e)
	}
	return out
}

// refusedIndex is an index that stays because the records in refusals refuse its
// delete.
type refusedIndex struct {
	index    string
	refusals []gorp.DeleteEffect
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
		holders := make([]string, len(r.refusals))
		for i, e := range r.refusals {
			holders[i] = holderText(e, r.index)
		}
		sentence(
			fmt.Sprintf("The upgrade kept `%s` because these records refuse its "+
				"delete: ", r.index),
			holders,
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
