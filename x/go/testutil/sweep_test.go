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
	. "github.com/onsi/gomega"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Sweep", func() {
	DescribeTable("Should return the size that the environment asks for",
		func(value string, want int) {
			GinkgoT().Setenv("SYNNAX_TEST_FULL_SWEEP", value)
			Expect(Sweep(8, 32)).To(Equal(want))
		},
		Entry("no value", "", 8),
		Entry("false", "false", 8),
		Entry("true", "true", 32),
		Entry("1", "1", 32),
		Entry("TRUE", "TRUE", 32),
		Entry("0", "0", 8),
	)

	It("Should panic on a value that is not a boolean", func() {
		GinkgoT().Setenv("SYNNAX_TEST_FULL_SWEEP", "yes")
		Expect(func() { Sweep(8, 32) }).To(PanicWith(ContainSubstring(
			"SYNNAX_TEST_FULL_SWEEP",
		)))
	})
})
