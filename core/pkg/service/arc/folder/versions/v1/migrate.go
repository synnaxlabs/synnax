// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package v1 holds the version 1 format of a stored Arc folder, which is the current
// format, and the migration that lifts version 0 folders to it.
package v1

import (
	"context"

	"github.com/synnaxlabs/gorp/migrate"
	v0 "github.com/synnaxlabs/synnax/pkg/service/arc/folder/versions/v0"
)

// MigrateFolder lifts a v0 Directory to a Folder with no project.
func MigrateFolder(_ context.Context, old v0.Directory) (Folder, error) {
	return Folder{Key: old.Key, Name: old.Name, Parent: old.Parent}, nil
}

// Migration lifts each stored folder to v1.
var Migration = migrate.NewEntry("v63_arc_directory_project", MigrateFolder)
