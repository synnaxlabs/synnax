// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package channel

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/samber/lo"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/handle"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
)

// RetiringIndexes returns the index channels in facts whose records the upgrade from
// v0.62 removes, in key order, given the keys that storage holds. The samples of such
// an index stay as the clock of the channels that it timed. An index stays a channel
// when only its own samples tell of it:
//
//   - It has samples, and no channel that it times has any.
//   - It has no samples, and it times no channel or is virtual.
func RetiringIndexes(facts map[Key]IndexFact, stored []cesium.StoredKey) Keys {
	var (
		// hold holds each channel with samples.
		hold = make(set.Set[Key], len(stored))
		// times holds each index that times a channel, and live each one that times a
		// channel with samples.
		times, live = make(set.Set[Key]), make(set.Set[Key])
	)
	for _, s := range stored {
		if !s.Deleted && s.Size > 0 {
			hold.Add(Key(s.Key))
		}
	}
	for _, f := range facts {
		if f.IsIndex || f.Index == 0 {
			continue
		}
		times.Add(f.Index)
		if hold.Contains(f.Key) {
			live.Add(f.Index)
		}
	}
	return slices.DeleteFunc(slices.Sorted(maps.Keys(facts)), func(key Key) bool {
		f := facts[key]
		switch {
		case !f.IsIndex:
			return true
		case hold.Contains(key):
			return !live.Contains(key)
		}
		return f.Virtual || !times.Contains(key)
	})
}

// RetireIndexes removes the records of the index channels with keys, and writes a
// RetiredClock for each one. Each channel that one of them timed then has no index. The
// samples of the indexes stay in storage as clocks. It fails with a gorp.RestrictError
// when a record that refuses the delete of a channel still holds one of them. It leaves
// no tombstone, so a new channel at the path of one takes over none of its links.
//
// kept maps an index of keys to the channel, in the same folder, that takes its handle.
// When no channel can have the path of the index any more, it takes the first free
// handle after that.
//
// gone maps an index to its new handle of FreeHandle. The channel of kept takes that
// handle, or the index itself when keys does not hold it.
//
// extra maps an index of keys to a channel of CreateExtra in the same transaction. For
// each index of owed, the next Service.CopyExtraTimes after the commit copies the
// stamps of the index that time no other channel there.
func (w Writer) RetireIndexes(
	ctx context.Context,
	keys Keys,
	kept, extra map[Key]Key,
	owed set.Set[Key],
	gone map[Key]Handle,
) error {
	handles, err := w.newHandles(ctx, keys, kept, gone)
	if err != nil {
		return err
	}
	if len(keys) == 0 {
		return w.setHandles(ctx, handles)
	}
	facts, err := IndexFacts(ctx, w.tx)
	if err != nil {
		return err
	}
	users := usersOf(facts, keys)
	if err = w.createRetired(ctx, users, extra, owed); err != nil {
		return err
	}
	if err = ClearIndexFacts(
		ctx, w.tx, slices.Concat(slices.Collect(maps.Values(users))...),
	); err != nil {
		return err
	}
	if err = w.svc.table.NewDelete().
		Where(gorp.MatchKeys[Key, *Channel](keys...)).
		Exec(ctx, w.tx); err != nil {
		return err
	}
	if err = w.setHandles(ctx, handles); err != nil {
		return err
	}
	if err = w.clearLimitStatus(ctx); err != nil {
		return err
	}
	gorp.AfterEnd(w.tx, func(committed bool) {
		if !committed {
			return
		}
		w.svc.mu.Lock()
		w.svc.mu.externalNonVirtualSet.Remove(keys...)
		w.svc.mu.Unlock()
		w.svc.syncRecordedClocks(context.Background())
	})
	return nil
}

// RecordUsers writes a RetiredClock for each index channel of keys that times a
// channel. It is for the indexes that RetireIndexes does not get, before they stop
// timing their channels or lose their records.
func (w Writer) RecordUsers(ctx context.Context, keys Keys) error {
	facts, err := IndexFacts(ctx, w.tx)
	if err != nil {
		return err
	}
	return w.createRetired(ctx, lo.PickBy(
		usersOf(facts, keys),
		func(_ Key, users Keys) bool { return len(users) > 0 },
	), nil, nil)
}

