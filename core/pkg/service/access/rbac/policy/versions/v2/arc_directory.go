// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v2

import (
	"context"

	"github.com/synnaxlabs/gorp/migrate"
	resource "github.com/synnaxlabs/synnax/pkg/service/resource/versions/v0"
)

// ArcDirectoryMigration gives each Arc folder among the objects of the stored policies
// its new resource type.
var ArcDirectoryMigration = migrate.NewEntry(
	"v63_rename_arc_directory_policy_objects",
	func(_ context.Context, p Policy) (Policy, error) {
		for i, id := range p.Objects {
			p.Objects[i], _ = resource.RenameArcDirectory(id)
		}
		return p, nil
	},
)
