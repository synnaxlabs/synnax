// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package versions connects the format versions of a log. It gives the Gorp migrations
// that upgrade stored logs, and it decodes imported logs of any version to the current
// format.
package versions

import (
	"github.com/synnaxlabs/gorp"
	v0 "github.com/synnaxlabs/synnax/pkg/service/log/versions/v0"
	v2 "github.com/synnaxlabs/synnax/pkg/service/log/versions/v2"
	v3 "github.com/synnaxlabs/synnax/pkg/service/log/versions/v3"
	v4 "github.com/synnaxlabs/synnax/pkg/service/log/versions/v4"
	v5 "github.com/synnaxlabs/synnax/pkg/service/log/versions/v5"
	v6 "github.com/synnaxlabs/synnax/pkg/service/log/versions/v6"
)

// Migrations is the ordered migration chain for stored logs.
var Migrations = []gorp.Migration{
	v0.NormalizeKeys,
	v0.Migration,
	v2.Migration,
	v3.Migration,
	v3.MembersMigration,
	v3.OwnersMigration,
	v4.RangeMigration,
	v4.Migration,
	v5.Migration,
	v5.NameMigration,
	v6.Migration,
	v6.NameMigration,
}
