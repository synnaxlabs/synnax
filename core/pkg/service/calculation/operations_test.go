// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package calculation_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Channel operations", func() {
	DescribeTable("Should keep no duration for a channel duration of 0 or less", func(
		duration telem.TimeSpan,
	) {
		ops := MustSucceed(calculation.FromChannelOperations([]channel.Operation{
			{Type: channel.OperationTypeAvg, Duration: duration},
		}))
		Expect(ops).To(Equal([]calculation.Operation{
			{Variant: calculation.AvgOperation{}},
		}))
	},
		Entry("zero", telem.TimeSpan(0)),
		Entry("negative", -telem.Second),
	)

	It("Should keep a positive channel duration", func() {
		ops := MustSucceed(calculation.FromChannelOperations([]channel.Operation{
			{Type: channel.OperationTypeMax, Duration: telem.Second},
		}))
		Expect(ops).To(Equal([]calculation.Operation{{
			Variant: calculation.MaxOperation{
				Window: calculation.Window{Duration: new(telem.Second)},
			},
		}}))
	})

	It("Should give a window with no duration a channel duration of 0", func() {
		Expect(calculation.ToChannelOperations([]calculation.Operation{
			{Variant: calculation.MinOperation{}},
			{Variant: calculation.AvgOperation{
				Window: calculation.Window{Duration: new(telem.Second)},
			}},
		})).To(Equal([]channel.Operation{
			{Type: channel.OperationTypeMin},
			{Type: channel.OperationTypeAvg, Duration: telem.Second},
		}))
	})
})
