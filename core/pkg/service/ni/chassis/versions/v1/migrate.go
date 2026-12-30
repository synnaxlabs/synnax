// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package v1 holds the version 1 format of a stored NI chassis, which is the current
// format. It migrates version 0 chassis to it.
package v1

import (
	"context"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/gorp/migrate"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
)

// Migration lifts stored NI chassis from v0 to v1. Each chassis sits in no group.
var Migration = migrate.NewEntry("v63_ni_chassis_group", autoMigrateChassis)

// NewNameMigration returns the migration that corrects the name of each stored NI
// chassis that breaks the rule of resource.Name. It gives the corrected name to the
// status that the NI chassis owns in statuses.
func NewNameMigration(statuses *status.Service) gorp.Migration {
	return resource.NewNameMigration[Key](
		"NI chassis",
		func(c *Chassis) string { return c.Name },
		func(c *Chassis, name string) { c.Name = name },
		func(ctx context.Context, tx gorp.Tx, c *Chassis) error {
			// A user can delete the status of an NI chassis that still exists.
			return errors.Skip(statuses.NewWriter(tx).RenameOwned(
				ctx,
				resource.ID{Type: resource.TypeNIChassis, Key: c.Key.String()},
				c.Name,
			), query.ErrNotFound)
		},
	)
}
