// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package v2 holds the version 2 format of a user, which is the current format. It adds
// the flag that stops a user from logging in.
package v2

import "github.com/synnaxlabs/gorp/migrate"

// Migration lifts each version 1 user, which stays enabled.
var Migration = migrate.NewEntry("user_disabled", autoMigrateUser)
