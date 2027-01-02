// Copyright 2027 Synnax Labs, Inc.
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

// sink holds the memory that a spec allocates, so the compiler cannot drop it.
var sink []byte

var _ = Describe("ExpectNoAllocs", func() {
	It("should pass for a function that allocates nothing", func() {
		n := 0
		ExpectNoAllocs(func() { n++ })
	})

	It("should count again when only one count holds allocations", func() {
		calls := 0
		ExpectNoAllocs(func() {
			if calls++; calls <= 11 {
				sink = make([]byte, 64)
			}
		})
		Expect(calls).To(BeNumerically(">", 11))
	})

	It("should fail after three counts for a function that allocates", func() {
		calls := 0
		Expect(InterceptGomegaFailures(func() {
			ExpectNoAllocs(func() {
				calls++
				sink = make([]byte, 64)
			})
		})).To(HaveExactElements(ContainSubstring("to be zero-valued")))
		// Each count makes one call before the ten that it counts.
		Expect(calls).To(Equal(33))
	})
})
