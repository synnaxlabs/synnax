// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package testutil_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/synnaxlabs/oracle/testutil"
)

type dependentPlugin struct{ mockPlugin }

func (*dependentPlugin) Name() string       { return "dependent" }
func (*dependentPlugin) Domains() []string  { return []string{"go", "ts"} }
func (*dependentPlugin) Requires() []string { return []string{"go/types"} }

var _ = Describe("DescribePlugin", func() {
	Context("Plugin with no dependencies", func() {
		DescribePlugin(&mockPlugin{}, "mock", []string{"go"}, nil)
	})

	Context("Plugin with dependencies", func() {
		DescribePlugin(
			&dependentPlugin{},
			"dependent",
			[]string{"go", "ts"},
			[]string{"go/types"},
		)
	})
})
