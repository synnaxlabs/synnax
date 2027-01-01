// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v3_test

import (
	"uuid"

	v3 "github.com/synnaxlabs/synnax/pkg/service/access/rbac/policy/versions/v3"
	. "github.com/synnaxlabs/synnax/pkg/service/testutil"
)

var _ = DescribeNameMigration(
	v3.NameMigration,
	"Policy",
	func(name string) *v3.Policy {
		return &v3.Policy{Key: uuid.New(), Name: name}
	},
	func(e *v3.Policy) string { return e.Name },
)
