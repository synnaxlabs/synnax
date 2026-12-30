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
	"github.com/synnaxlabs/x/defaults"
)

var _ = DescribeNameMigration(
	v11.NameMigration,
	"Line plot",
	func(name string) *v11.LinePlot {
		return new(defaults.Fill(v11.LinePlot{Key: uuid.New(), Name: name}))
	},
	func(e *v11.LinePlot) string { return e.Name },
)
