// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package v3 holds the version 3 format of a project, the latest one. The project
// package aliases its types, and migrations upgrade older stored projects to it. It
// also exports migrations that move the owners of visualizations into their project and
// range fields.
package v3

import (
	"context"

	"github.com/synnaxlabs/gorp/migrate"
	groupv1 "github.com/synnaxlabs/synnax/pkg/service/group/versions/v1"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
)

var Migration = migrate.NewEntry("v61_add_group", autoMigrateProject)

// MembersMigration sets the group of each stored project from the ontology edge that
// placed it in a group.
var MembersMigration = groupv1.NewMembersMigration(groupv1.MembersConfig[Key, *Project]{
	Name:         "v61_project_group_membership",
	Type:         resource.TypeProject,
	SetGroup:     func(e *Project, g groupv1.Key) { e.Group = &g },
	ProjectOwned: false,
})

// NameMigration names each stored project that has an empty name "Project <key>", where
// <key> is the first eight characters of its key.
var NameMigration = migrate.NewEntry(
	"v62_require_name",
	func(_ context.Context, p Project) (Project, error) {
		if p.Name == "" {
			p.Name = "Project " + p.Key.String()[:8]
		}
		return p, nil
	},
)
