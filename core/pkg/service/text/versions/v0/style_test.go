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
	v0 "github.com/synnaxlabs/synnax/pkg/service/text/versions/v0"
	text "github.com/synnaxlabs/x/text/versions/v0"
)

var _ = Describe("Style", func() {
	Describe("Inline", func() {
		It("Should keep the size and the weight", func() {
			s := v0.Style{Name: "Heading", Size: 16, Weight: 600}
			Expect(s.Inline()).To(Equal(v0.FixedRef{Size: 16, Weight: 600}))
		})
	})

	DescribeTable("FromPageLevel",
		func(l text.Level, size, weight int) {
			Expect(v0.FromPageLevel(l)).To(Equal(v0.Ref{
				Variant: v0.FixedRef{Size: uint8(size), Weight: uint16(weight)},
			}))
		},
		Entry("h1", text.LevelH1, 33, 500),
		Entry("h2", text.LevelH2, 27, 500),
		Entry("h3", text.LevelH3, 21, 500),
		Entry("h4", text.LevelH4, 16, 500),
		Entry("h5", text.LevelH5, 14, 450),
		Entry("p", text.LevelP, 13, 400),
		Entry("small", text.LevelSmall, 12, 400),
		Entry("tiny", text.LevelTiny, 11, 400),
		Entry("a level that is not valid", text.Level("h9"), 13, 400),
	)

	DescribeTable("FromCanvasLevel",
		func(l text.Level, size int) {
			Expect(v0.FromCanvasLevel(l)).To(Equal(v0.Ref{
				Variant: v0.FixedRef{Size: uint8(size), Weight: 400},
			}))
		},
		Entry("h1", text.LevelH1, 33),
		Entry("h2", text.LevelH2, 27),
		Entry("h3", text.LevelH3, 21),
		Entry("h4", text.LevelH4, 16),
		Entry("h5", text.LevelH5, 14),
		Entry("p", text.LevelP, 13),
		Entry("small", text.LevelSmall, 12),
		Entry("tiny", text.LevelTiny, 11),
		Entry("a level that is not valid", text.Level("h9"), 13),
	)
})
