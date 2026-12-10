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
	"runtime"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Fault", func() {
	Describe("HardwareFault", func() {
		It("Should be the runtime error of a nil pointer dereference", func() {
			var rErr runtime.Error = HardwareFault
			Expect(rErr).To(MatchError(
				"runtime error: invalid memory address or nil pointer dereference",
			))
		})
	})

	Describe("ExitRecorder", func() {
		It("Should record the exits of a guard that checks as Windows", func() {
			exits := &ExitRecorder{}
			exits.Guard("windows").Check(HardwareFault)
			exits.Guard("windows").Check(HardwareFault)
			Expect(exits.Codes()).To(Equal([]int{2, 2}))
		})

		It("Should record no exit for a guard that checks as Linux", func() {
			exits := &ExitRecorder{}
			exits.Guard("linux").Check(HardwareFault)
			Expect(exits.Codes()).To(BeEmpty())
		})
	})
})
