// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package v4 holds the version 5 format of a session, which is the current format. It
// adds when the session opened, and the client and the address that opened it.
package v4

import "github.com/synnaxlabs/gorp/migrate"

// Migration lifts each stored session. The Core does not know where one came from, so
// its new fields stay empty.
var Migration = migrate.NewEntry("session_origin", autoMigrateSession)
