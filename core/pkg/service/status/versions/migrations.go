// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package versions holds the stored formats of a status and the ordered migrations that
// upgrade stored statuses to the latest format.
package versions

import (
	"slices"

	"github.com/synnaxlabs/gorp"
	v0 "github.com/synnaxlabs/synnax/pkg/service/status/versions/v0"
	v1 "github.com/synnaxlabs/synnax/pkg/service/status/versions/v1"
	v2 "github.com/synnaxlabs/synnax/pkg/service/status/versions/v2"
)

// Migrations is the ordered migration chain for stored statuses.
var Migrations = slices.Concat(
	[]gorp.Migration{v0.NormalizeKeys, v1.Migration},
	v2.Migrations,
	[]gorp.Migration{
		v2.RangeAliasMigration,
		v2.TaskRackMigration,
		v2.ArcDirectoryMigration,
	},
)
