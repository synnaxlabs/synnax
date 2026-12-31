// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package v2 holds the version 2 format of a group, the latest one. It adds the handle
// of a group. The group package aliases its types. It also exports a migration that
// moves other records into groups.
package v2

import (
	"context"

	"github.com/synnaxlabs/gorp/migrate"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
)

// Migration lifts stored groups from v1 to v2, with no handle. The Core fills the
// handles once every record has its last name.
var Migration = migrate.NewEntry("v63_add_handle", autoMigrateGroup)

// NameMigration corrects the name of each stored group that breaks the rule of
// resource.Name. The name of a group with nothing left starts with "Folder", or with
// "Palette" for a group of colors. NameMigration leaves the channel folders to the
// channel table, whose migration reports each rename. Two groups can then share a name,
// so the migration that numbers duplicate names must run after it.
var NameMigration = migrate.NewEntry(
	"v63_trim_names",
	func(_ context.Context, g Group) (Group, error) {
		if g.Scope != resource.TypeChannel {
			kind := "Folder"
			if g.Scope == resource.TypeColor {
				kind = "Palette"
			}
			g.Name = resource.CleanName(g.Name, kind, g.Key.String())
		}
		return g, nil
	},
)
