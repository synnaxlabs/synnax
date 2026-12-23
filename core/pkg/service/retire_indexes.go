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
	"uuid"

	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/gorp/migrate"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/policy"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/channel/retired"
	"github.com/synnaxlabs/synnax/pkg/service/lineplot"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	"go.uber.org/zap"
)

// indexRetirement removes the index channels of v0.62: a time belongs to its data
// channels, and storage keeps the samples of an index as their clock.
type indexRetirement struct {
	storage      *cesium.DB
	framer       *framer.Service
	channels     *channel.Service
	calculations *calculation.Service
	arcs         *arc.Service
	plots        *lineplot.Service
	policies     *policy.Service
	statuses     *status.Service
	// name names the record of a holder for a person.
	name calculation.HolderName
	// stream is the reference of a Sift stream to its channels, and unlist takes a
	// channel out of the list of one.
	stream gorp.ReferenceID
	unlist func(context.Context, gorp.Tx, gorp.Target, channel.Key) error
}

// programTables are the tables of the records that name a channel in text, which
// retirePass.convert moves.
var programTables = set.New(
	string(resource.TypeArc),
	string(resource.TypeCalculation),
)

// migration returns the migration that retires the index channels. An index that holds
// samples of its own, and none of a channel that it times, stays as a timestamp
// channel, and so does an empty one that a record holds. Each other index goes:
//
//   - A line plot against it plots against time.
//   - A record that reads its samples moves onto a new calculated channel of the times
//     of one of its data channels, under the same name.
//   - A stream loses it from its list, since each channel goes out with its times.
//   - The text or the graph of an Arc, and a calculation, take the time of a data
//     channel (retired.Convert).
//   - Its times at which no other channel has a sample go to a new timestamp channel,
//     since storage deletes them with the last channel that it timed.
//
// It runs after calculation.Service.ClockMigration, which moves records onto indexes.
// It is the last reader of the index facts (channel.IndexFacts), so it deletes them.
func (r indexRetirement) migration() gorp.Migration {
	return migrate.New(
		"v63_retire_indexes",
		func(ctx context.Context, tx gorp.Tx, ins alamos.Instrumentation) error {
			facts, err := channel.IndexFacts(ctx, tx)
			if err != nil {
				return err
			}
			end := r.channels.NewWriter(tx).DeleteIndexFacts
			if !lo.SomeBy(lo.Values(facts), func(f channel.IndexFact) bool {
				return f.IsIndex
			}) {
				return end(ctx)
			}
			stored, err := r.storage.Keys()
			if err != nil {
				return err
			}
			p := retirePass{
				indexRetirement: r,
				ins:             ins,
				tx:              tx,
				facts:           facts,
				users:           usersOf(facts),
				kept:            make(map[channel.Key]channel.Key),
				stays:           make(set.Set[channel.Key]),
				gone:            make(map[channel.Key]string),
				extra:           make(map[channel.Key]channel.Key),
				owed:            make(map[channel.Key]channel.Key),
				retired:         make(map[channel.Key]retired.Channel),
			}
			if err = p.exec(
				ctx, channel.RetiringIndexes(facts, stored), stored,
			); err != nil {
				return err
			}
			return end(ctx)
		},
	)
}

// usersOf returns the data channels of facts that each index times, in key order. It
// takes the records alone, since storage also names channels that an index never timed
// (cesium.StoredKey.Users).
func usersOf(facts map[channel.Key]channel.IndexFact) map[channel.Key]channel.Keys {
	users := make(map[channel.Key]channel.Keys)
	for key, f := range facts {
		if !f.IsIndex && f.Index != 0 {
			users[f.Index] = append(users[f.Index], key)
		}
	}
	for _, keys := range users {
		slices.Sort(keys)
	}
	return users
}

// retirePass is one execution of the migration.
type retirePass struct {
	indexRetirement
	ins   alamos.Instrumentation
	tx    gorp.Tx
	facts map[channel.Key]channel.IndexFact
	users map[channel.Key]channel.Keys
	// kept maps each index that a record reads to the calculated channel that takes its
	// place.
	kept map[channel.Key]channel.Key
	// stays holds each index that stays and timed a channel.
	stays set.Set[channel.Key]
	// gone maps each index whose name no channel takes, since a program must stop on
	// it, to the name that the index or its channel of kept takes.
	gone map[channel.Key]string
	// extra maps each index to the channel that takes its times at which no other
	// channel has a sample.
	extra map[channel.Key]channel.Key
	// owed holds the entries of extra whose index has such times in storage.
	owed map[channel.Key]channel.Key
	// retired holds each result of retiredChannel, which reads storage.
	retired map[channel.Key]retired.Channel
}

