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
	"slices"
	"strconv"
	"strings"
	"uuid"

	"github.com/samber/lo"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/stringer"
	"github.com/synnaxlabs/x/telem"
	"go.uber.org/zap"
)

// keptDataStatusKey is the key of the status that names data with no channel record.
const keptDataStatusKey = "channel_kept_data"

// dropStatusPrefix starts the key of the status of a pending drop whose storage delete
// failed. The key of the drop ends it, so a retry updates the status in place.
const dropStatusPrefix = "channel_drop_failed/"

// deleteStorage deletes the storage of the channels of d, whose records a committed
// delete removed, then clears d and its status. A failed delete logs its error, raises
// an error status that names the keys of d, and keeps d for the next start. It commits,
// so it never runs in a commit hook.
func (s *Service) deleteStorage(ctx context.Context, d PendingDrop) {
	statusKey := dropStatusPrefix + d.Key.String()
	if err := deleteKeys(ctx, s.cfg.DB, s.cfg.TS, d.Keys); err != nil {
		s.cfg.L.Error(
			"failed to delete the storage of deleted channels",
			zap.Error(err),
		)
		keys := lo.Map(d.Keys, func(k Key, _ int) string {
			return strconv.FormatUint(uint64(k), 10)
		})
		s.setStatus(ctx, status.Status[any]{
			Key:     statusKey,
			Variant: status.VariantError,
			Message: "Failed to delete the data of deleted channels",
			Description: fmt.Sprintf(
				"Storage did not delete the data of channels %s. The Core tries again "+
					"at its next start. %s",
				strings.Join(keys, ", "),
				stringer.Sentence(err.Error()),
			),
			Time: telem.Now(),
		})
		return
	}
	if err := s.cfg.DB.WithTx(ctx, func(tx gorp.Tx) error {
		if err := s.pendingDrops.NewDelete().
			Where(gorp.MatchKeys[uuid.UUID, *PendingDrop](d.Key)).
			Exec(ctx, tx); err != nil {
			return err
		}
		return s.cfg.Status.NewWriter(tx).Delete(ctx, statusKey)
	}); err != nil {
		s.cfg.L.Error("failed to clear a pending drop", zap.Error(err))
	}
}

// DataTypes returns the data types of the stored samples of the channel key in tr,
// with no repeats. It returns no types for a channel with no stored samples in tr.
func (s *Service) DataTypes(
	ctx context.Context,
	key Key,
	tr telem.TimeRange,
) ([]telem.DataType, error) {
	return s.cfg.TS.Types(ctx, cesium.ChannelKey(key), tr)
}

// StoredUnits returns the key in Channel.Units of each unit of the stored samples of
// the channel key in tr, with no repeats. It returns none for a channel with no stored
// samples in tr.
func (s *Service) StoredUnits(
	ctx context.Context,
	key Key,
	tr telem.TimeRange,
) ([]UnitKey, error) {
	ranges, err := s.cfg.TS.Units(ctx, cesium.ChannelKey(key), tr)
	if err != nil {
		return nil, err
	}
	var units []UnitKey
	for _, r := range ranges {
		if u := UnitKey(r.Unit); !slices.Contains(units, u) {
			units = append(units, u)
		}
	}
	return units, nil
}

// TimesWithData returns the parts of tr that storage holds samples of the channel key
// for, in time order, with none that overlap or touch. The end of a domain, such as
// when a device goes offline, ends a time range. It returns no time ranges for a
// channel with no stored samples in tr.
func (s *Service) TimesWithData(
	ctx context.Context,
	key Key,
	tr telem.TimeRange,
) ([]telem.TimeRange, error) {
	return s.cfg.TS.TimesWithData(ctx, cesium.ChannelKey(key), tr)
}

// End returns the time after the last stored sample of the channel key, or zero for a
// channel with none. Storage reports samples from before it that it gets later as a
// change of the history of the channel, and others not.
func (s *Service) End(key Key) telem.TimeStamp {
	return s.cfg.TS.End(cesium.ChannelKey(key))
}

// deleteKeys deletes keys from ts in one call, with each clock that they leave with no
// user and that nothing else holds. It deletes nothing when the lookup of the clocks or
// of what holds them fails.
func deleteKeys(ctx context.Context, db *gorp.DB, ts *cesium.DB, keys Keys) error {
	clocks, err := ts.Clocks(ctx, keys.Uint32(), telem.TimeRange{})
	if err != nil {
		return err
	}
	if clocks, err = unheld(ctx, db, clocks); err != nil {
		return err
	}
	return ts.Delete(slices.Concat(keys.Uint32(), clocks))
}

// unheld returns the clocks of clocks that no channel record in db holds, also when
// storage has no channel for it, and that are no retired clock whose stamps
// CopyExtraTimes still has to copy.
func unheld(
	ctx context.Context,
	db *gorp.DB,
	clocks []cesium.ChannelKey,
) ([]cesium.ChannelKey, error) {
	recorded, err := recordedKeys(ctx, db, KeysFromUint32(clocks))
	if err != nil || len(clocks) == 0 {
		return nil, err
	}
	var retired []RetiredClock
	if err := gorp.BindValues(gorp.NewRetrieve[Key, *RetiredClock]().
		Where(gorp.MatchKeys[Key, *RetiredClock](KeysFromUint32(clocks)...)).
		SkipMissingKeys(), &retired).
		Exec(ctx, db); err != nil {
		return nil, err
	}
	for _, c := range retired {
		if c.CopyOwed() {
			recorded.Add(c.Key)
		}
	}
	return lo.Reject(clocks, func(c cesium.ChannelKey, _ int) bool {
		return recorded.Contains(Key(c))
	}), nil
}

