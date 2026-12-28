// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package versions holds the migration chain of stored ranges.
package versions

import (
	"slices"

	"github.com/synnaxlabs/gorp"
	v0 "github.com/synnaxlabs/synnax/pkg/service/ranger/versions/v0"
	v1 "github.com/synnaxlabs/synnax/pkg/service/ranger/versions/v1"
	v2 "github.com/synnaxlabs/synnax/pkg/service/ranger/versions/v2"
	v3 "github.com/synnaxlabs/synnax/pkg/service/ranger/versions/v3"
	v5 "github.com/synnaxlabs/synnax/pkg/service/ranger/versions/v5"
	v6 "github.com/synnaxlabs/synnax/pkg/service/ranger/versions/v6"
)

// MigrationsConfig configures the stored-ranger migration chain.
type MigrationsConfig = v0.MigrationConfig

// NewMigrations returns the ordered migration chain for stored rangers.
func NewMigrations(cfg MigrationsConfig) []gorp.Migration {
	return slices.Concat(
		[]gorp.Migration{v0.NormalizeKeys},
		v0.NewMigrations(cfg),
		[]gorp.Migration{v1.Migration},
		v2.Migrations,
		[]gorp.Migration{v3.Migration},
		[]gorp.Migration{v5.Migration, v6.Migration},
	)
}
