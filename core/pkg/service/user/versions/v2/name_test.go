// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v2_test

import (
	"uuid"

	. "github.com/synnaxlabs/synnax/pkg/service/testutil"
	v2 "github.com/synnaxlabs/synnax/pkg/service/user/versions/v2"
)

var _ = DescribeNameMigration(
	v2.NameMigration,
	"User",
	func(name string) *v2.User {
		return &v2.User{Key: uuid.New(), Name: name}
	},
	func(e *v2.User) string { return e.Name },
)
