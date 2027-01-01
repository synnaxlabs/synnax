// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package v4 holds the version 4 format of a view, the latest one. The view package
// aliases its types, and migrations upgrade older stored views to it.
package v4

import (
	"context"

	"github.com/synnaxlabs/gorp/migrate"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	v3 "github.com/synnaxlabs/synnax/pkg/service/view/versions/v3"
	"github.com/synnaxlabs/x/defaults"
)

// MigrateView lifts a view to version 4. A status view takes the default sort.
func MigrateView(ctx context.Context, old v3.View) (View, error) {
	v, err := autoMigrateView(ctx, old)
	if err != nil {
		return View{}, err
	}
	return defaults.Fill(v), nil
}

// Migration upgrades each stored view to version 4.
var Migration = migrate.NewEntry("v63_status_view_sort", MigrateView)

// MigrateBase lifts the base of a view to version 4, which has the same fields.
func MigrateBase(ctx context.Context, old v3.Base) (Base, error) {
	return autoMigrateBase(ctx, old)
}

// NameMigration corrects the name of each stored view that breaks the rule of
// resource.Name.
var NameMigration = resource.NewNameMigration[Key](
	"View",
	func(v *View) string { return v.Base().Name },
	func(v *View, name string) {
		base := v.Base()
		base.Name = name
		v.SetBase(base)
	},
)
