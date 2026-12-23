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
	"maps"
	"slices"
	"uuid"

	"github.com/samber/lo"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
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
		// hold holds each channel with samples, and clocks each one whose samples time
		// another channel.
		hold, clocks = make(set.Set[Key], len(stored)), make(set.Set[Key])
		// times holds each index that times a channel, and live each one that times a
		// channel with samples.
		times, live = make(set.Set[Key]), make(set.Set[Key])
	)
	for _, s := range stored {
		if s.Deleted {
			continue
		}
		if s.Size > 0 {
			hold.Add(Key(s.Key))
		}
		if len(s.Users) > 0 {
			clocks.Add(Key(s.Key))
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
		case clocks.Contains(key):
			return false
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
// kept maps an index of keys to the channel, in the same folder, that takes its name.
// When no channel can have the path of the index any more, that channel takes the first
// free name after it: the name with _2, _3, and so on.
func (w Writer) RetireIndexes(
	ctx context.Context,
	keys Keys,
	kept map[Key]Key,
) error {
	if len(keys) == 0 {
		return nil
	}
	facts, err := IndexFacts(ctx, w.tx)
	if err != nil {
		return err
	}
	var (
		retired = set.New(keys...)
		timed   Keys
	)
	for key, f := range facts {
		if !f.IsIndex && retired.Contains(f.Index) {
			timed = append(timed, key)
		}
	}
	var channels []Channel
	if err = gorp.BindValues(w.svc.table.NewRetrieve().
		Where(gorp.MatchKeys[Key, *Channel](keys...)), &channels).
		Exec(ctx, w.tx); err != nil {
		return err
	}
	paths, err := Paths(ctx, w.tx, channels)
	if err != nil {
		return err
	}
	texts := PathTexts(paths)
	clocks := lo.Map(channels, func(c Channel, i int) *RetiredClock {
		return &RetiredClock{Key: c.Key(), Path: texts[i]}
	})
	if err = w.svc.retiredClocks.NewCreate().
		Entries(&clocks).
		Exec(ctx, w.tx); err != nil {
		return err
	}
	if err = ClearIndexFacts(ctx, w.tx, timed); err != nil {
		return err
	}
	if err = w.svc.table.NewDelete().
		Where(gorp.MatchKeys[Key, *Channel](keys...)).
		Exec(ctx, w.tx); err != nil {
		return err
	}
	if err = w.takeNames(ctx, channels, kept); err != nil {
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

// ExtraName returns the name that CreateExtra gives the channel for the index with key:
// the name of the index with _extra, or the first free name after that in its folder.
func (w Writer) ExtraName(ctx context.Context, key Key) (string, error) {
	index, err := w.index(ctx, key)
	if err != nil {
		return "", err
	}
	return w.extraName(ctx, index)
}

func (w Writer) extraName(ctx context.Context, index Channel) (string, error) {
	name := index.Name + "_extra"
	if held, err := w.nameHeld(ctx, name, index.Group); err != nil || !held {
		return name, err
	}
	return w.freeName(ctx, name, index.Group)
}

// CreateExtra creates a timestamp channel for the stamps of the index with key that
// time
// no other channel, and returns it. The channel sits in the folder of the index, under
// ExtraName, and has storage when the index has. The channel limit does not apply,
// since
// the channel takes the place of an index that RetireIndexes removes in the same
// transaction.
func (w Writer) CreateExtra(ctx context.Context, key Key) (Channel, error) {
	index, err := w.index(ctx, key)
	if err != nil {
		return Channel{}, err
	}
	name, err := w.extraName(ctx, index)
	if err != nil {
		return Channel{}, err
	}
	created := []Channel{{
		Name:        name,
		Group:       index.Group,
		Description: index.Description,
		DataType:    telem.TimestampT,
		Virtual:     index.Virtual,
	}}
	if err = w.create(ctx, &created, createOptions{replacesCounted: true}); err != nil {
		return Channel{}, err
	}
	return created[0], nil
}

// CopyExtra copies the stamps of the index with key that time no sample of another
// channel to extra, a channel of CreateExtra in the same transaction, and returns their
// number.
//
// Storage does not follow the transaction, so a PendingDrop holds the copy until the
// commit: after a crash or an error, the next start drops it. No writer of the index or
// of a channel that it times can run meanwhile.
func (w Writer) CopyExtra(ctx context.Context, key, extra Key) (int64, error) {
	pending := PendingDrop{Key: uuid.New(), Keys: Keys{extra}}
	if err := w.svc.pendingDrops.NewCreate().
		Entry(&pending).
		Exec(ctx, w.svc.db); err != nil {
		return 0, err
	}
	n, err := w.svc.cfg.TS.CopyUnusedStamps(
		ctx,
		cesium.ChannelKey(key),
		cesium.ChannelKey(extra),
	)
	if err != nil {
		return 0, err
	}
	return n, w.svc.pendingDrops.NewDelete().
		Where(gorp.MatchKeys[uuid.UUID, *PendingDrop](pending.Key)).
		Exec(ctx, w.tx)
}

// index returns the channel with key.
func (w Writer) index(ctx context.Context, key Key) (Channel, error) {
	var ch Channel
	err := w.svc.NewRetrieve().Where(MatchKeys(key)).Entry(&ch).Exec(ctx, w.tx)
	return ch, err
}

// takeNames gives each channel that kept maps one of retired to the name of the retired
// one, or the first free name after it when no channel can have that path.
func (w Writer) takeNames(
	ctx context.Context,
	retired []Channel,
	kept map[Key]Key,
) error {
	if len(kept) == 0 {
		return nil
	}
	names := make(map[Key]string, len(kept))
	for _, c := range retired {
		to, ok := kept[c.Key()]
		if !ok {
			continue
		}
		name := c.Name
		if checkPath(c.Group, name) != nil {
			var err error
			if name, err = w.freeName(ctx, name, c.Group); err != nil {
				return err
			}
		}
		names[to] = name
	}
	return w.svc.table.NewUpdate().
		Where(gorp.MatchKeys[Key, *Channel](slices.Collect(maps.Keys(names))...)).
		Change(func(_ gorp.Context, c *Channel) *Channel {
			c.Name = names[c.Key()]
			return c
		}).
		Exec(ctx, w.tx)
}

// RetiredClocks returns each index channel that RetireIndexes removed and whose samples
// storage can still hold, by key.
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

// forgetRetired deletes the entry of each retired clock that no key of stored names.
func (s *Service) forgetRetired(ctx context.Context, stored []cesium.StoredKey) error {
	held := make(set.Set[Key], len(stored))
	for _, k := range stored {
		held.Add(Key(k.Key))
	}
	return s.retiredClocks.NewDelete().
		Where(gorp.Match(func(_ gorp.Context, c *RetiredClock) (bool, error) {
			return !held.Contains(c.Key), nil
		})).
		Exec(ctx, s.db)
}
