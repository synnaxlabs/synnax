// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package versions selects the current ICD format. It holds the migrations that lift
// stored ICDs to that format, and decodes imported ICDs of any exported version.
package versions

import (
	"github.com/synnaxlabs/gorp"
	v1 "github.com/synnaxlabs/synnax/pkg/service/icd/versions/v1"
)

// MigrationsConfig configures the stored-ICD migration chain.
type MigrationsConfig = v1.MigrationConfig

// NewMigrations returns the ordered migration chain for stored ICDs.
func NewMigrations(cfg MigrationsConfig) []gorp.Migration {
	return []gorp.Migration{v1.NewMigration(cfg), v1.NameMigration}
}
