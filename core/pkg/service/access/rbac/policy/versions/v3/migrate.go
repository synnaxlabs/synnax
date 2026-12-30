// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package v3 holds the version 3 format of a policy, the latest one. It adds the handle
// of a policy and trims its name.
package v3

import (
	"github.com/synnaxlabs/gorp/migrate"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
)

// Migration lifts stored policies from v2 to v3, with no handle. The Core fills the
// handles once every record has its last name.
var Migration = migrate.NewEntry("v63_add_handle", autoMigratePolicy)

// NameMigration corrects the name of each stored policy that breaks the rule of
// resource.Name.
var NameMigration = resource.NewNameMigration[Key](
	"Policy",
	func(p *Policy) string { return p.Name },
	func(p *Policy, name string) { p.Name = name },
)