// usersOf returns the data channels in facts that each index of indexes times, in key
// order.
func usersOf(facts map[Key]IndexFact, indexes Keys) map[Key]Keys {
	users := make(map[Key]Keys, len(indexes))
	for _, index := range indexes {
		users[index] = Keys{}
	}
	for _, key := range slices.Sorted(maps.Keys(facts)) {
		f := facts[key]
		if timed, ok := users[f.Index]; ok && !f.IsIndex {
			users[f.Index] = append(timed, key)
		}
	}
	return users
}

// createRetired writes the RetiredClock of each index that users holds, with its
// channels, and its channel in extra, which a copy goes to when owed holds the index.
func (w Writer) createRetired(
	ctx context.Context,
	users map[Key]Keys,
	extra map[Key]Key,
	owed set.Set[Key],
) error {
	if len(users) == 0 {
		return nil
	}
	var indexes []Channel
	if err := gorp.BindValues(w.svc.table.NewRetrieve().
		Where(gorp.MatchKeys[Key, *Channel](slices.Sorted(maps.Keys(users))...)),
		&indexes).
		Exec(ctx, w.tx); err != nil {
		return err
	}
	paths, err := Paths(ctx, w.tx, indexes)
	if err != nil {
		return err
	}
	texts := PathTexts(paths)
	clocks := lo.Map(indexes, func(c Channel, i int) *RetiredClock {
		r := &RetiredClock{Key: c.Key(), Path: texts[i], Users: users[c.Key()]}
		if to, ok := extra[r.Key]; ok {
			r.Extra, r.Copied = &to, !owed.Contains(r.Key)
		}
		return r
	})
	return w.svc.retiredClocks.NewCreate().Entries(&clocks).Exec(ctx, w.tx)
}

// RecordExtra makes extra the channel for the stamps of the retired clock with key that
// time no channel, in place of the one that its RetiredClock names. No stamps are
// copied there. It fails with query.ErrNotFound when key has no RetiredClock.
func (w Writer) RecordExtra(ctx context.Context, key, extra Key) error {
	return w.svc.retiredClocks.NewUpdate().
		Where(gorp.MatchKeys[Key, *RetiredClock](key)).
		Change(func(_ gorp.Context, c *RetiredClock) *RetiredClock {
			c.Extra, c.Copied = &extra, true
			return c
		}).
		Exec(ctx, w.tx)
}

// FreeHandle returns the first free handle after the one of the channel with key in its
// folder: the handle with _2, _3, and so on. It steps over the handles of promised.
func (w Writer) FreeHandle(
	ctx context.Context,
	key Key,
	promised set.Set[Handle],
) (Handle, error) {
	ch, err := w.index(ctx, key)
	if err != nil {
		return "", err
	}
	return w.svc.freeHandle(ctx, w.tx, placeOf(ch), handle.NumberedCased, promised)
}

// ExtraHandle returns the handle that CreateExtra gives the channel for the index with
// key: the handle of the index with _extra, or the first free handle after that in its
// folder.
func (w Writer) ExtraHandle(ctx context.Context, key Key) (Handle, error) {
	index, err := w.index(ctx, key)
	if err != nil {
		return "", err
	}
	return w.extraHandle(ctx, index)
}

func (w Writer) extraHandle(ctx context.Context, index Channel) (Handle, error) {
	index.Handle = handle.FromDashed(index.Handle+"_extra", "")
	place := placeOf(index)
	if held, err := w.svc.placeHeld(ctx, w.tx, place); err != nil || !held {
		return place.Name, err
	}
	return w.svc.freeHandle(ctx, w.tx, place, handle.NumberedCased, nil)
}

