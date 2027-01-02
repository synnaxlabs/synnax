// Copyright 2027 Synnax Labs, Inc.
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

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/gorp/migrate"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
)

// newArcListMigration returns the migration that stores the channels of each Arc.
// ChangeUnits finds an Arc by them, and a Driver can give a channel its first unit as
// soon as the Core opens. The migration runs after each one that changes a stored Arc.
func newArcListMigration(arcs *arc.Service) gorp.Migration {
	return migrate.New(
		"v63_list_arc_channels",
		func(ctx context.Context, tx gorp.Tx, _ alamos.Instrumentation) error {
			return arcs.StoreLists(ctx, tx)
		},
	)
}
