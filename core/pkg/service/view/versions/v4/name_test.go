// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v4_test

import (
	"uuid"

	. "github.com/synnaxlabs/synnax/pkg/service/testutil"
	v4 "github.com/synnaxlabs/synnax/pkg/service/view/versions/v4"
)

var _ = DescribeNameMigration(
	v4.NameMigration,
	"View",
	func(name string) *v4.View {
		return &v4.View{Variant: v4.StatusView{
			Base: v4.Base{Key: uuid.New(), Name: name}, Sort: v4.StatusSortSeverity,
		}}
	},
	func(e *v4.View) string { return e.Base().Name },
)
