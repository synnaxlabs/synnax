// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package v1 holds the version 1 format of a named color, the latest one. The color
// package aliases its types, and migrations upgrade older stored named colors to it.
package v1

import "github.com/synnaxlabs/gorp/migrate"

// Migration lifts stored named colors from v0 to v1. Each one stays Core-wide.
var Migration = migrate.NewEntry("v63_color_project", autoMigrateNamed)
