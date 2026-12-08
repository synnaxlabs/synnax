// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package v1 holds the version 1 format of a group, the latest one. The group package
// aliases its types, and migrations upgrade older stored groups to it. It also exports
// migrations that move other records into groups.
package v1

import "github.com/synnaxlabs/gorp/migrate"

var Migration = migrate.NewEntry("v61_add_parent_and_scope", autoMigrateGroup)
