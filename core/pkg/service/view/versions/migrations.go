// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package versions holds the stored formats of a view and the ordered migrations that
// upgrade stored views to the latest format.
package versions

import (
	"github.com/synnaxlabs/gorp"
	v0 "github.com/synnaxlabs/synnax/pkg/service/view/versions/v0"
	v1 "github.com/synnaxlabs/synnax/pkg/service/view/versions/v1"
	v2 "github.com/synnaxlabs/synnax/pkg/service/view/versions/v2"
	v3 "github.com/synnaxlabs/synnax/pkg/service/view/versions/v3"
	v4 "github.com/synnaxlabs/synnax/pkg/service/view/versions/v4"
)

// Migrations is the ordered migration chain for stored views.
var Migrations = []gorp.Migration{
	v0.NormalizeKeys,
	v0.Migration,
	v0.NameMigration,
	v1.Migration,
	v2.Migration,
	v3.Migration,
	v3.RangeAliasMigration,
	v4.Migration,
	v4.ArcDirectoryMigration,
	v4.NameMigration,
}
