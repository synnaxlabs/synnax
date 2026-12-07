// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package json_test

import (
	"fmt"
	"math"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	xjson "github.com/synnaxlabs/x/json"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("ParseNumber", func() {
	DescribeTable("Should hold a number as an integer only when it is one exactly",
		func(text string, i *int64, u *uint64, f float64) {
			n := MustSucceed(xjson.ParseNumber([]byte(text)))
			v, ok := n.Int64()
			Expect(ok).To(Equal(i != nil))
			Expect(v).To(Equal(lo.FromPtr(i)))
			w, ok := n.Uint64()
			Expect(ok).To(Equal(u != nil))
			Expect(w).To(Equal(lo.FromPtr(u)))
			Expect(n.Float64()).To(Equal(f))
		},
		Entry("a small integer", "3", new(int64(3)), new(uint64(3)), 3.0),
		Entry("a whole decimal", "3.0", new(int64(3)), new(uint64(3)), 3.0),
		Entry("a negative integer", "-3", new(int64(-3)), nil, -3.0),
		Entry("an integer past the precision of a float", "9007199254740993",
			new(int64(past2To53)), new(uint64(past2To53)), 9007199254740992.0),
		Entry("a fraction that a float rounds away", "9007199254740993.5", nil, nil,
			9007199254740994.0),
		Entry("an integer past an int64", "18446744073709551615", nil,
			new(uint64(math.MaxUint64)), 18446744073709551615.0),
		Entry("the smallest int64", "-9223372036854775808", new(int64(math.MinInt64)),
			nil, -9223372036854775808.0),
		Entry("an integer below an int64", "-9223372036854775809", nil, nil,
			-9223372036854775808.0),
		Entry("an integer past a uint64", "1e20", nil, nil, 1e20),
		Entry("negative zero", "-0.0", new(int64(0)), new(uint64(0)),
			math.Copysign(0, -1)),
		Entry("a fraction", "2.5", nil, nil, 2.5),
		Entry("an integer negative zero", "-0", new(int64(0)), new(uint64(0)), 0.0),
		Entry("a whole number with an exponent", "25e-1", nil, nil, 2.5),
		Entry("a decimal of several digits", "1234.5678", nil, nil, 1234.5678),
		Entry("the largest exact power of ten", "1e22", nil, nil, 1e22),
		Entry("a power of ten past the exact ones", "1e23", nil, nil, 1e23),
		Entry("a fraction past the exact powers of ten", "1e-23", nil, nil, 1e-23),
		Entry("more digits than a float holds", "0.30000000000000000001", nil, nil,
			0.3),
		Entry("a number below the smallest float", "1e-400", nil, nil, 0.0),
		Entry("the smallest exponent", "1e-1048576", nil, nil, 0.0),
	)

	DescribeTable("Should reject text that is not a number",
		func(text, message string) {
			Expect(xjson.ParseNumber([]byte(text))).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(message)),
			))
		},
		Entry("a word", "x", `invalid number "x"`),
		Entry("a sign alone", "-", `invalid number "-"`),
		Entry("a point alone", ".", `invalid number "."`),
		Entry("two points", "1.2.3", `invalid number "1.2.3"`),
		Entry("an exponent with no digits", "1e", `invalid number "1e"`),
		Entry("a number past a float64", "1e999", `invalid number "1e999"`),
		Entry("an exponent past 2^20", "1e1048577", `invalid number "1e1048577"`),
		Entry("an exponent below -2^20", "1e-1048577", `invalid number "1e-1048577"`),
		Entry("zero with an exponent past 2^20", "0e1048577",
			`invalid number "0e1048577"`),
	)
})

var _ = Describe("ParseFloat64", func() {
	DescribeTable("Should parse a decimal number as the nearest float64",
		func(text string, expected float64) {
			v := MustSucceed(xjson.ParseFloat64([]byte(text)))
			Expect(math.Float64bits(v)).To(Equal(math.Float64bits(expected)))
		},
		Entry("a decimal", "-122.41941550000", -122.4194155),
		Entry("an exponent", "1e3", 1000.0),
		Entry("a leading point", ".5", 0.5),
		Entry("a plus sign", "+7", 7.0),
		Entry("an integer past a uint64", "18446744073709551617",
			18446744073709551616.0),
		Entry("a number below the smallest float", "1e-400", 0.0),
		Entry("an integer negative zero", "-0", math.Copysign(0, -1)),
	)
	DescribeTable("Should reject text that is not a decimal number",
		func(text string) {
			Expect(xjson.ParseFloat64([]byte(text))).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(fmt.Sprintf("invalid number %q: validation error", text)),
			))
		},
		Entry("empty text", ""),
		Entry("nan", "nan"),
		Entry("inf", "inf"),
		Entry("a hex number", "0x10"),
		Entry("a number past a float64", "1e999"),
		Entry("two points", "1.2.3"),
		Entry("a leading space", " 1"),
		Entry("an exponent below -2^20", "1e-1048577"),
	)
})

var _ = Describe("AppendFloat", func() {
	DescribeTable("Should append the shortest JSON number that round trips",
		func(v float64, expected string) {
			Expect(xjson.AppendFloat([]byte("x"), v)).To(Equal([]byte("x" + expected)))
		},
		Entry("a whole number", 40.0, "40"),
		Entry("a fraction", 0.1, "0.1"),
		Entry("a large number", 1e21, "1e+21"),
		Entry("a small number", 1e-9, "1e-9"),
	)

	DescribeTable(
		"Should reject a float that JSON cannot hold",
		func(v float64, expected string) {
			Expect(xjson.AppendFloat(nil, v)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(expected),
			))
		},
		Entry("NaN", math.NaN(), "NaN is not a JSON number: validation error"),
		Entry("infinity", math.Inf(1),
			"Infinity is not a JSON number: validation error"),
	)
})
