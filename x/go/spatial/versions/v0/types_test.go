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
	"encoding/json/v2"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/x/patch"
	v0 "github.com/synnaxlabs/x/spatial/versions/v0"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
	"github.com/vmihailenco/msgpack/v5"
)

var _ = Describe("Viewport", func() {
	DescribeTable("Should decode over the schema defaults",
		func(in map[string]any, expected v0.Viewport) {
			var fromJSON, fromMsgpack v0.Viewport
			Expect(json.Unmarshal(MustSucceed(json.Marshal(in)), &fromJSON)).
				To(Succeed())
			Expect(fromJSON).To(Equal(expected))
			Expect(msgpack.Unmarshal(MustSucceed(msgpack.Marshal(in)), &fromMsgpack)).
				To(Succeed())
			Expect(fromMsgpack).To(Equal(expected))
		},
		Entry("absent zoom takes its default", map[string]any{}, v0.Viewport{Zoom: 1}),
		Entry(
			"explicit zero zoom stays",
			map[string]any{"zoom": 0},
			v0.Viewport{Zoom: 0},
		),
		Entry(
			"explicit zoom stays",
			map[string]any{"zoom": 2, "position": map[string]any{"x": 3}},
			v0.Viewport{Zoom: 2, Position: v0.XY{X: 3}},
		),
	)

	It("Should merge the input into a value that already holds data", func() {
		vp := v0.Viewport{Zoom: 3, Position: v0.XY{X: 4}}
		Expect(json.Unmarshal([]byte(`{"position":{"y":5}}`), &vp)).To(Succeed())
		Expect(vp).To(Equal(v0.Viewport{Zoom: 3, Position: v0.XY{X: 4, Y: 5}}))
	})
})

var _ = Describe("StickyXY", func() {
	It("Should keep a supplied struct member and default an absent one", func() {
		var s v0.StickyXY
		Expect(json.Unmarshal(
			[]byte(`{"x":5,"root":{"x":"right","y":"bottom"}}`),
			&s,
		)).To(Succeed())
		Expect(s).To(Equal(v0.StickyXY{
			X:     5,
			Root:  v0.CornerLocation{X: v0.XLocationRight, Y: v0.YLocationBottom},
			Units: v0.StickyUnits{X: v0.StickyUnitPx, Y: v0.StickyUnitPx},
		}))
	})
})

var _ = Describe("Bounds", func() {
	DescribeTable("Should change one end through a path",
		func(end string, expected v0.Bounds) {
			Expect(patch.Apply(v0.Bounds{Lower: 1, Upper: 5}, patch.Set{
				Path:  []string{end},
				Value: float64(3),
			})).To(Equal(expected))
		},
		Entry("lower", "lower", v0.Bounds{Lower: 3, Upper: 5}),
		Entry("upper", "upper", v0.Bounds{Lower: 1, Upper: 3}),
	)

	It("Should refuse a path to a field it lacks", func() {
		Expect(patch.Apply(v0.Bounds{Lower: 1, Upper: 5}, patch.Set{
			Path:  []string{"middle"},
			Value: float64(3),
		})).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("middle")),
		))
	})
})

var _ = Describe("ClosedBounds", func() {
	DescribeTable("Should change one end through a path",
		func(end string, expected v0.ClosedBounds) {
			Expect(patch.Apply(v0.ClosedBounds{Lower: 1, Upper: 5}, patch.Set{
				Path:  []string{end},
				Value: float64(3),
			})).To(Equal(expected))
		},
		Entry("lower", "lower", v0.ClosedBounds{Lower: 3, Upper: 5}),
		Entry("upper", "upper", v0.ClosedBounds{Lower: 1, Upper: 3}),
	)

	It("Should refuse a path to a field it lacks", func() {
		Expect(patch.Apply(v0.ClosedBounds{Lower: 1, Upper: 5}, patch.Set{
			Path:  []string{"middle"},
			Value: float64(3),
		})).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("middle")),
		))
	})

	It("Should accept a lower below the upper", func() {
		Expect(v0.ClosedBounds{Lower: -10, Upper: 10}.Validate()).To(Succeed())
	})

	DescribeTable("Should reject a lower that is not below the upper",
		func(b v0.ClosedBounds) {
			Expect(b.Validate()).To(MatchError(validate.ErrValidation))
		},
		Entry("equal ends", v0.ClosedBounds{Lower: 1, Upper: 1}),
		Entry("reversed ends", v0.ClosedBounds{Lower: 5, Upper: -5}),
	)
})
