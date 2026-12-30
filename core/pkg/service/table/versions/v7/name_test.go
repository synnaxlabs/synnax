// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v7_test

import (
	"uuid"

	v7 "github.com/synnaxlabs/synnax/pkg/service/table/versions/v7"
	. "github.com/synnaxlabs/synnax/pkg/service/testutil"
)

var _ = DescribeNameMigration(
	v7.NameMigration,
	"Table",
	func(name string) *v7.Table {
		return &v7.Table{Key: uuid.New(), Name: name}
	},
	func(e *v7.Table) string { return e.Name },
)