func (p *retirePass) exec(
	ctx context.Context,
	retiring channel.Keys,
	stored []cesium.StoredKey,
) error {
	_, effects, err := p.channels.PlanDelete(ctx, p.tx, retiring)
	if err != nil {
		return err
	}
	if retiring, err = p.refused(ctx, retiring, effects.Restricts); err != nil {
		return err
	}
	if err = p.stay(ctx, retiring, stored); err != nil {
		return err
	}
	// The plots go first: a plot against an index needs no calculated channel, and the
	// move of a plot would put its x-axis on one.
	if err = p.plots.NewWriter(p.tx).
		ClearX(ctx, slices.Concat(retiring, p.stays.Slice())); err != nil {
		return err
	}
	if _, effects, err = p.channels.PlanDelete(ctx, p.tx, retiring); err != nil {
		return err
	}
	if err = p.keep(ctx, retiring, effects); err != nil {
		return err
	}
	if err = p.unlistAll(ctx, retiring, effects.Restricts); err != nil {
		return err
	}
	if err = p.warnWritten(ctx, retiring, effects); err != nil {
		return err
	}
	needed, storePrograms, err := p.convert(ctx, retiring)
	if err != nil {
		return err
	}
	if err = p.keepExtra(ctx, retiring, needed); err != nil {
		return err
	}
	if err = storePrograms(ctx); err != nil {
		return err
	}
	if err = p.grant(ctx, retiring); err != nil {
		return err
	}
	return p.channels.NewWriter(p.tx).RetireIndexes(
		ctx, retiring, p.kept, p.owed, p.gone,
	)
}

// reads reports whether e holds a channel for the samples of it, and is no text.
func (p *retirePass) reads(e gorp.DeleteEffect) bool {
	d, ok := channel.DirectionOfTag(e.Tag)
	return ok && d == channel.DirectionRead &&
		!programTables.Contains(e.Holder.Table) &&
		referenceOf(e) != p.stream
}

// writes reports whether e holds a channel to write samples to it, and is no text.
func writes(e gorp.DeleteEffect) bool {
	d, ok := channel.DirectionOfTag(e.Tag)
	return ok && d == channel.DirectionWrite &&
		!programTables.Contains(e.Holder.Table)
}

func referenceOf(e gorp.DeleteEffect) gorp.ReferenceID {
	return gorp.ReferenceID{Table: e.Holder.Table, Name: e.Reference}
}

// keyOf returns the key of the channel that e holds.
func keyOf(e gorp.DeleteEffect) (channel.Key, error) {
	return channel.ParseKey(e.Target.Key)
}

// refused returns retiring without each index that a record still refuses to give up,
// or whose samples a record reads while no data channel has its times. A warning names
// each one with its records, but not one that a task writes, as it still gets samples.
func (p *retirePass) refused(
	ctx context.Context,
	retiring channel.Keys,
	restricts []gorp.DeleteEffect,
) (channel.Keys, error) {
	var (
		holders = make(map[channel.Key][]string)
		written = make(set.Set[channel.Key])
	)
	for _, e := range restricts {
		key, err := keyOf(e)
		if err != nil {
			return nil, err
		}
		if referenceOf(e) == p.stream ||
			p.reads(e) && len(p.users[key]) > 0 {
			continue
		}
		name, err := p.name(ctx, p.tx, e.Holder)
		if err != nil {
			return nil, err
		}
		holders[key] = append(holders[key], name)
		if writes(e) {
			written.Add(key)
		}
	}
	kept := slices.DeleteFunc(slices.Clone(retiring), func(key channel.Key) bool {
		return len(holders[key]) > 0
	})
	var parts []string
	for _, key := range slices.Sorted(maps.Keys(holders)) {
		if written.Contains(key) {
			continue
		}
		path, err := p.path(ctx, key)
		if err != nil {
			return nil, err
		}
		slices.Sort(holders[key])
		parts = append(parts, fmt.Sprintf(
			"`%s`, which these use: %s",
			path,
			strings.Join(slices.Compact(holders[key]), ", "),
		))
	}
	if len(parts) == 0 {
		return kept, nil
	}
	if err := p.warn(
		ctx,
		"Kept time channels that a record needs",
		"Each channel now has timestamps of its own, so these channels time no other "+
			"channel. New samples do not go to them: "+strings.Join(parts, "; ")+
			". Choose a data channel there, then delete the time channel.",
	); err != nil {
		return nil, err
	}
	return kept, nil
}

