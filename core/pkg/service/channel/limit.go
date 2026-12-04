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

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/types"
)

// limitStatusKey is the key of the status that says the Core holds more channels than
// the channel limit allows.
const limitStatusKey = "channel_limit"

// ReportLimit raises a warning status while the channels that count against the limit
// exceed it, and deletes the status otherwise. A delete that brings the count under the
// limit also deletes the status.
func (s *Service) ReportLimit(ctx context.Context) error {
	limitErr := s.cfg.Limit(types.Uint20(s.CountLimited()))
	err := s.db.WithTx(ctx, func(tx gorp.Tx) error {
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
				limitErr.Error(),
			Time: telem.Now(),
		})
	})
	if err == nil {
		s.overLimit.Store(limitErr != nil)
	}
	return err
}

// clearLimitStatus deletes the status of ReportLimit in tx when the status is raised
// and the count after the delete of keys fits the limit.
func (w Writer) clearLimitStatus(ctx context.Context, keys Keys) error {
	if !w.svc.overLimit.Load() {
		return nil
	}
	w.svc.mu.RLock()
	remaining := uint32(w.svc.mu.externalNonVirtualSet.Size())
	for _, k := range keys {
		if w.svc.mu.externalNonVirtualSet.Contains(k) {
			remaining--
		}
	}
	w.svc.mu.RUnlock()
	if !w.svc.fitsLimit(remaining) {
		return nil
	}
	if err := w.svc.cfg.Status.NewWriter(w.tx).Delete(ctx, limitStatusKey); err != nil {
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
