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
	"uuid"

	"github.com/samber/lo"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/validate"
)

// KeptData returns each key that has data in ts and no channel record, pending drop, or
// live delete, with the bytes of its data, in key order. It leaves out each clock that
// has no channel by design. No Core may run on db or ts.
func KeptData(
	ctx context.Context,
	db *gorp.DB,
	ts *cesium.DB,
) ([]cesium.StoredKey, error) {
	stored, err := ts.Keys()
	if err != nil {
		return nil, err
	}
	return keptData(ctx, db, stored)
}

// Purge removes from ts the files of each key of keys with no channel record, pending
// drop, or live delete, empty directories included. It returns each key of keys that
// has no files, or whose delete is in progress, and leaves it as it is. It refuses a
// key with a channel record, a key whose data a pending drop holds, a clock that holds
// the stamps of other channels, and a key that another channel of ts names as its
// index, and then removes nothing. It also removes each clock with no channel record
// that the keys it removes leave with no user. No Core may run on db or ts.
func Purge(
	ctx context.Context,
	db *gorp.DB,
	ts *cesium.DB,
	keys []Key,
) (Keys, error) {
	stored, err := ts.Keys()
	if err != nil {
		return nil, err
	}
	removed, empty, err := splitKeys(ctx, db, stored, keys)
	if err != nil {
		return nil, err
	}
	if err = checkIndexes(ctx, ts, stored, removed); err != nil {
		return nil, err
	}
	if err = deleteKeys(ctx, db, ts, removed); err != nil {
		return nil, err
	}
	return empty, nil
}

// splitKeys returns the keys of keys that unaccounted lists, and the keys of keys that
// have no files or whose delete is in progress. It refuses a key with a channel record,
// a clock with no channel, and a key whose data a pending drop holds.
func splitKeys(
	ctx context.Context,
	db *gorp.DB,
	stored []cesium.StoredKey,
	keys []Key,
) (removed, empty Keys, err error) {
	listed, err := unaccounted(ctx, db, stored)
	if err != nil {
		return nil, nil, err
	}
	removable := set.New(lo.Map(listed, func(k cesium.StoredKey, _ int) Key {
		return Key(k.Key)
	})...)
	// A delete that a crash or a failed removal cut short has no data left to purge.
	held := set.New(lo.FilterMap(stored, func(k cesium.StoredKey, _ int) (Key, bool) {
		return Key(k.Key), !k.Deleted
	})...)
	clocks := set.New(lo.FilterMap(stored, func(k cesium.StoredKey, _ int) (Key, bool) {
		return Key(k.Key), k.Clock
	})...)
	for _, k := range keys {
		if removable.Contains(k) {
			removed = append(removed, k)
			continue
		}
		if clocks.Contains(k) {
			return nil, nil, errors.Wrapf(
				validate.ErrValidation,
				"%d is a clock that holds the stamps of other channels, not a channel",
				k,
			)
		}
		recorded, err := gorp.NewRetrieve[Key, *Channel]().
			Where(gorp.MatchKeys[Key, *Channel](k)).
			SkipMissingKeys().
			Exists(ctx, db)
		if err != nil {
			return nil, nil, err
		}
		if recorded {
			return nil, nil, errors.Wrapf(
				validate.ErrValidation,
				"channel %d has a channel record. To remove its data, delete the "+
					"channel",
				k,
			)
		}
		// Data with no record that unaccounted does not list belongs to a pending drop.
		if held.Contains(k) {
			return nil, nil, errors.Wrapf(
				validate.ErrValidation,
				"channel %d has a delete in progress. Start the Core to finish it",
				k,
			)
		}
		empty = append(empty, k)
	}
	return removed, empty, nil
}

// checkIndexes refuses a purge of removed when it holds the index of another stored
// channel, which keeps its data.
func checkIndexes(
	ctx context.Context,
	ts *cesium.DB,
	stored []cesium.StoredKey,
	removed Keys,
) error {
	purged := set.New(removed...)
	for _, k := range stored {
		if k.Deleted || purged.Contains(Key(k.Key)) {
			continue
		}
		ch, err := ts.RetrieveChannel(ctx, k.Key)
		// A directory that an older Core wrote for a virtual channel holds no channel,
		// and storage reads no channel from a directory that it skipped.
		if errors.Is(err, cesium.ErrChannelNotFound) ||
			errors.Is(err, cesium.ErrMetaInvalid) {
			continue
		}
		if err != nil {
			return err
		}
		if !ch.IsIndex && purged.Contains(Key(ch.Index)) {
			return errors.Wrapf(
				validate.ErrValidation,
				"channel %d is the index of channel %d, which keeps its data. Purge "+
					"both channels together",
				ch.Index,
				k.Key,
			)
		}
	}
	return nil
}

// keptData returns each key of stored that holds data with no channel record in db and
// no pending drop. It leaves out a key with no bytes, such as the empty directory that
// a crash during a delete can leave.
func keptData(
	ctx context.Context,
	db *gorp.DB,
	stored []cesium.StoredKey,
) ([]cesium.StoredKey, error) {
	keys, err := unaccounted(ctx, db, stored)
	if err != nil {
		return nil, err
	}
	return lo.Filter(
		keys,
		func(k cesium.StoredKey, _ int) bool { return k.Size > 0 },
	), nil
}

// unaccounted returns each key of stored with no channel record in db, no pending drop,
// and no live delete, except the clocks, which have no channel by design.
func unaccounted(
	ctx context.Context,
	db *gorp.DB,
	stored []cesium.StoredKey,
) ([]cesium.StoredKey, error) {
	keys := lo.Map(stored, func(k cesium.StoredKey, _ int) Key { return Key(k.Key) })
	var records []Channel
	if err := gorp.BindValues(gorp.NewRetrieve[Key, *Channel]().
		Where(gorp.MatchKeys[Key, *Channel](keys...)).
		SkipMissingKeys(), &records).
		Exec(ctx, db); err != nil {
		return nil, err
	}
	var pending []PendingDrop
	if err := gorp.BindValues(gorp.NewRetrieve[uuid.UUID, *PendingDrop](), &pending).
		Exec(ctx, db); err != nil {
		return nil, err
	}
	accounted := set.New(KeysFromChannels(records)...)
	for _, d := range pending {
		accounted.Add(d.Keys...)
	}
	return lo.Filter(stored, func(k cesium.StoredKey, _ int) bool {
		return !k.Deleted && !k.Clock && !accounted.Contains(Key(k.Key))
	}), nil
}
