// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package versions connects the format versions of a schematic. It gives the Gorp
// migrations that upgrade stored schematics, and it decodes imported schematics of any
// version to the current format.
package versions

import (
	"github.com/synnaxlabs/gorp"
	v0 "github.com/synnaxlabs/synnax/pkg/service/schematic/versions/v0"
	v10 "github.com/synnaxlabs/synnax/pkg/service/schematic/versions/v10"
	v11 "github.com/synnaxlabs/synnax/pkg/service/schematic/versions/v11"
	v12 "github.com/synnaxlabs/synnax/pkg/service/schematic/versions/v12"
	v13 "github.com/synnaxlabs/synnax/pkg/service/schematic/versions/v13"
	v14 "github.com/synnaxlabs/synnax/pkg/service/schematic/versions/v14"
	v7 "github.com/synnaxlabs/synnax/pkg/service/schematic/versions/v7"
	v8 "github.com/synnaxlabs/synnax/pkg/service/schematic/versions/v8"
	v9 "github.com/synnaxlabs/synnax/pkg/service/schematic/versions/v9"
)

// MigrationsConfig configures the stored-schematic migration chain.
type MigrationsConfig = v14.MigrationConfig

// NewMigrations returns the ordered migration chain for stored schematics.
func NewMigrations(cfg MigrationsConfig) []gorp.Migration {
	return []gorp.Migration{
		v0.NormalizeKeys,
		v0.Migration,
		v7.Migration,
		v8.Migration,
		v8.ScaleMigration,
		v9.Migration,
		v9.ScaleMigration,
		v10.Migration,
		v11.Migration,
		v11.MembersMigration,
		v11.OwnersMigration,
		v12.SnapshotMigration,
		v12.Migration,
		v13.Migration,
		v13.NameMigration,
		v14.NewMigration(cfg),
		v14.NameMigration,
	}
}
