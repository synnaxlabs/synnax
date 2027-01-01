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

	v6 "github.com/synnaxlabs/synnax/pkg/service/log/versions/v6"
	. "github.com/synnaxlabs/synnax/pkg/service/testutil"
	"github.com/synnaxlabs/x/defaults"
)

var _ = DescribeNameMigration(
	v6.NameMigration,
	"Log",
	func(name string) *v6.Log {
		return new(defaults.Fill(v6.Log{Key: uuid.New(), Name: name}))
	},
	func(e *v6.Log) string { return e.Name },
)
