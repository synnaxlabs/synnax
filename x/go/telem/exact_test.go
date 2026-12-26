// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package telem_test

import (
	"math"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("ConvertExact", func() {
	DescribeTable("Should convert a series whose samples the data type holds exactly",
		func(s telem.Series, dt telem.DataType, expected telem.Series) {
			Expect(MustSucceed(telem.ConvertExact(s, dt))).To(MatchSeries(expected))
		},
		Entry("whole floats to int32",
			telem.NewSeriesV[float32](2, -3),
			telem.Int32T,
			telem.NewSeriesV[int32](2, -3),
		),
		Entry("int64 to float64 below 2^53",
			telem.NewSeriesV[int64](1<<53, -7),
			telem.Float64T,
			telem.NewSeriesV[float64](1<<53, -7),
		),
		Entry("uint32 to float32 with 24 significant bits",
			telem.NewSeriesV[uint32](1<<24-1),
			telem.Float32T,
			telem.NewSeriesV[float32](1<<24-1),
		),
		Entry("0 and 1 to boolean",
			telem.NewSeriesV(0.0, 1.0),
			telem.BooleanT,
			telem.NewSeriesV(false, true),
		),
		Entry("float64 to float32, rounding",
			telem.NewSeriesV(0.1),
			telem.Float32T,
			telem.NewSeriesV[float32](0.1),
		),
		Entry("int64 to int8",
			telem.NewSeriesV[int64](-8),
			telem.Int8T,
			telem.NewSeriesV[int8](-8),
		),
		Entry("the same data type",
			telem.NewSeriesV(1.5),
			telem.Float64T,
			telem.NewSeriesV(1.5),
		),
	)

	DescribeTable("Should refuse the first sample that the conversion would change",
		func(s telem.Series, dt telem.DataType, msg string) {
			Expect(telem.ConvertExact(s, dt)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(msg),
			))
		},
		Entry(
			"a float with a fraction for an integer type",
			telem.NewSeriesV[float32](2, 1.5),
			telem.Int32T,
			"value 1.5 of a float32 series is not a whole number, so int32 cannot hold it",
		),
		Entry("a float other than 0 or 1 for a boolean",
			telem.NewSeriesV(2.0),
			telem.BooleanT,
			"value 2 of a float64 series is not 0 or 1, so boolean cannot hold it",
		),
		Entry("a signed integer with more significant bits than a float64 holds",
			telem.NewSeriesV[int64](-(1<<53+1)),
			telem.Float64T,
			"value -9007199254740993 of an int64 series has too many significant "+
				"bits, so float64 cannot hold it",
		),
		Entry("an unsigned integer with more significant bits than a float32 holds",
			telem.NewSeriesV[uint32](1<<24+1),
			telem.Float32T,
			"value 16777217 of a uint32 series has too many significant bits, so "+
				"float32 cannot hold it",
		),
		Entry("an integer other than 0 or 1 for a boolean",
			telem.NewSeriesV[uint8](2),
			telem.BooleanT,
			"value 2 of a uint8 series is not 0 or 1, so boolean cannot hold it",
		),
	)

	It("Should return the error of Convert for a NaN for an integer type", func() {
		Expect(telem.ConvertExact(telem.NewSeriesV(math.NaN()), telem.Int32T)).
			Error().
			To(MatchError("value NaN of a float64 series is out of range of int32"))
	})

	It("Should return the error of Convert for text", func() {
		Expect(telem.ConvertExact(telem.NewSeriesV("a"), telem.Float32T)).Error().
			To(MatchError("cannot convert a string series to float32"))
	})
})
