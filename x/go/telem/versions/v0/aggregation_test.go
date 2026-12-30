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
	v0 "github.com/synnaxlabs/x/telem/versions/v0"
)

var _ = Describe("Aggregation", func() {
	DescribeTable(
		"PointsPerGroup should return the points that each group emits",
		func(aggregation v0.Aggregation, expected int64) {
			Expect(aggregation.PointsPerGroup()).To(Equal(expected))
		},
		Entry("min/max", v0.AggregationMinMax, int64(2)),
		Entry("average", v0.AggregationAverage, int64(1)),
		Entry("decimate", v0.AggregationDecimate, int64(1)),
	)
})
