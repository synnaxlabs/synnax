// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package read_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/read"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/telem"
)

var _ = Describe("TimeSplit", func() {
	// Two pointers of 10 samples of 8 bytes each, a sample at each stamp from 10 to 19
	// and from 30 to 39.
	pointers := state.NewPointers(
		state.Pointer{First: 10, Last: 19, Length: 80, Samples: 10},
		state.Pointer{First: 30, Last: 39, Offset: 80, Length: 80, Samples: 10},
	)
	DescribeTable("LeftEnd should return the offset after the last sample not counted",
		func(want int64, counted ...telem.TimeRange) {
			Expect(read.NewTimeSplit(counted, nil).LeftEnd(pointers)).To(Equal(want))
		},
		Entry("with none counted", int64(160)),
		Entry("with the end counted", int64(120), telem.TimeRange{Start: 35, End: 40}),
		Entry("with the last pointer counted", int64(80),
			telem.TimeRange{Start: 25, End: 50}),
		Entry("with only the middle counted", int64(160),
			telem.TimeRange{Start: 15, End: 35}),
		Entry("with several ranges counted", int64(40),
			telem.TimeRange{Start: 30, End: 40}, telem.TimeRange{Start: 15, End: 20}),
		Entry("with all counted", int64(0), telem.TimeRange{Start: 0, End: 50}),
	)

	It("LeftEnd should return zero for no pointers", func() {
		Expect(read.NewTimeSplit(nil, nil).LeftEnd(state.Pointers{})).To(BeZero())
	})
})
