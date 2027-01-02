// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package math_test

import (
	stdmath "math"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/x/math"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/types"
)

type key uint16

func narrow[D, S types.Integer](v S) func() (any, error) {
	return func() (any, error) { return math.Narrow[D](v) }
}

var _ = Describe("Narrow", func() {
	DescribeTable("Should convert a value that fits in the target type",
		func(convert func() (any, error), expected any) {
			Expect(MustSucceed(convert())).To(Equal(expected))
		},
		Entry("int zero to uint8", narrow[uint8](0), uint8(0)),
		Entry("int to uint8 max", narrow[uint8](255), uint8(255)),
		Entry("int8 max to uint8", narrow[uint8](int8(127)), uint8(127)),
		Entry("uint8 to int8 max", narrow[int8](uint8(127)), int8(127)),
		Entry("int64 to int8 min", narrow[int8](int64(-128)), int8(-128)),
		Entry("int64 to int8 max", narrow[int8](int64(127)), int8(127)),
		Entry(
			"int64 to uint32 max",
			narrow[uint32](int64(stdmath.MaxUint32)),
			uint32(stdmath.MaxUint32),
		),
		Entry(
			"uint64 to int64 max",
			narrow[int64](uint64(stdmath.MaxInt64)),
			int64(stdmath.MaxInt64),
		),
		Entry(
			"int64 max to uint64",
			narrow[uint64](int64(stdmath.MaxInt64)),
			uint64(stdmath.MaxInt64),
		),
		Entry("int8 min to int64", narrow[int64](int8(-128)), int64(-128)),
		Entry(
			"uint32 max to int",
			narrow[int](uint32(stdmath.MaxUint32)),
			int(stdmath.MaxUint32),
		),
		Entry("int min to int", narrow[int](stdmath.MinInt), stdmath.MinInt),
		Entry("int to a named type", narrow[key](65535), key(65535)),
	)

	DescribeTable("Should return ErrOverflow for a value that does not fit",
		func(convert func() (any, error)) {
			Expect(convert()).Error().To(MatchError(math.ErrOverflow))
		},
		Entry("int past uint8 max", narrow[uint8](256)),
		Entry("negative int to uint8", narrow[uint8](-1)),
		Entry("negative int8 to uint8", narrow[uint8](int8(-1))),
		Entry("uint8 past int8 max", narrow[int8](uint8(128))),
		Entry("uint8 max to int8", narrow[int8](uint8(255))),
		Entry("int64 below int8 min", narrow[int8](int64(-129))),
		Entry("int64 past int8 max", narrow[int8](int64(128))),
		Entry(
			"int64 past uint32 max",
			narrow[uint32](int64(stdmath.MaxUint32)+1),
		),
		Entry(
			"uint64 past int64 max",
			narrow[int64](uint64(stdmath.MaxInt64)+1),
		),
		Entry("uint64 max to int64", narrow[int64](uint64(stdmath.MaxUint64))),
		Entry("int64 min to uint64", narrow[uint64](int64(stdmath.MinInt64))),
		Entry("negative int64 to uint64", narrow[uint64](int64(-1))),
		Entry("uint64 max to int", narrow[int](uint64(stdmath.MaxUint64))),
		Entry("negative int to uint", narrow[uint](-1)),
		Entry("int past a named type", narrow[key](65536)),
	)

	It("Should name the value and the target type in the error", func() {
		Expect(math.Narrow[uint8](300)).Error().
			To(MatchError(ContainSubstring("300 does not fit in uint8")))
	})
})

var _ = Describe("MustNarrow", func() {
	It("Should convert a value that fits in the target type", func() {
		Expect(math.MustNarrow[int8](int64(-128))).To(Equal(int8(-128)))
	})

	It("Should panic with ErrOverflow for a value that does not fit", func() {
		Expect(func() { math.MustNarrow[uint32](-1) }).To(PanicWith(SatisfyAll(
			MatchError(math.ErrOverflow),
			MatchError(ContainSubstring("-1 does not fit in uint32")),
		)))
	})
})

var _ = Describe("Reinterpret", func() {
	DescribeTable("Should keep the bits of a value",
		func(convert func() any, expected any) {
			Expect(convert()).To(Equal(expected))
		},
		Entry(
			"negative int32 to uint32",
			func() any { return math.Reinterpret[uint32](int32(-1)) },
			uint32(stdmath.MaxUint32),
		),
		Entry(
			"uint32 max to int32",
			func() any { return math.Reinterpret[int32](uint32(stdmath.MaxUint32)) },
			int32(-1),
		),
		Entry(
			"int64 min to uint64",
			func() any { return math.Reinterpret[uint64](int64(stdmath.MinInt64)) },
			uint64(1)<<63,
		),
		Entry(
			"uint64 high bit to int64",
			func() any { return math.Reinterpret[int64](uint64(1) << 63) },
			int64(stdmath.MinInt64),
		),
		Entry(
			"int8 min to uint8",
			func() any { return math.Reinterpret[uint8](int8(-128)) },
			uint8(128),
		),
		Entry(
			"uint16 to a wider int64",
			func() any { return math.Reinterpret[int64](uint16(65535)) },
			int64(65535),
		),
	)

	It("Should panic with ErrOverflow when the target type drops bits", func() {
		Expect(func() { math.Reinterpret[uint8](int64(256)) }).To(PanicWith(SatisfyAll(
			MatchError(math.ErrOverflow),
			MatchError(ContainSubstring("256 does not fit in uint8")),
		)))
	})
})
