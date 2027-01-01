// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v14_test

import (
	"uuid"

	v14 "github.com/synnaxlabs/synnax/pkg/service/schematic/versions/v14"
	. "github.com/synnaxlabs/synnax/pkg/service/testutil"
)

var _ = DescribeNameMigration(
	v14.NameMigration,
	"Schematic",
	func(name string) *v14.Schematic {
		return &v14.Schematic{Key: uuid.New(), Name: name}
	},
	func(e *v14.Schematic) string { return e.Name },
)
