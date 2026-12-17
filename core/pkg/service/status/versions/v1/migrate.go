// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package v1 holds the frozen version 1 format of a status. Migrations read it to
// upgrade stored statuses to version 2.
package v1

import "github.com/synnaxlabs/gorp/migrate"

// Migration lifts stored statuses from v0 to v1. Labels are intentionally dropped: they
// are no longer persisted on the status and are instead resolved at read time from the
// label relationship.
var Migration = migrate.NewEntry("v54_drop_labels", autoMigrateStatus[any])
