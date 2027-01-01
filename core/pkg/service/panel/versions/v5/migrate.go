// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package v5 holds the frozen version 5 format of a panel. Migrations read it to
// upgrade stored panels to version 6.
package v5

import (
	"context"

	"github.com/synnaxlabs/gorp/migrate"
	v4 "github.com/synnaxlabs/synnax/pkg/service/panel/versions/v4"
)

// MigratePanel lifts a v4 panel to v5, which stores every color alpha as a 0-255 byte.
func MigratePanel(ctx context.Context, old v4.Panel) (Panel, error) {
	return autoMigratePanel(ctx, old)
}

// Migration lifts stored panels from v4 to v5.
var Migration = migrate.NewEntry("v62_color_alpha_byte", MigratePanel)

// NameMigration names each stored panel that has an empty name "Panel <key>", where
// <key> is the first eight characters of its key.
var NameMigration = migrate.NewEntry(
	"v62_require_name",
	func(_ context.Context, p Panel) (Panel, error) {
		if p.Name == "" {
			p.Name = "Panel " + p.Key.String()[:8]
		}
		return p, nil
	},
)
