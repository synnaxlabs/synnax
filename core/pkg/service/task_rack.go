// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package service

import (
	"context"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
)

// taskRackOf returns how a Core finds the rack of a task from a record that the config
// of the task uses. A record of coreTable, which only the Core works with, gives
// coreRack, its own rack. Any other record gives the rack that it sits on. A deleted
// one, which a weak reference keeps, gives none.
func taskRackOf(
	coreRack rack.Key,
	coreTable string,
) func(context.Context, gorp.Tx, gorp.Target) (rack.Key, bool, error) {
	return func(
		ctx context.Context,
		tx gorp.Tx,
		target gorp.Target,
	) (rack.Key, bool, error) {
		if target.Table == coreTable {
			return coreRack, true, nil
		}
		r, ok, err := rack.Of(ctx, tx, target)
		return r, ok, errors.Skip(err, query.ErrNotFound)
	}
}