// stay makes each index that is not in retiring a channel that times none, or deletes
// it when it has no samples and no record holds it.
func (p *retirePass) stay(
	ctx context.Context,
	retiring channel.Keys,
	stored []cesium.StoredKey,
) error {
	staying := make(set.Set[channel.Key])
	for key, f := range p.facts {
		if f.IsIndex {
			staying.Add(key)
		}
	}
	staying.Remove(retiring...)
	if len(staying) == 0 {
		return nil
	}
	if err := p.channels.NewWriter(p.tx).
		RecordUsers(ctx, staying.Slice()); err != nil {
		return err
	}
	timed := lo.FilterKeys(p.facts, func(_ channel.Key, f channel.IndexFact) bool {
		return staying.Contains(f.Index)
	})
	if err := channel.ClearIndexFacts(ctx, p.tx, timed); err != nil {
		return err
	}
	deleted, err := p.deleteEmpty(ctx, staying, stored)
	if err != nil {
		return err
	}
	staying.Remove(deleted...)
	for key := range staying {
		if len(p.users[key]) > 0 {
			p.stays.Add(key)
		}
	}
	return nil
}

// deleteEmpty deletes each index of indexes that has no samples, that no record holds,
// and that no program names, and returns their keys.
func (p *retirePass) deleteEmpty(
	ctx context.Context,
	indexes set.Set[channel.Key],
	stored []cesium.StoredKey,
) (channel.Keys, error) {
	empty := maps.Clone(indexes)
	for _, s := range stored {
		if !s.Deleted && s.Size > 0 {
			empty.Remove(channel.Key(s.Key))
		}
	}
	keys := slices.Sorted(maps.Keys(empty))
	_, effects, err := p.channels.PlanDelete(ctx, p.tx, keys)
	if err != nil {
		return nil, err
	}
	for _, e := range slices.Concat(
		effects.Restricts,
		effects.Weak,
		effects.Detaches,
		effects.Cascades,
	) {
		// The status of a channel goes with it.
		if e.Holder.Table == string(resource.TypeStatus) {
			continue
		}
		key, err := keyOf(e)
		if err != nil {
			return nil, err
		}
		empty.Remove(key)
	}
	if len(empty) == 0 {
		return nil, nil
	}
	_, named, err := p.programs(ctx, slices.Sorted(maps.Keys(empty)))
	if err != nil {
		return nil, err
	}
	empty.Remove(named.Slice()...)
	deleted := channel.Keys(slices.Sorted(maps.Keys(empty)))
	w := p.channels.NewWriter(p.tx)
	for _, key := range deleted {
		if err = w.Delete(ctx, key, false); err != nil {
			return nil, err
		}
	}
	return deleted, nil
}

// keep moves each record that reads the samples of an index of retiring onto a new
// calculated channel of the times of its data channel with the newest sample, and fills
// p.kept. The calculated channel has a name for the time of the transaction only, since
// the index still has its own.
func (p *retirePass) keep(
	ctx context.Context,
	retiring channel.Keys,
	effects gorp.DeleteEffects,
) error {
	moves, read, err := p.readers(retiring, effects)
	if err != nil || len(read) == 0 {
		return err
	}
	if err = p.createKept(ctx, read); err != nil {
		return err
	}
	return p.channels.NewWriter(p.tx).Retarget(ctx, p.kept, moves.Contains)
}

// createKept adds to p.kept a new calculated channel of the times of one data channel
// for each index of indexKeys, which all timed one.
func (p *retirePass) createKept(
	ctx context.Context,
	indexKeys set.Set[channel.Key],
) error {
	var indexes []channel.Channel
	if err := p.channels.NewRetrieve().
		Where(channel.MatchKeys(slices.Sorted(maps.Keys(indexKeys))...)).
		Entries(&indexes).
		Exec(ctx, p.tx); err != nil {
		return err
	}
	var shared []string
	for _, index := range indexes {
		ch, err := p.retiredChannel(ctx, index.Key())
		if err != nil {
			return err
		}
		source, _ := ch.Source(nil)
		p.kept[index.Key()], err = p.calculations.NewWriter(p.tx).CreateTimeOf(
			ctx,
			source.Key,
			channel.Channel{
				Name: "retire_" + strings.ReplaceAll(
					uuid.New().String(),
					"-",
					"_",
				),
				Group:       index.Group,
				Description: index.Description,
			},
		)
		if err != nil {
			return err
		}
		if len(ch.Users) > 1 {
			shared = append(shared, fmt.Sprintf(
				"`%s` has the times of `%s`",
				ch.Path,
				source.Path,
			))
		}
	}
	return p.warnShared(ctx, shared)
}

