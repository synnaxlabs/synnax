// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package cesium

import (
	"context"
	"os"
	"path"
	"slices"
	"strings"

	"github.com/samber/lo"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
)

// intend logs a delete intent for each of keys, or clears it when cleared is true, in
// one log entry, and returns once the entry is durable.
func (e *engine) intend(keys []ChannelKey, cleared bool) error {
	if len(keys) == 0 {
		return nil
	}
	var entry log.Entry
	for _, k := range keys {
		entry.Add(&log.Intent{Key: k, Cleared: cleared})
	}
	_, err := e.log.Append(&entry).Wait()
	return err
}

// dropLog drops keys on the pointer log layout, as Drop does: one durable Drop record
// per key, then, once the log covers it, the removal of its files and its metadata. It
// keeps a clock that a key outside keys uses, and logs the Drop of each clock after the
// Drops of the keys it times. The caller holds db.mu.
func (db *DB) dropLog(ctx context.Context, keys []ChannelKey) error {
	dropped, err := db.dropOrder(lo.Uniq(keys))
	if err != nil {
		return err
	}
	if len(dropped) == 0 {
		return nil
	}
	// The Drop of each key checks the part records that name it as their clock.
	for _, k := range dropped {
		if _, err := db.engine.withPreloads(
			nil,
			[]ChannelKey{k},
			telem.TimeStampMin,
			telem.TimeStampMax,
			true,
			func(pre []state.Preload) error { return db.engine.state.BeginDrop(k, pre...) },
		); err != nil {
			return err
		}
	}
	var entry log.Entry
	for _, k := range dropped {
		entry.Add(&log.Drop{Key: k})
	}
	sequence, err := db.engine.log.Append(&entry).Wait()
	if err != nil {
		return err
	}
	// Once Settle returns, the state has pushed the Deads of the Drop into cover.
	err = db.engine.state.Settle()
	for _, k := range dropped {
		delete(db.mu.channels, k)
		delete(db.mu.hiddenChannels, k)
	}
	if waitErr := db.engine.waitCovered(ctx, sequence); waitErr != nil {
		return errors.Join(err, waitErr)
	}
	for _, k := range dropped {
		err = errors.Join(err, db.removeLogDir(ctx, k))
	}
	return err
}

// dropOrder returns the keys of keys that the DB holds, in the order that their Drops
// log: each key that is no clock, then each clock that no key outside keys uses. The
// caller holds db.mu.
func (db *DB) dropOrder(keys []ChannelKey) ([]ChannelKey, error) {
	dropping := set.New(keys...)
	var dropped, clocks []ChannelKey
	for _, k := range keys {
		ch, live := db.mu.channels[k]
		if !live {
			ch, live = db.mu.hiddenChannels[k]
		}
		if !live && db.engine.state.Channel(k) == nil {
			continue
		}
		timed, err := db.engine.state.Timed(k)
		if err != nil {
			return nil, err
		}
		// The preload holds the live part records of k, and those on k as a clock.
		own, err := db.engine.preload(k, telem.TimeStampMin, telem.TimeStampMax, true)
		if err != nil {
			return nil, err
		}
		clocked := func(seg state.Segment) bool { return seg.Clock == k }
		if !ch.IsIndex && !timed.Contains(k) &&
			!slices.ContainsFunc(own.Segments, clocked) {
			dropped = append(dropped, k)
			continue
		}
		timed.Remove(k)
		usedOutside := !timed.IsSubsetOf(dropping) ||
			slices.ContainsFunc(own.Users, func(u state.User) bool {
				return !dropping.Contains(u.Key)
			})
		if !db.indexUsedOutside(k, dropping) && !usedOutside {
			clocks = append(clocks, k)
		}
	}
	return append(dropped, clocks...), nil
}

