// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package checkpoint_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/checkpoint"
	"github.com/synnaxlabs/cesium/internal/state"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("KillsIn", func() {
	kills := []state.Kill{{Key: 2, Segment: 4, Generation: 1}}
	lookup := checkpoint.KillsIn(
		state.Part{ID: 4},
		[]uint32{2, 5, 7},
		[]*state.Channel{
			{Key: 2, Oldest: 3, Newest: 5, Kills: kills},
			{Key: 5, Oldest: 5, Newest: 6, Kills: kills},
			nil,
		},
	)

	It("Should return the kills of a key that the part can hold", func() {
		Expect(MustBeOK(lookup(2))).To(Equal(kills))
	})

	DescribeTable("Should return false for a key that the part cannot hold",
		func(key uint32) {
			found, ok := lookup(key)
			Expect(ok).To(BeFalse())
			Expect(found).To(BeNil())
		},
		Entry("whose part range misses the part", uint32(5)),
		Entry("with no channel", uint32(7)),
		Entry("that is not one of the keys", uint32(6)),
	)
})
