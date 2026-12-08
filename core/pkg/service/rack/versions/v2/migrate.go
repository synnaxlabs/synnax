// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package v2 holds the frozen version 2 format of a stored rack. Migrations read it to
// upgrade stored racks.
package v2

import "github.com/synnaxlabs/gorp/migrate"

// Migration lifts stored racks from v1 to v2, dropping the task-key counter.
var Migration = migrate.NewEntry("v56_drop_task_counter", autoMigrateRack)