// readers returns the references of effects through which a record reads the samples of
// an index of retiring that timed a channel, and those indexes.
func (p *retirePass) readers(
	retiring channel.Keys,
	effects gorp.DeleteEffects,
) (moves set.Set[gorp.ReferenceID], read set.Set[channel.Key], err error) {
	moves, read = make(set.Set[gorp.ReferenceID]), make(set.Set[channel.Key])
	for _, e := range slices.Concat(effects.Restricts, effects.Weak, effects.Detaches) {
		if !p.reads(e) {
			continue
		}
		key, err := keyOf(e)
		if err != nil {
			return nil, nil, err
		}
		if len(p.users[key]) == 0 || !slices.Contains(retiring, key) {
			continue
		}
		moves.Add(referenceOf(e))
		read.Add(key)
	}
	return moves, read, nil
}

// warnShared warns that each index of shared, a text for each, timed several channels
// and now has the times of one. It does nothing for no texts.
func (p *retirePass) warnShared(ctx context.Context, shared []string) error {
	if len(shared) == 0 {
		return nil
	}
	return p.warn(
		ctx,
		"Kept time channels as calculated channels",
		"Each channel now has timestamps of its own. These time channels had several "+
			"channels, and a plot, a table, a log, a schematic, or a task still "+
			"uses them, so each is now a calculated channel of the times of one "+
			"channel: "+strings.Join(shared, "; ")+". A time at which only another "+
			"channel had a sample is not in it.",
	)
}

// keepExtra creates a channel for each index of needed, and for each one of retiring
// with times at which no other channel has a sample. It fills p.extra, and p.owed for
// channel.Service.CopyExtraTimes, which copies the times after the commit. A warning
// names each channel that gets times, and each index whose times storage cannot read.
func (p *retirePass) keepExtra(
	ctx context.Context,
	retiring, needed channel.Keys,
) error {
	stored := lo.Reject(retiring, func(key channel.Key, _ int) bool {
		return p.facts[key].Virtual
	})
	counts, err := p.storage.UnusedStamps(ctx, stored.Uint32())
	if err != nil {
		return err
	}
	var (
		copied, unread []string
		w              = p.channels.NewWriter(p.tx)
	)
	for _, key := range retiring {
		count, readable := counts[uint32(key)]
		readable = readable || p.facts[key].Virtual
		if count > 0 || slices.Contains(needed, key) {
			extra, err := w.CreateExtra(ctx, key)
			if err != nil {
				return err
			}
			p.extra[key] = extra.Key()
		}
		if readable && count == 0 {
			continue
		}
		from, err := p.path(ctx, key)
		if err != nil {
			return err
		}
		if !readable {
			unread = append(unread, "`"+from+"`")
			continue
		}
		p.owed[key] = p.extra[key]
		to, err := p.path(ctx, p.extra[key])
		if err != nil {
			return err
		}
		copied = append(copied, fmt.Sprintf("`%s` has times of `%s`", to, from))
	}
	return p.warnExtra(ctx, copied, unread)
}

// warnExtra warns of the times that keepExtra keeps, with a text of copied for each
// index, and of the indexes of unread, whose times storage cannot read.
func (p *retirePass) warnExtra(ctx context.Context, copied, unread []string) error {
	if len(copied) > 0 {
		if err := p.warn(
			ctx,
			"Kept times that no channel has a sample at",
			"Each channel now has timestamps of its own. Some time channels also held "+
				"times at which none of their channels has a sample: event marks, or "+
				"the times of a deleted channel. Those times are now in channels of "+
				"their own: "+strings.Join(copied, "; ")+". Delete a channel that you "+
				"do not need.",
		); err != nil {
			return err
		}
	}
	if len(unread) == 0 {
		return nil
	}
	return p.warn(
		ctx,
		"Failed to check time channels for more times",
		"Each channel now has timestamps of its own. Storage could not read a part of "+
			"the data, so the Core does not know whether these time channels also held "+
			"times at which none of their channels has a sample: "+
			strings.Join(unread, ", ")+". The samples of their channels keep their "+
			"times. The log of the Core names the file that failed.",
	)
}

