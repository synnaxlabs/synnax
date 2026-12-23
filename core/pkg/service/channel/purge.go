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
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/validate"
)

// KeptData returns each key that has data in ts and no channel record, pending drop, or
// live delete, with the bytes of its data, in key order. It leaves out each clock that
// times a channel with a record or a pending drop. No Core may run on db or ts.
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
// the stamps of a channel with a record or a pending drop, and a clock of another key
// of ts that keeps its data, and then removes nothing. It also removes each clock with
// no channel record that the keys it removes leave with no user. No Core may run on db
// or ts.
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
	if err = checkClocks(stored, removed); err != nil {
		return nil, err
	}
	// A purge runs with no channel service, so it gives storage the recorded indexes
	// that the delete must not end as clocks.
	if err = setRecordedClocks(ctx, db, ts); err != nil {
		return nil, err
	}
	if err = deleteKeys(ctx, db, ts, removed); err != nil {
		return nil, err
	}
	return empty, nil
}

// splitKeys returns the keys of keys that unaccounted lists, and the keys of keys that
// have no files or whose delete is in progress. It refuses a key with a channel record,
// a clock that unaccounted leaves out, and a key whose data a pending drop holds.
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
	pending, err := pendingKeys(ctx, db)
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
		return Key(k.Key), len(k.Users) > 0
	})...)
	for _, k := range keys {
		if removable.Contains(k) {
			removed = append(removed, k)
			continue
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
		if pending.Contains(k) && held.Contains(k) {
			return nil, nil, errors.Wrapf(
				validate.ErrValidation,
				"channel %d has a delete in progress. Start the Core to finish it",
				k,
			)
		}
		if clocks.Contains(k) {
			return nil, nil, errors.Wrapf(
				validate.ErrValidation,
				"%d is a clock that holds the stamps of other channels, not a channel",
				k,
			)
		}
		empty = append(empty, k)
	}
	return removed, empty, nil
}

// checkClocks refuses a purge of removed when it holds the clock of another stored key,
// which keeps its data.
func checkClocks(stored []cesium.StoredKey, removed Keys) error {
	purged := set.New(removed...)
	held := set.New(lo.FilterMap(stored, func(k cesium.StoredKey, _ int) (Key, bool) {
		return Key(k.Key), !k.Deleted
	})...)
	for _, k := range stored {
		if !purged.Contains(Key(k.Key)) {
			continue
		}
		for _, user := range k.Users {
			if held.Contains(Key(user)) && !purged.Contains(Key(user)) {
				return errors.Wrapf(
					validate.ErrValidation,
					"channel %d is the index of channel %d, which keeps its data. "+
						"Purge both channels together",
					k.Key,
					user,
				)
			}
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

// unaccounted returns each key of stored with no channel record in db, no entry as a
// retired clock, no pending drop, and no live delete. It leaves out a clock with a user
// that has a record or a pending drop, since that clock holds the stamps of a channel
// that the Core keeps.
func unaccounted(
	ctx context.Context,
	db *gorp.DB,
	stored []cesium.StoredKey,
) ([]cesium.StoredKey, error) {
	keys := storedKeys(stored)
	var records []Channel
	if err := gorp.BindValues(gorp.NewRetrieve[Key, *Channel]().
		Where(gorp.MatchKeys[Key, *Channel](keys...)).
		SkipMissingKeys(), &records).
		Exec(ctx, db); err != nil {
		return nil, err
	}
	accounted, err := pendingKeys(ctx, db)
	if err != nil {
		return nil, err
	}
	accounted.Add(KeysFromChannels(records)...)
	retired, err := RetiredClocks(ctx, db)
	if err != nil {
		return nil, err
	}
	accounted.Add(slices.Collect(maps.Keys(retired))...)
	return lo.Filter(stored, func(k cesium.StoredKey, _ int) bool {
		return !k.Deleted && !accounted.Contains(Key(k.Key)) &&
			!slices.ContainsFunc(k.Users, func(u cesium.ChannelKey) bool {
				return accounted.Contains(Key(u))
			})
	}), nil
}

func storedKeys(stored []cesium.StoredKey) Keys {
	return lo.Map(stored, func(k cesium.StoredKey, _ int) Key { return Key(k.Key) })
}

// pendingKeys returns the keys of each pending drop in db.
func pendingKeys(ctx context.Context, db *gorp.DB) (set.Set[Key], error) {
	var pending []PendingDrop
	if err := gorp.BindValues(gorp.NewRetrieve[uuid.UUID, *PendingDrop](), &pending).
		Exec(ctx, db); err != nil {
		return nil, err
	}
	keys := set.New[Key]()
	for _, d := range pending {
		keys.Add(d.Keys...)
	}
	return keys, nil
}
