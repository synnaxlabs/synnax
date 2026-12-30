// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package device

import (
	"context"
	"fmt"
	"strings"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/telem"
	"go.uber.org/zap"
)

// maxListedRenames is the most renames that the status of Renames.Report lists.
const maxListedRenames = 100

// Renames holds the records that an upgrade gave a free name, such as "PLC (1)",
// because another record holds theirs.
type Renames []group.Rename

// Add adds the rename of the record id. It does nothing when from is to.
func (r *Renames) Add(id resource.ID, from, to string) {
	if from != to {
		*r = append(*r, group.Rename{ID: id, From: from, To: to})
	}
}

// Report logs each rename, and lists them in one warning status. It does nothing with
// no renames.
func (r *Renames) Report(
	ctx context.Context,
	tx gorp.Tx,
	ins alamos.Instrumentation,
	statuses *status.Service,
) error {
	if len(*r) == 0 {
		return nil
	}
	var b strings.Builder
	b.WriteString(
		"Each name is now unique in its folder, its project, or the Core. The upgrade " +
			"gave these records a new name:\n",
	)
	for i, rename := range *r {
		ins.L.Info(
			"renamed a record whose name was taken",
			zap.Stringer("record", rename.ID),
			zap.String("from", rename.From),
			zap.String("to", rename.To),
		)
		if i < maxListedRenames {
			fmt.Fprintf(&b, "\n- %s", rename)
		}
	}
	if left := len(*r) - maxListedRenames; left > 0 {
		fmt.Fprintf(&b, "\n\nThe log of the Core lists %d more.", left)
	}
	return statuses.NewWriter(tx).Set(ctx, &status.Status[any]{
		Variant:     status.VariantWarning,
		Message:     "Renamed records with taken names",
		Description: b.String(),
		Time:        telem.Now(),
	})
}
