// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v4_test

import (
	"math"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	v4 "github.com/synnaxlabs/synnax/pkg/service/labjack/versions/v4"
	task "github.com/synnaxlabs/synnax/pkg/service/task/versions/v2"
)

var _ = Describe("AnalogReadChannel", func() {
	analog := func(rng float64) v4.AnalogReadChannel {
		return v4.AnalogReadChannel{
			BaseReadChannel: v4.BaseReadChannel{Key: "ai", Port: "AIN0"},
			Range:           rng,
			Scale:           task.Scale{Variant: task.NoneScale{}},
		}
	}

	It("Should accept a positive, finite range", func() {
		Expect(analog(10).Validate()).To(Succeed())
	})

	DescribeTable("Should reject a range that is not positive and finite",
		func(rng float64) {
			Expect(analog(rng).Validate()).To(MatchError(ContainSubstring("range")))
		},
		Entry("zero", 0.0),
		Entry("negative", -1.0),
		Entry("NaN", math.NaN()),
		Entry("infinite", math.Inf(1)),
	)
})
