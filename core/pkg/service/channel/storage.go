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
	"go.uber.org/zap"
)

// deleteStorage deletes the storage of keys, whose records a delete removed. A failed
// delete logs its error and sets an error status, since the records are gone.
func (s *Service) deleteStorage(ctx context.Context, keys Keys) {
	err := s.cfg.TS.Delete(keys.Uint32())
	if err == nil {
		return
	}
	s.cfg.L.Error("failed to delete the storage of deleted channels", zap.Error(err))
	stat := status.Status[any]{
		Variant:     status.VariantError,
		Message:     "Failed to delete the data of deleted channels",
		Description: err.Error(),
		Time:        telem.Now(),
	}
	// The status outlives the request, whose context can end before the write.
	ctx = context.WithoutCancel(ctx)
	if err = s.db.WithTx(ctx, func(tx gorp.Tx) error {
		return s.cfg.Status.NewWriter(tx).Set(ctx, &stat)
	}); err != nil {
		s.cfg.L.Error(
			"failed to set the status of a failed storage delete",
			zap.Error(err),
		)
	}
}
