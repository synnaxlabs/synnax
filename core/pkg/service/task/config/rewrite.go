// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package config

import (
	"context"
	"uuid"

	"github.com/synnaxlabs/gorp"
)

// RewriteStored calls edit with each stored config of type C, and stores the ones for
// which edit returns true. It checks no reference, so only a migration that runs before
// the table of C opens can call it.
func RewriteStored[C any, E interface {
	*C
	gorp.Entry[uuid.UUID]
}](ctx context.Context, tx gorp.Tx, edit func(E) bool) error {
	var stored []C
	if err := gorp.BindValues(gorp.NewRetrieve[uuid.UUID, E](), &stored).
		Exec(ctx, tx); err != nil {
		return err
	}
	for i := range stored {
		if !edit(&stored[i]) {
			continue
		}
		if err := gorp.NewCreate[uuid.UUID, E]().Entry(&stored[i]).
			Exec(ctx, tx); err != nil {
			return err
		}
	}
	return nil
}
