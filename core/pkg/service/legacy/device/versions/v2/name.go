// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v2

import "github.com/synnaxlabs/synnax/pkg/service/resource"

// NameMigration corrects the name of each stored device that breaks the rule of
// resource.Name. The typed devices copy the name.
var NameMigration = resource.NewNameMigration[Key](
	"Device",
	func(d *Device) string { return d.Name },
	func(d *Device, name string) { d.Name = name },
)
