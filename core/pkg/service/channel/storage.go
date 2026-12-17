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
	"github.com/synnaxlabs/x/errors"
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
// an error status that names the keys of d, and keeps d for the next start. It commits,
// so it never runs in a commit hook.
func (s *Service) deleteStorage(ctx context.Context, d PendingDrop) {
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
		return
	}
	if err := s.db.WithTx(ctx, func(tx gorp.Tx) error {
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

// dropRolledBack deletes the storage channels of a create whose commit failed. A failed
// delete logs its error, and the next start reports the channels as kept data.
func (s *Service) dropRolledBack(created []cesium.Channel) {
	if len(created) == 0 {
		return
	}
	keys := lo.Map(created, func(c cesium.Channel, _ int) cesium.ChannelKey {
		return c.Key
	})
	if err := s.cfg.TS.Delete(keys); err != nil {
		s.cfg.L.Error(
			"failed to delete the storage of channels whose create rolled back",
			zap.Error(err),
		)
	}
}

// storageHeld returns the keys of chs that storage does not report as free: a channel,
// a directory that Open skipped, or a key it cannot read.
func (s *Service) storageHeld(
	ctx context.Context,
	chs []cesium.Channel,
) set.Set[cesium.ChannelKey] {
	held := make(set.Set[cesium.ChannelKey], len(chs))
	for _, c := range chs {
		if _, err := s.cfg.TS.RetrieveChannel(ctx, c.Key); !errors.Is(
			err,
			cesium.ErrChannelNotFound,
		) {
			held.Add(c.Key)
		}
	}
	return held
}

// checkStorage drops the storage of each pending drop left, then raises the key
// counters above each key that storage holds and each key in recorded, the keys of the
// channel table, so no new channel or clock takes one. It raises a warning status that
// names the data with no channel record, or clears it. It runs before any writer opens
// or create runs.
func (s *Service) checkStorage(ctx context.Context, recorded Keys) error {
	var pending []PendingDrop
	if err := gorp.BindValues(s.pendingDrops.NewRetrieve(), &pending).
		Exec(ctx, s.db); err != nil {
		return err
	}
	for _, d := range pending {
		s.deleteStorage(ctx, d)
	}
	stored, err := s.cfg.TS.Keys()
	if err != nil {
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
	kept, err := keptData(ctx, s.db, stored)
	if err != nil {
		return err
	}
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
	if err := s.db.WithTx(ctx, func(tx gorp.Tx) error {
		return s.cfg.Status.NewWriter(tx).Set(ctx, &st)
	}); err != nil {
		s.cfg.L.Error("failed to set a channel storage status", zap.Error(err))
	}
}
