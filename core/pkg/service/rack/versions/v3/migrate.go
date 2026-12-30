// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package v3 holds the version 3 format of a stored rack, which is the current format.
// It migrates version 2 racks to it.
package v3

import (
	"context"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/gorp/migrate"
	groupv1 "github.com/synnaxlabs/synnax/pkg/service/group/versions/v1"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
)

// Migration lifts stored racks from v2 to v3, which adds an optional Driver version, an
// optional group, and a role.
var Migration = migrate.NewEntry("v61_add_driver_version", autoMigrateRack)

// MembersMigration sets the group of each stored rack from the ontology edge that
// placed it in a group.
var MembersMigration = groupv1.NewMembersMigration(groupv1.MembersConfig[Key, *Rack]{
	Name:         "v61_rack_group_membership",
	Type:         resource.TypeRack,
	SetGroup:     func(e *Rack, g groupv1.Key) { e.Group = &g },
	ProjectOwned: false,
})

// NewNameMigration returns the migration that corrects the name of each stored rack
// that
// breaks the rule of resource.Name. It gives the corrected name to the status that the
// rack owns in statuses.
func NewNameMigration(statuses *status.Service) gorp.Migration {
	return resource.NewNameMigration[Key](
		"Rack",
		func(r *Rack) string { return r.Name },
		func(r *Rack, name string) { r.Name = name },
		func(ctx context.Context, tx gorp.Tx, r *Rack) error {
			// A rack gets its status again when the Core next writes it.
			return errors.Skip(statuses.NewWriter(tx).RenameOwned(
				ctx,
				resource.ID{Type: resource.TypeRack, Key: r.Key.String()},
				r.Name,
			), query.ErrNotFound)
		},
	)
}
