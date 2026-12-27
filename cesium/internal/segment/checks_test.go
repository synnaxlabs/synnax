// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package segment_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/place"
	"github.com/synnaxlabs/cesium/internal/segment"
)

var _ = Describe("Checks", func() {
	cfg := segment.Config{DB: 7, ID: 3, DataType: 4, Clock: 5}
	const length = 3*segment.BlockSize - 9

	It("Should decode the checks that it encodes", func() {
		sums := []uint32{1, 2, 3}
		Expect(cfg.DecodeChecks(cfg.EncodeChecks(0, sums), length)).
			To(Equal(&segment.Checks{Sums: sums}))
	})

	It(
		"Should take the first block of the checks from the count of their sums",
		func() {
			sums := []uint32{2, 3}
			Expect(cfg.DecodeChecks(cfg.EncodeChecks(1, sums), length)).
				To(Equal(&segment.Checks{From: 1, Sums: sums}))
		},
	)

	It("Should decode the checks of an empty segment", func() {
		Expect(cfg.DecodeChecks(cfg.EncodeChecks(0, nil), 0)).
			To(Equal(&segment.Checks{Sums: []uint32{}}))
	})

	It("Should bind the sum of a block to its segment and its offset", func() {
		p := []byte{1, 2, 3}
		other := cfg
		other.ID = 4
		Expect(cfg.BlockSum(0, p)).ToNot(Equal(other.BlockSum(0, p)))
		Expect(cfg.BlockSum(0, p)).ToNot(Equal(cfg.BlockSum(1, p)))
	})

	DescribeTable("Should refuse a check file that does not hold the checks", func(
		b []byte,
		decoder segment.Config,
		msg string,
	) {
		Expect(decoder.DecodeChecks(b, length)).Error().To(SatisfyAll(
			MatchError(place.ErrCorrupt),
			MatchError(ContainSubstring(msg)),
		))
	},
		Entry("one sum short", cfg.EncodeChecks(0, []uint32{1, 2, 3})[4:], cfg,
			"check file of segment 3 fails its checksum"),
		Entry("sums that start at another block", cfg.EncodeChecks(0, []uint32{2, 3}),
			cfg, "check file of segment 3 fails its checksum"),
		Entry("more sums than blocks", cfg.EncodeChecks(0, []uint32{1, 2, 3, 4}), cfg,
			"check file of segment 3 holds 20 bytes, which do not fit its 3 blocks"),
		Entry("a torn sum", cfg.EncodeChecks(0, []uint32{1, 2, 3})[:15], cfg,
			"check file of segment 3 holds 15 bytes, which do not fit its 3 blocks"),
		Entry("no checksum", []byte{1, 2}, cfg,
			"check file of segment 3 holds 2 bytes, which do not fit its 3 blocks"),
		Entry("a flipped sum", func() []byte {
			b := cfg.EncodeChecks(0, []uint32{1, 2, 3})
			b[0] ^= 1
			return b
		}(), cfg, "check file of segment 3 fails its checksum"),
		Entry("the file of another segment", cfg.EncodeChecks(0, []uint32{1, 2, 3}),
			segment.Config{DB: 7, ID: 4}, "check file of segment 4 fails its checksum"),
	)
})
