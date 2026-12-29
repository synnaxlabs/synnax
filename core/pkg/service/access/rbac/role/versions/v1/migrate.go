// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package v1 holds the version 1 format of a role, the latest one. It adds the handle
// of a role.
package v1

import "github.com/synnaxlabs/gorp/migrate"

// Migration lifts stored roles from v0 to v1, with no handle. The Core fills the
// handles
// once every record has its last name.
var Migration = migrate.NewEntry("v63_add_handle", autoMigrateRole)
