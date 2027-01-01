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

	v4 "github.com/synnaxlabs/synnax/pkg/service/project/versions/v4"
	. "github.com/synnaxlabs/synnax/pkg/service/testutil"
)

var _ = DescribeNameMigration(
	v4.NameMigration,
	"Project",
	func(name string) *v4.Project {
		return &v4.Project{Key: uuid.New(), Name: name}
	},
	func(e *v4.Project) string { return e.Name },
)
