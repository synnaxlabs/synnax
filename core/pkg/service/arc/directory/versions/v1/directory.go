// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package v1 holds the version 1 format of a stored Arc directory, which is the current
// format, and the migration that lifts version 0 directories to it.
package v1

import "github.com/synnaxlabs/gorp/migrate"

// Migration lifts each stored directory to v1, with no project.
var Migration = migrate.NewEntry("v63_arc_directory_project", autoMigrateDirectory)
