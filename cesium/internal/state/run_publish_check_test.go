// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package state_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/state"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: the publish of Run with no EndReplay", func() {
	It("Should end, so a Load returns before the first request", func() {
		s := MustSucceed(state.Open(config(&appended{}), sample()))
		opened := s.Count()
		run(s)
		// Run publishes the visible state of every key. A Load waits while the count is
		// odd, so the count must be even once that publish ends.
		Eventually(s.Count).Should(BeNumerically(">", opened))
		Eventually(func() uint64 { return s.Count() % 2 }).Should(BeZero())
		chs := make([]*state.Channel, 1)
		Expect(s.Load([]uint32{6}, chs)).To(Equal(s.Count()))
		Expect(chs[0].Key).To(Equal(uint32(6)))
	})
})
