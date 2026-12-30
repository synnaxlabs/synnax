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

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/gorp/migrate"
	resource "github.com/synnaxlabs/synnax/pkg/service/resource/versions/v0"
)

// ArcDirectoryMigration gives the owner of each stored status that an Arc folder owns
// its new resource type.
var ArcDirectoryMigration = migrate.New(
	"v63_rename_arc_directory_statuses",
	func(ctx context.Context, tx gorp.Tx, _ alamos.Instrumentation) error {
		var statuses []stored
		if err := gorp.BindValues(gorp.NewRetrieve[Key, *stored]().
			Where(gorp.Match[Key](func(_ gorp.Context, s *stored) (bool, error) {
				if s.Owner == nil {
					return false, nil
				}
				_, renamed := resource.RenameArcDirectory(*s.Owner)
				return renamed, nil
			})), &statuses).
			Exec(ctx, tx); err != nil {
			return err
		}
		renamed := make([]*stored, len(statuses))
		for i := range statuses {
			owner, _ := resource.RenameArcDirectory(*statuses[i].Owner)
			statuses[i].Owner = &owner
			renamed[i] = &statuses[i]
		}
		return gorp.WrapWriter[Key, *stored](tx).Set(ctx, renamed...)
	},
)
