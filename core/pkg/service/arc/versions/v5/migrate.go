// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package v5 holds the version 5 format of a stored Arc, which is the current format,
// and the migration that lifts version 4 Arcs to it.
package v5

import (
	"context"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/gorp/migrate"
	v4 "github.com/synnaxlabs/synnax/pkg/service/arc/versions/v4"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
)

// MigrateBase lifts a v4 Base with no channel lists. The next compile of the Arc fills
// them.
func MigrateBase(ctx context.Context, old v4.Base) (Base, error) {
	b, err := autoMigrateBase(ctx, old)
	b.Folder = old.Directory
	return b, err
}

// MigrateArc lifts a v4 Arc as MigrateBase lifts its Base.
func MigrateArc(ctx context.Context, old v4.Arc) (Arc, error) {
	return autoMigrateArc(ctx, old)
}

// Migration lifts each stored Arc to v5.
var Migration = migrate.NewEntry("v63_arc_compile_keys", MigrateArc)

// NewNameMigration returns the migration that corrects the name of each stored Arc that
// breaks the rule of resource.Name. It gives the corrected name to the status that a
// module owns in statuses.
func NewNameMigration(statuses *status.Service) gorp.Migration {
	return resource.NewNameMigration[Key](
		"Arc",
		func(a *Arc) string { return a.Base().Name },
		func(a *Arc, name string) {
			b := a.Base()
			b.Name = name
			a.SetBase(b)
		},
		func(ctx context.Context, tx gorp.Tx, a *Arc) error {
			b := a.Base()
			// An automation owns no status, and a user can delete the one of a module.
			return errors.Skip(statuses.NewWriter(tx).RenameOwned(
				ctx,
				resource.ID{Type: resource.TypeArc, Key: b.Key.String()},
				b.Name,
			), query.ErrNotFound)
		},
	)
}