// recordedKeys returns the keys of keys that have a channel record in db. It decodes no
// record, so it also reads the table of a store that no Core of this version opened.
func recordedKeys(ctx context.Context, db *gorp.DB, keys Keys) (set.Set[Key], error) {
	recorded := make(set.Set[Key], len(keys))
	for _, k := range keys {
		ok, err := gorp.NewRetrieve[Key, *Channel]().
			Where(gorp.MatchKeys[Key, *Channel](k)).
			Exists(ctx, db)
		if err != nil {
			return nil, err
		}
		if ok {
			recorded.Add(k)
		}
	}
	return recorded, nil
}

// syncRecordedClocks calls setRecordedClocks for the table of s. recordedMu orders the
// calls, so the last read of the table wins. A failed read logs its error and leaves
// the set as it was.
func (s *Service) syncRecordedClocks(ctx context.Context) {
	s.recordedMu.Lock()
	defer s.recordedMu.Unlock()
	if err := setRecordedClocks(ctx, s.cfg.DB, s.cfg.TS); err != nil {
		s.cfg.L.Error("failed to read the time channels for storage", zap.Error(err))
	}
}

// setRecordedClocks gives ts the key of each stored channel in the table of db whose
// samples can be the stamps of other channels, so no writer adds the stamps of its data
// to one, and no delete of data takes samples of one. A failed read leaves the set of
// ts as it was.
func setRecordedClocks(ctx context.Context, db *gorp.DB, ts *cesium.DB) error {
	retired, err := RetiredClocks(ctx, db)
	if err != nil {
		return err
	}
	var channels []Channel
	if err = gorp.BindValues(gorp.NewRetrieve[Key, *Channel](), &channels).
		Exec(ctx, db); err != nil {
		return err
	}
	var recorded []cesium.ChannelKey
	for _, c := range channels {
		// A channel that timed others keeps their stamps when its data type changes.
		if _, timed := retired[c.Key()]; recordsClock(c) || timed && isStored(c) {
			recorded = append(recorded, cesium.ChannelKey(c.Key()))
		}
	}
	ts.SetRecordedClocks(recorded)
	return nil
}

// isStored reports whether storage holds c.
func isStored(c Channel) bool { return !c.Virtual && !c.Key().Free() }

// recordsClock reports whether c is a channel of timestamps that storage holds.
func recordsClock(c Channel) bool {
	return c.DataType == telem.TimestampT && isStored(c)
}

// checkStorage drops the storage of each pending drop left, then raises the key
// counters above each key that storage holds and each key in recorded, the keys of the
// channel table, so no new channel or clock takes one. It raises a warning status that
// names the data with no channel record, or clears it. It runs before any writer opens
// or create runs.
func (s *Service) checkStorage(ctx context.Context, recorded Keys) error {
	var pending []PendingDrop
	if err := gorp.BindValues(s.pendingDrops.NewRetrieve(), &pending).
		Exec(ctx, s.cfg.DB); err != nil {
		return err
	}
	for _, d := range pending {
		s.deleteStorage(ctx, d)
	}
	stored, err := s.cfg.TS.Keys()
	if err != nil {
		return err
	}
	if err = s.forgetRetired(ctx, stored, recorded); err != nil {
		return err
	}
	keys := slices.Grow(recorded, len(stored))
	for _, k := range stored {
		keys = append(keys, Key(k.Key))
	}
	if err = s.cfg.Channel.Reserve(ctx, keys); err != nil {
		return err
	}
	// A failed delete raises its own status and keeps its pending drop for the next
	// start, so the warning leaves its keys out.
	kept, err := keptData(ctx, s.cfg.DB, stored)
	if err != nil {
		return err
	}
	return s.cfg.DB.WithTx(ctx, func(tx gorp.Tx) error {
		w := s.cfg.Status.NewWriter(tx)
		if len(kept) == 0 {
			return w.Delete(ctx, keptDataStatusKey)
		}
		return w.Set(ctx, &status.Status[any]{
			Key:         keptDataStatusKey,
			Variant:     status.VariantWarning,
			Message:     "Found data with no channel",
			Description: keptDataDescription(kept),
			Time:        telem.Now(),
		})
	})
}

// keptDataDescription names each key of kept with its bytes, and says how to keep or
// remove the data.
func keptDataDescription(kept []cesium.StoredKey) string {
	named := lo.Map(kept, func(k cesium.StoredKey, _ int) string {
		return fmt.Sprintf("%d (%d bytes)", k.Key, k.Size)
	})
	keys := lo.Map(kept, func(k cesium.StoredKey, _ int) string {
		return strconv.FormatUint(uint64(k.Key), 10)
	})
	return fmt.Sprintf(
		"Storage holds data for channels %s, but no channel record names them. "+
			"To keep the data, restore the channel records from a backup. To remove "+
			"it, stop the Core and run synnax purge %s.",
		strings.Join(named, ", "),
		strings.Join(keys, " "),
	)
}

// setStatus sets st, and logs a failure to set it.
func (s *Service) setStatus(ctx context.Context, st status.Status[any]) {
	if err := s.cfg.DB.WithTx(ctx, func(tx gorp.Tx) error {
		return s.cfg.Status.NewWriter(tx).Set(ctx, &st)
	}); err != nil {
		s.cfg.L.Error("failed to set a channel storage status", zap.Error(err))
	}
}
