// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v0_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	vis "github.com/synnaxlabs/synnax/pkg/service/vis/versions/v0"
	telem "github.com/synnaxlabs/x/telem/versions/v0"
)

var _ = Describe("MigrateStalenessTimeout", func() {
	DescribeTable("Should raise only the old default",
		func(old, expected telem.TimeSpan) {
			Expect(vis.MigrateStalenessTimeout(old)).To(Equal(expected))
		},
		Entry("the old default", 5*telem.Second, 30*telem.Second),
		Entry("just under the old default", 5*telem.Second-1, 5*telem.Second-1),
		Entry("just over the old default", 5*telem.Second+1, 5*telem.Second+1),
		Entry("a shorter timeout", telem.Second, telem.Second),
		Entry("a longer timeout", 10*telem.Second, 10*telem.Second),
		Entry("the new default", 30*telem.Second, 30*telem.Second),
	)
})
