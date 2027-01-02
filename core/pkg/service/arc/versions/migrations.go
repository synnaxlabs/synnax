// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package versions holds the migration chain of stored Arcs. It also decodes an
// imported Arc file of any version into the current Arc.
package versions

import (
	"slices"
	"uuid"

	"github.com/synnaxlabs/gorp"
	v0 "github.com/synnaxlabs/synnax/pkg/service/arc/versions/v0"
	v1 "github.com/synnaxlabs/synnax/pkg/service/arc/versions/v1"
	v3 "github.com/synnaxlabs/synnax/pkg/service/arc/versions/v3"
	v4 "github.com/synnaxlabs/synnax/pkg/service/arc/versions/v4"
	v5 "github.com/synnaxlabs/synnax/pkg/service/arc/versions/v5"
	"github.com/synnaxlabs/synnax/pkg/service/status"
)

// NewMigrations returns the ordered migration chain for stored arcs. root is the
// folder that holds each Arc stored in no folder. The migration that corrects the
// names of Arcs renames their statuses in statuses.
func NewMigrations(root uuid.UUID, statuses *status.Service) []gorp.Migration {
	return slices.Concat(
		[]gorp.Migration{v0.NormalizeKeys, v0.Migration},
		v1.Migrations,
		[]gorp.Migration{
			v3.Migration,
			v3.ModeMigration,
			v4.BracketMigration,
			v4.NewRootMigration(root),
			v4.NameMigration,
			v4.ApplyNameMigration,
			v5.Migration,
			v5.HoldStructMigration,
			v5.ParenMigration,
			v5.BodyVariableMigration,
			v5.HoistMigration,
			v5.LineMigration,
			v5.NewNameMigration(statuses),
		},
	)
}
