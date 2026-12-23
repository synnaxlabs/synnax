// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package imex

import (
	"context"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/telem"
	"go.uber.org/zap"
)

// Warn stores warning, with the warning variant and the time of now, for an import that
// changed what its file holds. When the importer may not create a status, Warn logs
// warning through ins, so that the import does not fail on it.
func (o ImportOptions) Warn(
	ctx context.Context,
	tx gorp.Tx,
	statuses *status.Service,
	ins alamos.Instrumentation,
	warning status.Status[any],
) error {
	if o.Allows == nil ||
		!o.Allows(access.ActionCreate, resource.ID{Type: resource.TypeStatus}) {
		ins.L.Warn(
			warning.Message,
			zap.String("name", warning.Name),
			zap.String("description", warning.Description),
		)
		return nil
	}
	warning.Variant, warning.Time = status.VariantWarning, telem.Now()
	return statuses.NewWriter(tx).Set(ctx, &warning)
}
