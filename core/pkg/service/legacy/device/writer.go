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

	"github.com/synnaxlabs/gorp"
)

// Writer deletes devices in the transaction provided to Service.NewWriter.
type Writer struct {
	tx    gorp.Tx
	table *gorp.Table[Key, Device]
}

// Delete deletes the device with the given key, its status, and every device it holds.
func (w Writer) Delete(ctx context.Context, key Key) error {
	return w.table.NewDelete().Where(gorp.MatchKeys[Key, Device](key)).Exec(ctx, w.tx)
}
