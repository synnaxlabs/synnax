// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package v3 holds the frozen version 3 format of HTTP task configs. Its migration
// lifts v2 read configs, and the v4 migration reads it.
package v3

import "github.com/synnaxlabs/gorp/migrate"

// Migration lifts stored HTTP read task configs from v2 to v3.
var Migration = migrate.NewEntry(
	"v60_nan_fill_enabled",
	autoMigrateReadConfig,
)
