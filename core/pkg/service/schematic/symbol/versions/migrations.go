// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package versions connects the format versions of a symbol. It gives the Gorp
// migrations that upgrade stored symbols, and it decodes imported symbols of any
// version to the current format.
package versions

import (
	"github.com/synnaxlabs/gorp"
	v0 "github.com/synnaxlabs/synnax/pkg/service/schematic/symbol/versions/v0"
	v2 "github.com/synnaxlabs/synnax/pkg/service/schematic/symbol/versions/v2"
	v3 "github.com/synnaxlabs/synnax/pkg/service/schematic/symbol/versions/v3"
	v4 "github.com/synnaxlabs/synnax/pkg/service/schematic/symbol/versions/v4"
	v5 "github.com/synnaxlabs/synnax/pkg/service/schematic/symbol/versions/v5"
)

// MigrationsConfig configures the stored-symbol migration chain.
type MigrationsConfig = v5.MigrationConfig

// NewMigrations returns the ordered migration chain for stored symbols.
func NewMigrations(cfg MigrationsConfig) []gorp.Migration {
	return []gorp.Migration{
		v0.NormalizeKeys,
		v2.Migration,
		v3.Migration,
		v3.MembersMigration,
		v4.Migration,
		v4.NameMigration,
		v5.NewMigration(cfg),
		v5.NameMigration,
	}
}
