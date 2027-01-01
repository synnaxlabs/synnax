// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package versions connects the format versions of a table. It gives the Gorp
// migrations that upgrade stored tables, and it decodes imported tables of any version
// to the current format.
package versions

import (
	"github.com/synnaxlabs/gorp"
	v0 "github.com/synnaxlabs/synnax/pkg/service/table/versions/v0"
	v1 "github.com/synnaxlabs/synnax/pkg/service/table/versions/v1"
	v2 "github.com/synnaxlabs/synnax/pkg/service/table/versions/v2"
	v3 "github.com/synnaxlabs/synnax/pkg/service/table/versions/v3"
	v4 "github.com/synnaxlabs/synnax/pkg/service/table/versions/v4"
	v5 "github.com/synnaxlabs/synnax/pkg/service/table/versions/v5"
	v6 "github.com/synnaxlabs/synnax/pkg/service/table/versions/v6"
	v7 "github.com/synnaxlabs/synnax/pkg/service/table/versions/v7"
)

// Migrations is the ordered migration chain for stored tables.
var Migrations = []gorp.Migration{
	v0.NormalizeKeys,
	v0.Migration,
	v1.Migration,
	v2.Migration,
	v3.Migration,
	v4.Migration,
	v4.MembersMigration,
	v4.OwnersMigration,
	v5.RangeMigration,
	v5.Migration,
	v6.Migration,
	v6.NameMigration,
	v7.Migration,
	v7.NameMigration,
}
