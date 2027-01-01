// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v1_test

import (
	"uuid"

	v1 "github.com/synnaxlabs/synnax/pkg/service/enumeration/versions/v1"
	. "github.com/synnaxlabs/synnax/pkg/service/testutil"
)

var _ = DescribeNameMigration(
	v1.NameMigration,
	"Enumeration",
	func(name string) *v1.Enumeration {
		return &v1.Enumeration{Key: uuid.New(), Name: name}
	},
	func(e *v1.Enumeration) string { return e.Name },
)