// removeLogDir removes the files of a dropped key but its segment files, which the
// engine unlinks, and then the directory once no segment file is left in it. It waits
// for the unlinks of the key in flight, or returns the error of ctx. A segment that a
// read may still use keeps its file, and a later Sweep removes the directory that it or
// ctx leaves.
func (db *DB) removeLogDir(ctx context.Context, key ChannelKey) error {
	if err := db.engine.waitUnlinks(ctx, func() bool {
		return db.engine.cover.unlinking[key] > 0
	}); err != nil {
		return err
	}
	dir := keyToDirName(key)
	infos, err := db.fs.List(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	kept := false
	for _, info := range infos {
		if strings.HasSuffix(info.Name(), ".seg") {
			kept = true
			continue
		}
		if err = db.fs.Remove(path.Join(dir, info.Name())); err != nil {
			return err
		}
	}
	if kept {
		return db.fs.SyncDir(dir)
	}
	if err = db.fs.Remove(dir); err != nil {
		return err
	}
	return db.fs.SyncDir("")
}

// indexUsedOutside reports whether a channel outside dropping, open or kept, uses
// index. The caller holds db.mu.
func (db *DB) indexUsedOutside(index ChannelKey, dropping set.Set[ChannelKey]) bool {
	for _, chs := range []map[ChannelKey]Channel{db.mu.channels, db.mu.hiddenChannels} {
		for k, ch := range chs {
			if !ch.IsIndex && ch.Index == index && !dropping.Contains(k) {
				return true
			}
		}
	}
	return false
}

// decideLog decides the fate of each key of the pointer log layout against records, as
// decide does on the old layout, and returns the keys it keeps. It removes the
// directory of each torn key outside records. The caller holds db.mu.
func (db *DB) decideLog(
	ctx context.Context,
	records set.Set[ChannelKey],
) (set.Set[ChannelKey], error) {
	if err := db.removeTorn(ctx, records); err != nil {
		return nil, err
	}
	snapshot, err := db.engine.state.Snapshot()
	if err != nil {
		return nil, err
	}
	intents := set.New(snapshot.Intents...)
	if err = db.clearIntents(intents, records); err != nil {
		return nil, err
	}
	sizes, parted := storedSizes(snapshot)
	keys := set.New[ChannelKey]()
	for k := range db.mu.channels {
		keys.Add(k)
	}
	for k := range sizes {
		keys.Add(k)
	}
	kept := set.New[ChannelKey]()
	var drop []ChannelKey
	for k := range keys {
		if records.Contains(k) {
			continue
		}
		if !intents.Contains(k) {
			size, err := db.storedSize(k, sizes, parted)
			if err != nil {
				return nil, err
			}
			if size > 0 {
				kept.Add(k)
				continue
			}
		}
		drop = append(drop, k)
	}
	hidden := db.usedLogIndexes(records, kept)
	drop = slices.DeleteFunc(drop, hidden.Contains)
	hidden.Add(kept.Slice()...)
	for k := range hidden {
		if ch, ok := db.mu.channels[k]; ok {
			db.mu.hiddenChannels[k] = ch
			delete(db.mu.channels, k)
		}
	}
	slices.Sort(drop)
	if err = db.engine.intend(drop, false); err != nil {
		return nil, err
	}
	return kept, db.dropLog(ctx, drop)
}

// clearIntents clears the intent of each key in both intents and records. The caller
// holds db.mu.
func (db *DB) clearIntents(intents, records set.Set[ChannelKey]) error {
	var cleared []ChannelKey
	for k := range intents {
		if records.Contains(k) {
			cleared = append(cleared, k)
		}
	}
	slices.Sort(cleared)
	return db.engine.intend(cleared, true)
}

// removeTorn removes the directory of each torn key outside records, or returns the
// error of ctx. The caller holds db.mu.
func (db *DB) removeTorn(ctx context.Context, records set.Set[ChannelKey]) error {
	for k := range db.mu.torn {
		if records.Contains(k) {
			continue
		}
		if err := db.removeLogDir(ctx, k); err != nil {
			return err
		}
		db.mu.torn.Remove(k)
	}
	return nil
}

// usedLogIndexes returns the indexes outside records that a channel in records or in
// kept uses. The caller holds db.mu.
func (db *DB) usedLogIndexes(records, kept set.Set[ChannelKey]) set.Set[ChannelKey] {
	used := set.New[ChannelKey]()
	for k, ch := range db.mu.channels {
		if ch.IsIndex || ch.Index == 0 || records.Contains(ch.Index) {
			continue
		}
		if records.Contains(k) || kept.Contains(k) {
			used.Add(ch.Index)
		}
	}
	return used
}

// storedSizes returns the committed bytes of each key that the state holds in segments
// that no part holds, and the keys that parts hold records of.
func storedSizes(s *state.Snapshot) (map[ChannelKey]telem.Size, set.Set[ChannelKey]) {
	sizes := make(map[ChannelKey]telem.Size, len(s.Channels))
	parted := set.New[ChannelKey]()
	for _, ch := range s.Channels {
		var size telem.Size
		for _, seg := range ch.Segments {
			if seg.Part != 0 {
				continue
			}
			for _, ptr := range seg.Pointers {
				size += telem.Size(ptr.Length)
			}
		}
		sizes[ch.Key] = size
		if ch.Parts != nil {
			parted.Add(ch.Key)
		}
	}
	return sizes, parted
}

// storedSize returns the committed bytes of key in sizes, and of its live part records
// when parted holds key. sizes and parted are what storedSizes returns.
func (db *DB) storedSize(
	key ChannelKey,
	sizes map[ChannelKey]telem.Size,
	parted set.Set[ChannelKey],
) (telem.Size, error) {
	size := sizes[key]
	if !parted.Contains(key) {
		return size, nil
	}
	pre, err := db.engine.records(key, telem.TimeStampMin, telem.TimeStampMax)
	for _, seg := range pre.Segments {
		for _, ptr := range seg.Pointers {
			size += telem.Size(ptr.Length)
		}
	}
	return size, err
}

// keptLogChannels returns the channels of kept that are still hidden, in rising order
// of key. The caller holds db.mu.
func (db *DB) keptLogChannels(kept set.Set[ChannelKey]) ([]KeptChannel, error) {
	snapshot, err := db.engine.state.Snapshot()
	if err != nil {
		return nil, err
	}
	sizes, parted := storedSizes(snapshot)
	out := make([]KeptChannel, 0, len(kept))
	for k := range kept {
		ch, ok := db.mu.hiddenChannels[k]
		if !ok {
			if _, stored := sizes[k]; !stored {
				continue
			}
		}
		index := ch.Index
		if ch.IsIndex {
			index = 0
		}
		size, err := db.storedSize(k, sizes, parted)
		if err != nil {
			return nil, err
		}
		out = append(out, KeptChannel{Key: k, Index: index, Size: size})
	}
	slices.SortFunc(out, func(a, b KeptChannel) int { return int(a.Key) - int(b.Key) })
	return out, nil
}

// highestLogKey returns the highest key that the pointer log layout holds: open, kept,
// stored, or with an intent. The caller holds db.mu.
func (db *DB) highestLogKey() (ChannelKey, error) {
	snapshot, err := db.engine.state.Snapshot()
	if err != nil {
		return 0, err
	}
	var highest ChannelKey
	for k := range db.mu.channels {
		highest = max(highest, k)
	}
	for k := range db.mu.hiddenChannels {
		highest = max(highest, k)
	}
	for _, ch := range snapshot.Channels {
		highest = max(highest, ch.Key)
	}
	for _, k := range snapshot.Intents {
		highest = max(highest, k)
	}
	return highest, nil
}
