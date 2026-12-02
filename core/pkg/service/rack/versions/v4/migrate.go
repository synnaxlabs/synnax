// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package v4 holds the version 4 format of a stored rack, which is the current format.
// It migrates version 3 racks to it.
package v4

import "github.com/synnaxlabs/gorp/migrate"

// Migration lifts stored racks from v3 to v4, which adds an optional enrollment ID.
var Migration = migrate.NewEntry("v63_add_enrollment", autoMigrateRack)
