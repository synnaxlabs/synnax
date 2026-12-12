// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package calculation

import (
	"context"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
)

// Written returns the key of each channel that a calculation writes, as snap sees them.
// It reads the output index and decodes no calculation.
func (s *Service) Written(
	ctx context.Context,
	snap gorp.Snapshot,
) (channel.Keys, error) {
	return s.indexes.output.AllReferenced(ctx, snap)
}
