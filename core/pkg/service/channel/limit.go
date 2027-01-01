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
	"slices"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/stringer"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/types"
	"go.uber.org/zap"
)

// limitStatusKey is the key of the status that says the Core holds more channels than
// the channel limit allows.
const limitStatusKey = "channel_limit"

// ReportLimit raises a warning status while the channels that count against the limit
// exceed it, and deletes the status otherwise. A delete that brings the count under the
// limit also deletes the status.
func (s *Service) ReportLimit(ctx context.Context) error {
	var limitErr error
	// The count is read in the transaction, which runs after each earlier write commits
	// and updates the count.
	err := s.cfg.DB.WithTx(ctx, func(tx gorp.Tx) error {
		limitErr = s.cfg.Limit(types.Uint20(s.CountLimited()))
		w := s.cfg.Status.NewWriter(tx)
		if limitErr == nil {
			return w.Delete(ctx, limitStatusKey)
		}
		return w.Set(ctx, &status.Status[any]{
			Key:     limitStatusKey,
			Variant: status.VariantWarning,
			Message: "Channels exceed the license limit",
			Description: "The Core holds more channels than its license allows. " +
				"Existing channels still work, but the Core refuses new channels. " +
				"Delete channels, or activate a license that allows more. " +
				stringer.Sentence(limitErr.Error()),
			Time: telem.Now(),
		})
	})
	if err == nil {
		s.overLimit.Store(limitErr != nil)
	}
	return err
}

// RecheckLimit makes Run call ReportLimit. Call it after the limit changes. It does not
// wait for the report.
func (s *Service) RecheckLimit() {
	select {
	case s.limitChanged <- struct{}{}:
	default:
	}
}

// reportLimits calls ReportLimit after each RecheckLimit until ctx ends.
func (s *Service) reportLimits(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.limitChanged:
		}
		if err := s.ReportLimit(ctx); err != nil && ctx.Err() == nil {
			s.cfg.L.Error("failed to report the channel limit", zap.Error(err))
		}
	}
}

// clearLimitStatus deletes the status of ReportLimit in the transaction of w when the
// status is raised and the counted channels that the transaction still holds fit the
// limit. The count reads through the transaction, so it sees each earlier delete in it.
func (w Writer) clearLimitStatus(ctx context.Context) error {
	if !w.svc.overLimit.Load() {
		return nil
	}
	w.svc.mu.RLock()
	counted := slices.Clone(w.svc.mu.externalNonVirtualSet)
	w.svc.mu.RUnlock()
	remaining, err := w.svc.table.NewRetrieve().
		Where(gorp.Match(func(_ gorp.Context, c *Channel) (bool, error) {
			return counted.Contains(c.Key()), nil
		})).
		Count(ctx, w.tx)
	if err != nil || !w.svc.fitsLimit(uint32(remaining)) {
		return err
	}
	if err = w.svc.cfg.Status.NewWriter(w.tx).Delete(ctx, limitStatusKey); err != nil {
		return err
	}
	gorp.AfterEnd(w.tx, func(committed bool) {
		if committed {
			w.svc.overLimit.Store(false)
		}
	})
	return nil
}

// fitsLimit reports whether count channels fit the channel limit.
func (s *Service) fitsLimit(count uint32) bool {
	return s.cfg.Limit(types.Uint20(count)) == nil
}
