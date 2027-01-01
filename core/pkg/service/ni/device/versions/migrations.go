// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package versions connects the format versions of a stored NI device. It gives the
// Gorp migration chain that brings stored devices to the current format.
package versions

import (
	"github.com/synnaxlabs/gorp"
	v1 "github.com/synnaxlabs/synnax/pkg/service/ni/device/versions/v1"
	v2 "github.com/synnaxlabs/synnax/pkg/service/ni/device/versions/v2"
)

// Migrations is the ordered migration chain for stored NI devices.
var Migrations = []gorp.Migration{
	v1.Migration,
	v1.IdentifierMigration,
	v2.Migration,
}
