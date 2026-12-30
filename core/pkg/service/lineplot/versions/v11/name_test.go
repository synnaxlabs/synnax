// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v11_test

import (
	"uuid"

	v11 "github.com/synnaxlabs/synnax/pkg/service/lineplot/versions/v11"
	. "github.com/synnaxlabs/synnax/pkg/service/testutil"
)

var _ = DescribeNameMigration(
	v11.NameMigration,
	"Line plot",
	func(name string) *v11.LinePlot {
		return &v11.LinePlot{
			Key:  uuid.New(),
			Name: name,
			Axes: v11.Axes{
				X1: v11.XAxis{Kind: v11.XAxisKind{Variant: v11.ValueXAxisKind{}}},
			},
		}
	},
	func(e *v11.LinePlot) string { return e.Name },
)
