// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package v4 holds the version 4 format of a session, which is the current format. It
// adds the scope that narrows a session.
package v4

import "github.com/synnaxlabs/gorp/migrate"

// Migration carries each stored session into the version 4 format with no scope, so it
// may do what it could before.
var Migration = migrate.NewEntry("v63_session_scope", autoMigrateSession)
