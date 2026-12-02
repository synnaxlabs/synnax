// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package versions connects the format versions of a stored rack. It gives the Gorp
// migration chain that brings stored racks to the current format.
package versions

import (
	"slices"

	"github.com/synnaxlabs/gorp"
	v0 "github.com/synnaxlabs/synnax/pkg/service/rack/versions/v0"
	v1 "github.com/synnaxlabs/synnax/pkg/service/rack/versions/v1"
	v2 "github.com/synnaxlabs/synnax/pkg/service/rack/versions/v2"
	v3 "github.com/synnaxlabs/synnax/pkg/service/rack/versions/v3"
	v4 "github.com/synnaxlabs/synnax/pkg/service/rack/versions/v4"
)

// MigrationsConfig configures the stored-rack migration chain.
type MigrationsConfig = v0.MigrationConfig

// NewMigrations returns the ordered migration chain for stored racks.
func NewMigrations(cfg MigrationsConfig) []gorp.Migration {
	return slices.Concat(
		[]gorp.Migration{v0.NormalizeKeys},
		v0.NewMigrations(cfg),
		[]gorp.Migration{
			v1.Migration,
			v2.Migration,
			v3.Migration,
			v3.MembersMigration,
			v4.Migration,
		},
	)
}
