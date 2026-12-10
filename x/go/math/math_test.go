// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package math_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/x/math"
)

var _ = Describe("Math", func() {
	Describe("MaxUint Constants", func() {
		It("Should define correct MaxUint20", func() {
			// MaxUint20 = 2^20 - 1 = 1048575
			Expect(math.MaxUint20).To(BeEquivalentTo(1048575))
		})

		It("Should define correct MaxUint12", func() {
			// MaxUint12 = 2^12 - 1 = 4095
			Expect(math.MaxUint12).To(BeEquivalentTo(4095))
		})
	})
})
