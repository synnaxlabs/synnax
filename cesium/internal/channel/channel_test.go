// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package channel_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Channel", func() {
	Describe("String", func() {
		It("Should return the key of the channel", func() {
			c := channel.Channel{Key: 1}
			Expect(c.String()).To(Equal("<1>"))
		})
	})

	DescribeTable("Clock", func(ch channel.Channel, clock channel.Key) {
		Expect(ch.Clock()).To(Equal(clock))
	},
		Entry("index", channel.Channel{Key: 1, IsIndex: true}, channel.Key(1)),
		Entry("data channel", channel.Channel{Key: 2, Index: 1}, channel.Key(1)),
	)

	Describe("ValidateSeries", func() {
		It(
			"Should return an error if the series data type does not match the channel data type",
			func() {
				c := channel.Channel{Key: 1, DataType: telem.Int64T}
				s := telem.NewSeriesV[float64](1, 2, 3)
				Expect(c.ValidateSeries(s)).To(
					And(
						MatchError(
							ContainSubstring(
								"invalid data type, expected int64, got float64",
							),
						),
						MatchError(validate.ErrValidation),
					),
				)
			},
		)
		It("Should allow int64 series to pass as timestamps", func() {
			c := channel.Channel{Key: 1, DataType: telem.TimestampT}
			s := telem.NewSeriesV[int64](1, 2, 3)
			Expect(c.ValidateSeries(s)).To(Succeed())
		})
		It("Should allow timestamps to pass as int64", func() {
			c := channel.Channel{Key: 1, DataType: telem.Int64T}
			s := telem.NewSeriesV[telem.TimeStamp](1, 2, 3)
			Expect(c.ValidateSeries(s)).To(Succeed())
		})
	})
	DescribeTable("Validation", func(substring string, ch channel.Channel) {
		Expect(ch.Validate()).To(MatchError(ContainSubstring(substring)))
	},
		Entry("ChannelKey has no datatype",
			"data_type: required",
			cesium.Channel{Key: 9990, IsIndex: true},
		),
		Entry(
			"ChannelKey IsIndex - Non Int64 Series Variant",
			"data_type: index channel must be of type timestamp",
			cesium.Channel{
				Key:      9993,
				IsIndex:  true,
				DataType: telem.Float32T,
			},
		),
		Entry(
			"ChannelKey IsIndex - LocalIndex non-zero",
			"index: index channel cannot be indexed by another channel",
			cesium.Channel{
				Key:      9995,
				IsIndex:  true,
				Index:    500,
				DataType: telem.TimestampT,
			},
		),
		Entry("ChannelKey has no index",
			"index: non-indexed channel must have an index",
			cesium.Channel{Key: 9998, DataType: telem.Float32T},
		),
		Entry(
			"Virtual channel has an index",
			"index: virtual channel cannot be indexed",
			cesium.Channel{
				Key:      9998,
				Virtual:  true,
				Index:    123,
				DataType: telem.Float32T,
			},
		),
		Entry(
			"Virtual channel is an index",
			"is_index: virtual channel cannot be an index",
			cesium.Channel{
				Key:      9998,
				Virtual:  true,
				IsIndex:  true,
				DataType: telem.TimestampT,
			},
		),
	)
})
