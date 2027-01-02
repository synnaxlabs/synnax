// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package versions holds the stored formats of a project and the ordered migrations
// that upgrade stored projects to the latest format.
package versions

import (
	"slices"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	v0 "github.com/synnaxlabs/synnax/pkg/service/project/versions/v0"
	v1 "github.com/synnaxlabs/synnax/pkg/service/project/versions/v1"
	v2 "github.com/synnaxlabs/synnax/pkg/service/project/versions/v2"
	v3 "github.com/synnaxlabs/synnax/pkg/service/project/versions/v3"
	v4 "github.com/synnaxlabs/synnax/pkg/service/project/versions/v4"
)

// Latest is the version of the file that holds a project in a tree.
const Latest imex.Version = 4

// Migrations is the ordered migration chain for stored projects.
var Migrations = slices.Concat(
	[]gorp.Migration{v0.NormalizeKeys, v0.Migration},
	v1.Migrations,
	[]gorp.Migration{
		v2.Migration,
		v3.Migration,
		v3.MembersMigration,
		v3.NameMigration,
		v4.Migration,
		v4.NameMigration,
	},
)
