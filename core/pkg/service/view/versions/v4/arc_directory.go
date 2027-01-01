// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v4

import (
	"context"

	"github.com/synnaxlabs/gorp/migrate"
	resource "github.com/synnaxlabs/synnax/pkg/service/resource/versions/v0"
	status "github.com/synnaxlabs/synnax/pkg/service/status/versions/v2"
)

// ArcDirectoryMigration gives each Arc folder among the owners that a stored status
// view filters by its new resource type.
var ArcDirectoryMigration = migrate.NewEntry(
	"v63_rename_arc_directory_view_owners",
	func(_ context.Context, v View) (View, error) {
		if s, ok := v.Variant.(StatusView); ok && s.Where != nil {
			renameArcDirectoryOwners(s.Where)
		}
		return v, nil
	},
)

func renameArcDirectoryOwners(w *status.Where) {
	for i := range w.And {
		renameArcDirectoryOwners(&w.And[i])
	}
	for i := range w.Or {
		renameArcDirectoryOwners(&w.Or[i])
	}
	if w.Not != nil {
		renameArcDirectoryOwners(w.Not)
	}
	for i, id := range w.Owners {
		w.Owners[i], _ = resource.RenameArcDirectory(id)
	}
}
