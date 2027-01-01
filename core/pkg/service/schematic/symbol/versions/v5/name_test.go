// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v5_test

import (
	"uuid"

	v5 "github.com/synnaxlabs/synnax/pkg/service/schematic/symbol/versions/v5"
	. "github.com/synnaxlabs/synnax/pkg/service/testutil"
)

var _ = DescribeNameMigration(
	v5.NameMigration,
	"Symbol",
	func(name string) *v5.Symbol {
		return &v5.Symbol{
			Key:  uuid.New(),
			Name: name,
			Data: v5.Spec{
				Drawing: v5.Drawing{Variant: v5.SVGDrawing{Markup: "<svg/>"}},
			},
		}
	},
	func(e *v5.Symbol) string { return e.Name },
)