// CreateExtra creates a timestamp channel for the stamps of the index with key that
// time no other channel, and returns it. The channel sits in the folder of the index,
// under ExtraHandle, and has storage when the index has. The channel limit does not
// apply, since the channel takes the place of an index that RetireIndexes removes in
// the same transaction.
func (w Writer) CreateExtra(ctx context.Context, key Key) (Channel, error) {
	index, err := w.index(ctx, key)
	if err != nil {
		return Channel{}, err
	}
	extra, err := w.extraHandle(ctx, index)
	if err != nil {
		return Channel{}, err
	}
	created := []Channel{{
		Handle:      extra,
		Name:        index.Name,
		Group:       index.Group,
		Project:     index.Project,
		Description: index.Description,
		DataType:    telem.TimestampT,
		Virtual:     index.Virtual,
	}}
	if err = w.create(ctx, created, createOptions{replacesCounted: true}); err != nil {
		return Channel{}, err
	}
	return created[0], nil
}

// index returns the channel with key.
func (w Writer) index(ctx context.Context, key Key) (Channel, error) {
	var ch Channel
	err := w.svc.NewRetrieve().Where(MatchKeys(key)).Entry(&ch).Exec(ctx, w.tx)
	return ch, err
}

// newHandles returns the handle that RetireIndexes gives each channel of kept, and each
// index of gone that is not in retired. A program can still hold each old handle, so
// call it while the channels have them: no new handle is then an old one of another
// channel.
func (w Writer) newHandles(
	ctx context.Context,
	retired Keys,
	kept map[Key]Key,
	gone map[Key]Handle,
) (map[Key]Handle, error) {
	handles := make(map[Key]Handle, len(kept)+len(gone))
	for key, to := range kept {
		c, err := w.index(ctx, key)
		if err != nil {
			return nil, err
		}
		handles[to] = c.Handle
		if free, ok := gone[key]; ok {
			handles[to] = free
		} else if checkPath(c.Group, c.Handle) != nil {
			if handles[to], err = w.svc.freeHandle(
				ctx, w.tx, placeOf(c), handle.NumberedCased, nil,
			); err != nil {
				return nil, err
			}
		}
	}
	for key, free := range gone {
		if !slices.Contains(retired, key) {
			handles[key] = free
		}
	}
	return handles, nil
}

// setHandles gives each channel of handles its handle there.
func (w Writer) setHandles(ctx context.Context, handles map[Key]Handle) error {
	if len(handles) == 0 {
		return nil
	}
	return w.svc.table.NewUpdate().
		Where(gorp.MatchKeys[Key, *Channel](slices.Collect(maps.Keys(handles))...)).
		Change(func(_ gorp.Context, c *Channel) *Channel {
			c.Handle = handles[c.Key()]
			return c
		}).
		Exec(ctx, w.tx)
}

// extraTimesStatusKey is the key of the status that names the retired clocks whose copy
// failed.
const extraTimesStatusKey = "channel_extra_times"

// owedCopy is a copy of CopyExtraTimes that failed.
type owedCopy struct {
	// path is the path of the clock.
	path string
	err  error
}

// advice returns the text that tells a person how the copy gets made.
func (o owedCopy) advice() string {
	if errors.Is(o.err, cesium.ErrPartReadFailed) {
		return "Storage cannot read them, and the log of the Core names the file that " +
			"failed. When that file is back, the next start copies them"
	}
	return "Start the Core again to copy them"
}

// CopyExtraTimes makes each copy that RetireIndexes left to do, and marks it as made. A
// copy that a crash or an error ended goes on where it stopped. A copy that fails
// raises a warning status that names its clock and stays to do for the next start.
// Until a copy succeeds, CheckOwedTimes refuses the channel that it goes to. While
// storage cannot read a file of the clock, the copy fails at each start. CopyExtraTimes
// returns an error when it cannot read or write what is left to do, and when ctx ends.
// It runs outside a transaction, since storage follows none, and before any writer
// opens.
func (s *Service) CopyExtraTimes(ctx context.Context) error {
	clocks, err := RetiredClocks(ctx, s.cfg.DB)
	if err != nil {
		return err
	}
	owed := make(map[Key]owedCopy)
	for _, key := range slices.Sorted(maps.Keys(clocks)) {
		c := clocks[key]
		if !c.CopyOwed() {
			continue
		}
		var n int64
		if n, err = s.cfg.TS.CopyUnusedStamps(
			ctx, cesium.ChannelKey(key), cesium.ChannelKey(*c.Extra),
		); err != nil {
			if ctx.Err() != nil {
				return err
			}
			s.cfg.L.Error(
				"failed to copy the times that no channel has a sample at",
				zap.String("channel", c.Path),
				zap.Error(err),
			)
			owed[*c.Extra] = owedCopy{path: c.Path, err: err}
			continue
		}
		s.cfg.L.Info(
			"copied the times that no channel has a sample at",
			zap.String("channel", c.Path),
			zap.Int64("count", n),
		)
		if err = s.retiredClocks.NewUpdate().
			Where(gorp.MatchKeys[Key, *RetiredClock](key)).
			Change(func(_ gorp.Context, c *RetiredClock) *RetiredClock {
				c.Copied = true
				return c
			}).
			Exec(ctx, s.cfg.DB); err != nil {
			return err
		}
	}
	s.mu.Lock()
	s.mu.owedTimes = owed
	s.mu.Unlock()
	return s.reportOwedCopies(ctx, owed)
}

