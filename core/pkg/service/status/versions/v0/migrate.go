// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package v0 holds the frozen version 0 format of a status. Migrations read it to
// upgrade stored statuses to version 1.
package v0

import "github.com/synnaxlabs/gorp/migrate"

// NormalizeKeys re-keys Status rows stored under the pre-v0.54 key format.
var NormalizeKeys = migrate.NormalizeKeys[Key, Status[any]]("Status")