// lastStamp returns the time of the newest stored sample of the channel with key, or 0
// when it has none. When storage cannot read it, lastStamp logs a warning with the
// error and returns 0, so that a damaged file does not stop the start of the Core.
func lastStamp(
	ctx context.Context,
	ins alamos.Instrumentation,
	frames *framer.Service,
	key channel.Key,
) (telem.TimeStamp, error) {
	unread := func(err error) (telem.TimeStamp, error) {
		if ctx.Err() != nil {
			return 0, ctx.Err()
		}
		ins.L.Warn(
			"failed to read the last sample of a channel, so it counts as empty",
			zap.Stringer("channel", key),
			zap.Error(err),
		)
		return 0, nil
	}
	it, err := frames.OpenIterator(ctx, framer.IteratorConfig{
		Keys:      channel.Keys{key},
		Bounds:    telem.TimeRangeMax,
		ChunkSize: 1,
	})
	if err != nil {
		return unread(err)
	}
	var last telem.TimeStamp
	if it.SeekLast() && it.Prev(framer.IteratorAutoSpan) {
		for _, times := range it.Value().Times() {
			if times.Len() > 0 {
				last = max(last, times.ValueAt[telem.TimeStamp](-1))
			}
		}
	}
	if err = errors.Combine(it.Error(), it.Close()); err != nil {
		return unread(err)
	}
	return last, nil
}

// unlistAll takes each index of retiring out of the lists of the streams among
// restricts.
func (p *retirePass) unlistAll(
	ctx context.Context,
	retiring channel.Keys,
	restricts []gorp.DeleteEffect,
) error {
	for _, e := range restricts {
		if referenceOf(e) != p.stream {
			continue
		}
		key, err := keyOf(e)
		if err != nil {
			return err
		}
		if !slices.Contains(retiring, key) {
			continue
		}
		if err = p.unlist(ctx, p.tx, e.Holder, key); err != nil {
			return err
		}
	}
	return nil
}

// grant takes each index of retiring out of the access policies that name it. In its
// place, a policy gets the calculated channel of p.kept with its calculation, and the
// channel of p.extra.
func (p *retirePass) grant(ctx context.Context, retiring channel.Keys) error {
	var policies []policy.Policy
	if err := p.policies.NewRetrieve().Entries(&policies).Exec(ctx, p.tx); err != nil {
		return err
	}
	instead := make(map[resource.ID][]resource.ID, len(retiring))
	for _, key := range retiring {
		instead[channel.ResourceID(key)] = nil
	}
	if len(p.kept) > 0 {
		var calcs []calculation.Calculation
		if err := p.calculations.NewRetrieve().
			Where(calculation.MatchOutputs(slices.Collect(maps.Values(p.kept))...)).
			Entries(&calcs).
			Exec(ctx, p.tx); err != nil {
			return err
		}
		byOutput := lo.KeyBy(calcs, func(c calculation.Calculation) channel.Key {
			return c.Output
		})
		for index, output := range p.kept {
			instead[channel.ResourceID(index)] = []resource.ID{
				channel.ResourceID(output),
				calculation.ResourceID(byOutput[output].Key),
			}
		}
	}
	for index, extra := range p.extra {
		id := channel.ResourceID(index)
		instead[id] = append(instead[id], channel.ResourceID(extra))
	}
	w := p.policies.NewWriter(p.tx, true)
	for _, stored := range policies {
		objects := lo.Uniq(lo.FlatMap(
			stored.Objects,
			func(o resource.ID, _ int) []resource.ID {
				if ids, ok := instead[o]; ok {
					return ids
				}
				return []resource.ID{o}
			},
		))
		if slices.Equal(objects, stored.Objects) {
			continue
		}
		if err := w.Apply(ctx, stored.Key, policy.NewSetAction(policy.SetPayload{
			Path:  []string{"objects"},
			Value: objects,
		})); err != nil {
			return err
		}
	}
	return nil
}

// path returns the path of the channel with key.
func (p *retirePass) path(ctx context.Context, key channel.Key) (string, error) {
	var ch channel.Channel
	if err := p.channels.NewRetrieve().
		Where(channel.MatchKeys(key)).
		Entry(&ch).
		Exec(ctx, p.tx); err != nil {
		return "", err
	}
	paths, err := channel.Paths(ctx, p.tx, []channel.Channel{ch})
	if err != nil {
		return "", err
	}
	return channel.PathTexts(paths)[0], nil
}

// warn tells a person what the migration did.
func (p *retirePass) warn(ctx context.Context, message, description string) error {
	return p.statuses.NewWriter(p.tx).Set(ctx, &status.Status[any]{
		Name:        "Time channels",
		Variant:     status.VariantWarning,
		Message:     message,
		Description: description,
		Time:        telem.Now(),
	})
}
