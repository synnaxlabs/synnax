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
	"math"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	v0 "github.com/synnaxlabs/x/curve/versions/v0"
	spatial "github.com/synnaxlabs/x/spatial/versions/v0"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Curve", func() {
	DescribeTable("Should decode over the variant defaults",
		func(in string, expected v0.CurveVariant) {
			var s v0.Curve
			Expect(json.Unmarshal([]byte(in), &s)).To(Succeed())
			Expect(s.Variant).To(Equal(expected))
		},
		Entry("absent slope takes its default",
			`{"type":"linear"}`, v0.LinearCurve{Slope: 1}),
		Entry("explicit slope stays",
			`{"type":"linear","slope":0,"offset":2}`, v0.LinearCurve{Offset: 2}),
		Entry("absent map bounds take their defaults",
			`{"type":"map"}`,
			v0.MapCurve{
				PreScaled: spatial.ClosedBounds{Upper: 1},
				Scaled:    spatial.Endpoints{Upper: 1},
			}),
	)

	DescribeTable("Should validate",
		func(s v0.Curve, valid bool) {
			if valid {
				Expect(s.Validate()).To(Succeed())
			} else {
				Expect(s.Validate()).To(MatchError(validate.ErrValidation))
			}
		},
		Entry("a line", v0.Curve{Variant: v0.LinearCurve{Slope: 2}}, true),
		Entry("a missing variant", v0.Curve{}, false),
		Entry("a non-finite slope",
			v0.Curve{Variant: v0.LinearCurve{Slope: math.NaN()}}, false),
		Entry("a non-finite breakpoint",
			v0.Curve{Variant: v0.TableCurve{
				Breakpoints: []v0.Breakpoint{
					{PreScaled: 0},
					{PreScaled: 1, Scaled: math.Inf(1)},
				},
			}}, false),
		Entry("a table with one breakpoint",
			v0.Curve{Variant: v0.TableCurve{
				Breakpoints: []v0.Breakpoint{{PreScaled: 0}},
			}}, false),
		Entry("a table whose readings do not increase",
			v0.Curve{Variant: v0.TableCurve{
				Breakpoints: []v0.Breakpoint{{PreScaled: 1}, {PreScaled: 1}},
			}}, false),
		Entry("a polynomial with no coefficients",
			v0.Curve{Variant: v0.PolynomialCurve{}}, false),
		Entry("a polynomial with a coefficient",
			v0.Curve{Variant: v0.PolynomialCurve{Coeffs: []float64{0, 1}}}, true),
		Entry("a non-finite coefficient",
			v0.Curve{Variant: v0.PolynomialCurve{
				Coeffs: []float64{0, math.NaN()},
			}}, false),
		Entry("a non-finite reading",
			v0.Curve{Variant: v0.MapCurve{
				PreScaled: spatial.ClosedBounds{Upper: math.Inf(1)},
				Scaled:    spatial.Endpoints{Upper: 1},
			}}, false),
		Entry("a non-finite value",
			v0.Curve{Variant: v0.MapCurve{
				PreScaled: spatial.ClosedBounds{Upper: 1},
				Scaled:    spatial.Endpoints{Upper: math.Inf(1)},
			}}, false),
		Entry("two equal readings",
			v0.Curve{Variant: v0.MapCurve{
				PreScaled: spatial.ClosedBounds{Lower: 1, Upper: 1},
				Scaled:    spatial.Endpoints{Upper: 1},
			}}, false),
		Entry("a value that falls as the reading rises",
			v0.Curve{Variant: v0.MapCurve{
				PreScaled: spatial.ClosedBounds{Upper: 1},
				Scaled:    spatial.Endpoints{Lower: 1},
			}}, true),
	)

	It("Should round-trip a table through JSON", func() {
		s := v0.Curve{Variant: v0.TableCurve{Breakpoints: []v0.Breakpoint{
			{PreScaled: 0, Scaled: 1},
			{PreScaled: 1, Scaled: 3},
		}}}
		var out v0.Curve
		Expect(json.Unmarshal(MustSucceed(json.Marshal(s)), &out)).To(Succeed())
		Expect(out).To(Equal(s))
	})
})