// reportOwedCopies sets the warning status of CopyExtraTimes, which names each copy of
// owed, or deletes it when there is none.
func (s *Service) reportOwedCopies(ctx context.Context, owed map[Key]owedCopy) error {
	copies := make([]string, 0, len(owed))
	for _, key := range slices.Sorted(maps.Keys(owed)) {
		o := owed[key]
		copies = append(
			copies, fmt.Sprintf("`%s`: %s. %s.", o.path, o.err.Error(), o.advice()),
		)
	}
	return s.cfg.DB.WithTx(ctx, func(tx gorp.Tx) error {
		w := s.cfg.Status.NewWriter(tx)
		if len(copies) == 0 {
			return w.Delete(ctx, extraTimesStatusKey)
		}
		return w.Set(ctx, &status.Status[any]{
			Key:     extraTimesStatusKey,
			Variant: status.VariantWarning,
			Message: "Failed to copy the times of old time channels",
			Description: "These times have no sample of another channel, so each old " +
				"time channel gets a new channel for them. The times are still in " +
				"storage. The new channel takes no writes and no deletes until they " +
				"are copied to it. " +
				strings.Join(copies, " "),
			Time: telem.Now(),
		})
	})
}

// CheckOwedTimes returns an Error that wraps validate.ErrValidation for a channel of
// keys that CopyExtraTimes failed to copy times to. A delete of the channel would lose
// those times, and after a write to it no later copy could succeed.
func (s *Service) CheckOwedTimes(keys ...Key) error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, key := range keys {
		if o, ok := s.mu.owedTimes[key]; ok {
			return channel.Error{Key: key, Err: errors.Wrapf(
				validate.ErrValidation,
				"old times of `%s` are not copied to this channel yet. %s",
				o.path,
				o.advice(),
			)}
		}
	}
	return nil
}

// RetiredClocks returns the entry of each index channel that the upgrade from v0.62
// removed or that no longer times its channels, by key. An entry stays while storage
// names the key of the index, while a copy to its extra channel is still to do, and
// while a channel that the index timed has a record.
func RetiredClocks(
	ctx context.Context,
	snap gorp.Snapshot,
) (map[Key]RetiredClock, error) {
	var clocks []RetiredClock
	if err := gorp.BindValues(gorp.NewRetrieve[Key, *RetiredClock](), &clocks).
		Exec(ctx, snap); err != nil {
		return nil, err
	}
	return lo.KeyBy(clocks, func(c RetiredClock) Key { return c.Key }), nil
}

// forgetRetired deletes the entry of each retired clock that no key of stored names and
// none of whose users is in recorded, the keys of the channel table, except one whose
// copy is still to do.
func (s *Service) forgetRetired(
	ctx context.Context,
	stored []cesium.StoredKey,
	recorded Keys,
) error {
	held, records := set.New(storedKeys(stored)...), set.New(recorded...)
	return s.retiredClocks.NewDelete().
		Where(gorp.Match(func(_ gorp.Context, c *RetiredClock) (bool, error) {
			return !c.CopyOwed() && !held.Contains(c.Key) &&
				!slices.ContainsFunc(c.Users, records.Contains), nil
		})).
		Exec(ctx, s.cfg.DB)
}
