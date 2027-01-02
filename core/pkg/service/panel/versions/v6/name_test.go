// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v6_test

import (
	"uuid"

	v6 "github.com/synnaxlabs/synnax/pkg/service/panel/versions/v6"
	. "github.com/synnaxlabs/synnax/pkg/service/testutil"
)

var _ = DescribeNameMigration(
	v6.NameMigration,
	"Panel",
	func(name string) *v6.Panel {
		return &v6.Panel{
			Key:  uuid.New(),
			Name: name,
			Root: v6.Node{Variant: v6.LeafNode{}},
		}
	},
	func(e *v6.Panel) string { return e.Name },
)
