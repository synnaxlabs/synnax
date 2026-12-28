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
	"math"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	v0 "github.com/synnaxlabs/synnax/pkg/service/scale/versions/v0"
	task "github.com/synnaxlabs/synnax/pkg/service/task/versions/v2"
	curve "github.com/synnaxlabs/x/curve/versions/v0"
	spatial "github.com/synnaxlabs/x/spatial/versions/v0"
)

var _ = Describe("InlineList", func() {
	DescribeTable("Should hold nothing for a channel with no scaling",
		func(old task.Scale) {
			var l v0.InlineList
			l.Add("a", old)
			Expect(l.OrNil()).To(BeNil())
		},
		Entry("no scale", task.Scale{}),
		Entry("the none scale", task.Scale{Variant: task.NoneScale{}}),
	)

	DescribeTable("Should hold the curve that gives the same values",
		func(old task.ScaleVariant, expected curve.CurveVariant) {
			var l v0.InlineList
			l.Add("a", task.Scale{Variant: old})
			Expect(l.OrNil()).To(HaveValue(Equal(v0.InlineList{Scales: []v0.Inline{
				{Channel: "a", Curve: &curve.Curve{Variant: expected}},
			}})))
		},
		Entry("a line",
			task.LinearScale{Slope: 2.5, Offset: -1},
			curve.LinearCurve{Slope: 2.5, Offset: -1},
		),
		Entry("a map",
			task.MapScale{
				PreScaledMin: 0.5, PreScaledMax: 4.5, ScaledMin: 0, ScaledMax: 500,
			},
			curve.MapCurve{
				PreScaled: spatial.ClosedBounds{Lower: 0.5, Upper: 4.5},
				Scaled:    spatial.Endpoints{Lower: 0, Upper: 500},
			},
		),
		Entry("a map whose readings fall, with both pairs turned around",
			task.MapScale{
				PreScaledMin: 4.5, PreScaledMax: 0.5, ScaledMin: 0, ScaledMax: 500,
			},
			curve.MapCurve{
				PreScaled: spatial.ClosedBounds{Lower: 0.5, Upper: 4.5},
				Scaled:    spatial.Endpoints{Lower: 500, Upper: 0},
			},
		),
		Entry("a polynomial",
			task.PolynomialScale{Coeffs: []float64{1, 2, 3}},
			curve.PolynomialCurve{Coeffs: []curve.Coefficient{1, 2, 3}},
		),
		Entry("a table",
			task.TableScale{
				PreScaledVals: []float64{0, 1, 2}, ScaledVals: []float64{0, 10, 40},
			},
			curve.TableCurve{Breakpoints: []curve.Breakpoint{
				{PreScaled: 0, Scaled: 0},
				{PreScaled: 1, Scaled: 10},
				{PreScaled: 2, Scaled: 40},
			}},
		),
		Entry("a table out of order, sorted by reading",
			task.TableScale{
				PreScaledVals: []float64{2, 0, 1}, ScaledVals: []float64{40, 0, 10},
			},
			curve.TableCurve{Breakpoints: []curve.Breakpoint{
				{PreScaled: 0, Scaled: 0},
				{PreScaled: 1, Scaled: 10},
				{PreScaled: 2, Scaled: 40},
			}},
		),
	)

	DescribeTable("Should hold no curve for a scale that was not finished",
		func(old task.ScaleVariant) {
			var l v0.InlineList
			l.Add("a", task.Scale{Variant: old})
			Expect(l.OrNil()).To(HaveValue(Equal(v0.InlineList{Scales: []v0.Inline{
				{Channel: "a"},
			}})))
		},
		Entry("a map with two equal readings", task.MapScale{ScaledMax: 500}),
		Entry("a polynomial with no coefficients", task.PolynomialScale{}),
		Entry("a table with no points", task.TableScale{}),
		Entry("a table with one point", task.TableScale{
			PreScaledVals: []float64{1}, ScaledVals: []float64{10},
		}),
		Entry("a table with more readings than values", task.TableScale{
			PreScaledVals: []float64{0, 1, 2}, ScaledVals: []float64{0, 10},
		}),
		Entry("a table that repeats a reading", task.TableScale{
			PreScaledVals: []float64{1, 1}, ScaledVals: []float64{0, 10},
		}),
		Entry("a slope that is not a number", task.LinearScale{Slope: math.NaN()}),
	)
})
