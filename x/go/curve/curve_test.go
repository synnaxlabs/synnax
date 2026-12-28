// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package curve_test

import (
	"encoding/json/v2"
	"math"
	"os"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/x/curve"
	. "github.com/synnaxlabs/x/testutil"
)

// sample is a number of the shared test values, which hold NaN as null.
func sample(v *float64, _ int) float64 {
	if v == nil {
		return math.NaN()
	}
	return *v
}

var _ = Describe("Evaluate", func() {
	It("Should give the shared test values of each curve", func() {
		var cases []struct {
			Name     string      `json:"name"`
			Curve    curve.Curve `json:"curve"`
			Readings []*float64  `json:"readings"`
			Values   []*float64  `json:"values"`
		}
		Expect(json.Unmarshal(
			MustSucceed(os.ReadFile("../../testdata/curve/values.json")),
			&cases,
		)).To(Succeed())
		Expect(cases).ToNot(BeEmpty())
		for _, c := range cases {
			Expect(c.Curve.Validate()).To(Succeed(), c.Name)
			got := lo.Map(c.Readings, sample)
			curve.Evaluate(c.Curve, got)
			want := lo.Map(c.Values, sample)
			Expect(got).To(HaveLen(len(want)), c.Name)
			for i, w := range want {
				if math.IsNaN(w) {
					Expect(math.IsNaN(got[i])).To(BeTrue(), "%s at %d", c.Name, i)
				} else {
					Expect(
						got[i],
					).To(BeNumerically("~", w, 1e-9), "%s at %d", c.Name, i)
				}
			}
		}
	})

	It("Should panic on a curve with no variant", func() {
		Expect(func() { curve.Evaluate(curve.Curve{}, []float64{1}) }).
			To(PanicWith(ContainSubstring("curve has no variant")))
	})
})
