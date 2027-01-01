// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package report tells a person what an import changed.
package report

import (
	"context"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/telem"
	"go.uber.org/zap"
)

// Write stores st, with the time of now, for an import with opts that changed what its
// file holds. When the importer may not create a status, Write logs st through ins, so
// that the import does not fail on it.
func Write(
	ctx context.Context,
	tx gorp.Tx,
	opts imex.ImportOptions,
	statuses *status.Service,
	ins alamos.Instrumentation,
	st status.Status[any],
) error {
	if opts.Allows == nil ||
		!opts.Allows(access.ActionCreate, resource.ID{Type: resource.TypeStatus}) {
		ins.L.Warn(
			st.Message,
			zap.String("name", st.Name),
			zap.String("description", st.Description),
		)
		return nil
	}
	st.Time = telem.Now()
	return statuses.NewWriter(tx).Set(ctx, &st)
}
