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
	"strconv"
	"strings"
	"uuid"

	"github.com/samber/lo"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/set"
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
// an error status that names the keys of d, keeps d for the next start, and returns
// false. It commits, so it never runs in a commit hook.
func (s *Service) deleteStorage(ctx context.Context, d PendingDrop) bool {
	statusKey := dropStatusPrefix + d.Key.String()
	if err := s.cfg.TS.Delete(Keys(d.Keys).Uint32()); err != nil {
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
				err.Error(),
			),
			Time: telem.Now(),
		})
		return false
	}
	if err := s.db.WithTx(ctx, func(tx gorp.Tx) error {
		if err := s.pendingDrops.NewDelete().
			Where(gorp.MatchKeys[uuid.UUID, PendingDrop](d.Key)).
			Exec(ctx, tx); err != nil {
			return err
		}
		return s.cfg.Status.NewWriter(tx).Delete(ctx, statusKey)
	}); err != nil {
		s.cfg.L.Error("failed to clear a pending drop", zap.Error(err))
	}
	return true
}

// checkStorage drops the storage of each pending drop left, then raises the key
// counters above each key that storage holds, so no new channel takes one. It raises a
// warning status that names the data with no channel record, or clears it. It runs
// before any writer opens or create runs.
func (s *Service) checkStorage(ctx context.Context) error {
	var pending []PendingDrop
	if err := s.pendingDrops.NewRetrieve().
		Entries(&pending).
		Exec(ctx, s.db); err != nil {
		return err
	}
	// The status of a failed delete names its keys, and the next start tries it again.
	failed := set.New[Key]()
	for _, d := range pending {
		if !s.deleteStorage(ctx, d) {
			failed.Add(d.Keys...)
		}
	}
	stored, err := s.cfg.TS.Keys()
	if err != nil {
		return err
	}
	keys := make(Keys, len(stored))
	for i, k := range stored {
		keys[i] = Key(k.Key)
	}
	if err = s.cfg.Channel.Reserve(ctx, keys); err != nil {
		return err
	}
	var records []Channel
	if err = s.table.NewRetrieve().
		Where(gorp.MatchKeys[Key, Channel](keys...)).
		SkipMissingKeys().
		Entries(&records).
		Exec(ctx, s.db); err != nil {
		return err
	}
	recorded := set.New(KeysFromChannels(records)...)
	kept := lo.Filter(stored, func(k cesium.StoredKey, _ int) bool {
		key := Key(k.Key)
		return !k.Deleted && !failed.Contains(key) && !recorded.Contains(key)
	})
	return s.db.WithTx(ctx, func(tx gorp.Tx) error {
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

// keptDataDescription names each key of kept with its bytes, and says how to keep the
// data.
func keptDataDescription(kept []cesium.StoredKey) string {
	named := lo.Map(kept, func(k cesium.StoredKey, _ int) string {
		return fmt.Sprintf("%d (%d bytes)", k.Key, k.Size)
	})
	return fmt.Sprintf(
		"Storage holds data for channels %s, but no channel record names them. "+
			"To keep the data, restore the channel records from a backup.",
		strings.Join(named, ", "),
	)
}

// setStatus sets st, and logs a failure to set it.
func (s *Service) setStatus(ctx context.Context, st status.Status[any]) {
	if err := s.db.WithTx(ctx, func(tx gorp.Tx) error {
		return s.cfg.Status.NewWriter(tx).Set(ctx, &st)
	}); err != nil {
		s.cfg.L.Error("failed to set a channel storage status", zap.Error(err))
	}
}
