// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package defaults_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/x/defaults"
)

var _ = Describe("AtMost", func() {
	positive := func(v float64) bool { return v > 0 }

	DescribeTable(
		"Fill",
		func(setLow, setHigh *float64, wantLow, wantHigh float64) {
			low, high := 5.0, 10.0
			pair := defaults.UnsetAtMost(&low, &high)
			if setLow != nil {
				low = *setLow
			}
			if setHigh != nil {
				high = *setHigh
			}
			pair.Fill(positive)
			Expect(low).To(Equal(wantLow))
			Expect(high).To(Equal(wantHigh))
		},
		Entry("Should keep both defaults when neither is set", nil, nil, 5.0, 10.0),
		Entry(
			"Should lower the low default to the high value",
			nil,
			new(2.0),
			2.0,
			2.0,
		),
		Entry("Should keep a low default that fits", nil, new(100.0), 5.0, 100.0),
		Entry(
			"Should raise the high default to the low value",
			new(50.0),
			nil,
			50.0,
			50.0,
		),
		Entry("Should keep a high default that fits", new(1.0), nil, 1.0, 10.0),
		Entry(
			"Should keep both values when both are set",
			new(40.0),
			new(2.0),
			40.0,
			2.0,
		),
		Entry("Should keep the default beside a value that is not valid",
			nil, new(-1.0), 5.0, -1.0),
	)

	It("Should do nothing as a zero value", func() {
		Expect(func() { defaults.AtMost[float64]{}.Fill(positive) }).ToNot(Panic())
	})
})
