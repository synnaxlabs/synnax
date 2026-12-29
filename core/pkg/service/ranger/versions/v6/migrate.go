// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package v6 holds the version 6 format of a stored range, which is the current format.
// It adds the origin of a range that is a copy.
package v6

import "github.com/synnaxlabs/gorp/migrate"

// Migration lifts stored ranges from v5 to v6. No range gets an origin.
var Migration = migrate.NewEntry("v64_range_origin", autoMigrateRange)
