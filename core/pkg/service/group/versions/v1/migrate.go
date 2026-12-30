// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package v1 holds the version 1 format of a group, the latest one. The group package
// aliases its types, and migrations upgrade older stored groups to it. It also exports
// migrations that move other records into groups.
package v1

import (
	"context"

	"github.com/synnaxlabs/gorp/migrate"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
)

var Migration = migrate.NewEntry("v61_add_parent_and_scope", autoMigrateGroup)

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
