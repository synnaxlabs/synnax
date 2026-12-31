// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package zyn_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
	"github.com/synnaxlabs/x/zyn"
)

func numberTest[V any](data V) func() {
	return func() {
		var dest V
		ExpectWithOffset(1, zyn.Number().Parse(data, &dest)).To(Succeed())
		Expect(dest).To(Equal(data))
	}
}

var _ = Describe("Number", func() {
	Describe("Basic Parsing", func() {
		Specify("float64", numberTest[float64](12))
		Specify("float32", numberTest[float32](12))
		Specify("int", numberTest(12))
		Specify("int8", numberTest[int8](12))
		Specify("int16", numberTest[int16](12))
		Specify("int32", numberTest[int32](12))
		Specify("int64", numberTest[int64](12))
		Specify("uint", numberTest[uint](12))
		Specify("uint8", numberTest[uint8](12))
		Specify("uint16", numberTest[uint16](12))
		Specify("uint32", numberTest[uint32](12))
		Specify("uint64", numberTest[uint64](12))
	})

	Describe("Parse checks", func() {
		It("Should return nil if the value is a valid number", func() {
			Expect(zyn.Number().Parse(42, new(int))).To(Succeed())
		})
		It("Should return nil if the value is not a valid number", func() {
			Expect(
				zyn.Number().Parse("not a number", new(int)),
			).To(MatchError(validate.ErrInvalidType))
		})
		It("Should succeed when an optional number receives nil", func() {
			Expect(zyn.Number().Optional().Parse(nil, new(int))).To(Succeed())
		})
		It("Should fail when a required number receives nil", func() {
			Expect(
				zyn.Number().Parse(nil, new(int)),
			).To(MatchError(validate.ErrRequired))
		})
		It("Should succeed when an optional typed number receives nil", func() {
			Expect(
				zyn.Number().Float64().Optional().Parse(nil, new(float64)),
			).To(Succeed())
		})
		It("Should fail when a required typed number receives nil", func() {
			Expect(
				zyn.Number().Float64().Parse(nil, new(float64)),
			).To(MatchError(validate.ErrRequired))
		})
		It("Should validate a typed number with the correct type", func() {
			Expect(zyn.Number().Uint32().Parse(uint32(42), new(uint32))).To(Succeed())
		})
		It("Should reject a typed number with an incorrect type", func() {
			Expect(
				zyn.Number().Uint32().Parse("hello", new(uint32)),
			).To(MatchError(validate.ErrInvalidType))
		})
	})

	Describe("DataType Validation", func() {
		Describe("Float64", func() {
			Specify("valid float64", func() {
				var dest float64
				Expect(zyn.Number().Float64().Parse(12.5, &dest)).To(Succeed())
				Expect(dest).To(Equal(12.5))
			})

			Specify("invalid type", func() {
				var dest float64
				Expect(
					zyn.Number().Float64().Parse(12, &dest),
				).To(MatchError(ContainSubstring("expected float64")))
			})

			Specify("custom type", func() {
				type MyFloat float64
				var dest float64
				Expect(
					zyn.Number().Float64().Parse(MyFloat(12.5), &dest),
				).To(MatchError(ContainSubstring("expected float64")))
			})

			Specify("coerce int to float64", func() {
				var dest float64
				Expect(zyn.Number().Float64().Coerce().Parse(12, &dest)).To(Succeed())
				Expect(dest).To(Equal(12.0))
			})

			Specify("coerce uint to float64", func() {
				var dest float64
				Expect(
					zyn.Number().Float64().Coerce().Parse(uint(12), &dest),
				).To(Succeed())
				Expect(dest).To(Equal(12.0))
			})

			Specify("coerce custom type to float64", func() {
				type MyInt int
				var dest float64
				Expect(
					zyn.Number().Float64().Coerce().Parse(MyInt(12), &dest),
				).To(Succeed())
				Expect(dest).To(Equal(12.0))
			})
		})

		Describe("parseFast strict paths", func() {
			Specify("int64 strict", func() {
				var dest int64
				Expect(zyn.Number().Int64().Parse(int64(12), &dest)).To(Succeed())
				Expect(dest).To(Equal(int64(12)))
			})
			Specify("uint32 strict", func() {
				var dest uint32
				Expect(zyn.Number().Uint32().Parse(uint32(12), &dest)).To(Succeed())
				Expect(dest).To(Equal(uint32(12)))
			})
			Specify("uint64 strict", func() {
				var dest uint64
				Expect(zyn.Number().Uint64().Parse(uint64(12), &dest)).To(Succeed())
				Expect(dest).To(Equal(uint64(12)))
			})
		})

		Describe("parseFast Number coerce paths", func() {
			Specify("Number float64 dest from int64", func() {
				var dest float64
				Expect(zyn.Number().Parse(int64(12), &dest)).To(Succeed())
				Expect(dest).To(Equal(12.0))
			})
			Specify("Number int64 dest from int64", func() {
				var dest int64
				Expect(zyn.Number().Parse(int64(12), &dest)).To(Succeed())
				Expect(dest).To(Equal(int64(12)))
			})
			Specify("Number uint32 dest from uint32", func() {
				var dest uint32
				Expect(zyn.Number().Parse(uint32(12), &dest)).To(Succeed())
				Expect(dest).To(Equal(uint32(12)))
			})
			Specify("Number uint64 dest from uint64", func() {
				var dest uint64
				Expect(zyn.Number().Parse(uint64(12), &dest)).To(Succeed())
				Expect(dest).To(Equal(uint64(12)))
			})
		})

		Describe("parseReflect edge cases", func() {
			Specify("non-convertible src type fails with number error", func() {
				type MyStr string
				var dest float64
				Expect(zyn.Number().Parse(MyStr("12.5"), &dest)).
					To(MatchError(ContainSubstring("expected number or convertible to number")))
			})
			Specify("assignable expected type", func() {
				type MyInt int64
				var dest MyInt
				Expect(
					zyn.Number().Int64().Coerce().Parse(int64(42), &dest),
				).To(Succeed())
				Expect(dest).To(Equal(MyInt(42)))
			})
		})

		Describe("Int64", func() {
			Specify("valid int64", func() {
				var dest int64
				Expect(zyn.Number().Int64().Parse(int64(12), &dest)).To(Succeed())
				Expect(dest).To(Equal(int64(12)))
			})

			Specify("invalid type", func() {
				var dest int64
				Expect(
					zyn.Number().Int64().Parse(12.5, &dest),
				).To(MatchError(ContainSubstring("expected int64")))
			})

			Specify("custom type", func() {
				type MyInt int64
				var dest int64
				Expect(
					zyn.Number().Int64().Parse(MyInt(12), &dest),
				).To(MatchError(ContainSubstring("expected int64")))
			})

			Specify("coerce float64 to int64", func() {
				var dest int64
				Expect(zyn.Number().Int64().Coerce().Parse(12.0, &dest)).To(Succeed())
				Expect(dest).To(Equal(int64(12)))
			})

			Specify("coerce uint to int64", func() {
				var dest int64
				Expect(
					zyn.Number().Int64().Coerce().Parse(uint(12), &dest),
				).To(Succeed())
				Expect(dest).To(Equal(int64(12)))
			})

			Specify("coerce custom type to int64", func() {
				type MyFloat float64
				var dest int64
				Expect(
					zyn.Number().Int64().Coerce().Parse(MyFloat(12.0), &dest),
				).To(Succeed())
				Expect(dest).To(Equal(int64(12)))
			})

			Specify("coerce float with decimal to int64 fails", func() {
				var dest int64
				Expect(
					zyn.Number().Int64().Coerce().Parse(12.5, &dest),
				).To(MatchError(ContainSubstring("cannot convert float")))
			})

			Specify("coerce float above max int64 fails", func() {
				var dest int64
				Expect(
					zyn.Number().Int64().Coerce().Parse(float64(1<<63), &dest),
				).To(And(
					MatchError(validate.ErrConversion),
					MatchError(ContainSubstring("out of range")),
				))
			})

			Specify("coerce float below min int64 fails", func() {
				var dest int64
				Expect(
					zyn.Number().Int64().Coerce().Parse(-1e19, &dest),
				).To(And(
					MatchError(validate.ErrConversion),
					MatchError(ContainSubstring("out of range")),
				))
			})
		})

		Describe("Uint64", func() {
			Specify("valid uint64", func() {
				var dest uint64
				Expect(zyn.Number().Uint64().Parse(uint64(12), &dest)).To(Succeed())
				Expect(dest).To(Equal(uint64(12)))
			})

			Specify("invalid type", func() {
				var dest uint64
				Expect(
					zyn.Number().Uint64().Parse(12, &dest),
				).To(MatchError(ContainSubstring("expected uint64")))
			})

			Specify("custom type", func() {
				type MyUint uint64
				var dest uint64
				Expect(
					zyn.Number().Uint64().Parse(MyUint(12), &dest),
				).To(MatchError(ContainSubstring("expected uint64")))
			})

			Specify("coerce whole float above max int64 to uint64", func() {
				var dest uint64
				Expect(
					zyn.Number().Uint64().Coerce().Parse(float64(1<<63), &dest),
				).To(Succeed())
				Expect(dest).To(Equal(uint64(1 << 63)))
			})

			Specify("coerce float above max uint64 fails", func() {
				var dest uint64
				Expect(
					zyn.Number().Uint64().Coerce().Parse(float64(1<<64), &dest),
				).To(And(
					MatchError(validate.ErrConversion),
					MatchError(ContainSubstring("out of range")),
				))
			})
		})

		Describe("Uint16", func() {
			Specify("valid uint16", func() {
				var dest uint16
				Expect(zyn.Number().Uint16().Parse(uint16(12), &dest)).To(Succeed())
				Expect(dest).To(Equal(uint16(12)))
			})

			Specify("invalid type", func() {
				var dest uint16
				Expect(
					zyn.Number().Uint16().Parse(12, &dest),
				).To(MatchError(ContainSubstring("expected uint16")))
			})

			Specify("custom type", func() {
				type MyUint uint16
				var dest uint16
				Expect(
					zyn.Number().Uint16().Parse(MyUint(12), &dest),
				).To(MatchError(ContainSubstring("expected uint16")))
			})

			Specify("coerce uint32 to uint16", func() {
				var dest uint16
				Expect(
					zyn.Number().Uint16().Coerce().Parse(uint32(12), &dest),
				).To(Succeed())
				Expect(dest).To(Equal(uint16(12)))
			})

			Specify("coerce int to uint16", func() {
				var dest uint16
				Expect(zyn.Number().Uint16().Coerce().Parse(12, &dest)).To(Succeed())
				Expect(dest).To(Equal(uint16(12)))
			})

			Specify("coerce float to uint16", func() {
				var dest uint16
				Expect(zyn.Number().Uint16().Coerce().Parse(12.0, &dest)).To(Succeed())
				Expect(dest).To(Equal(uint16(12)))
			})

			Specify("coerce negative int to uint16 fails", func() {
				var dest uint16
				Expect(
					zyn.Number().Uint16().Coerce().Parse(-12, &dest),
				).To(MatchError(ContainSubstring("cannot convert negative value")))
			})

			Specify("coerce large uint32 to uint16 fails", func() {
				var dest uint16
				Expect(
					zyn.Number().Uint16().Coerce().Parse(uint32(1<<32-1), &dest),
				).To(MatchError(ContainSubstring("out of range")))
			})
		})
	})

	Describe("Conversion", func() {
		Specify("int32 to float64", func() {
			var (
				data int32 = 12
				dest float64
			)
			Expect(zyn.Number().Parse(data, &dest)).To(Succeed())
		})
	})

	Describe("Edge Cases", func() {
		Describe("Large Values", func() {
			Specify("max int64", func() {
				var dest int64
				Expect(zyn.Number().Parse(int64(1<<63-1), &dest)).To(Succeed())
				Expect(dest).To(Equal(int64(1<<63 - 1)))
			})

			Specify("max uint64", func() {
				var dest uint64
				Expect(zyn.Number().Parse(uint64(1<<64-1), &dest)).To(Succeed())
				Expect(dest).To(Equal(uint64(1<<64 - 1)))
			})

			Specify("max float64", func() {
				var dest float64
				Expect(zyn.Number().Parse(1.7976931348623157e+308, &dest)).To(Succeed())
				Expect(dest).To(Equal(1.7976931348623157e+308))
			})
		})

		Describe("Precision", func() {
			Specify("float64 to int64 with decimal", func() {
				var dest int64
				Expect(
					zyn.Number().Parse(12.5, &dest),
				).To(MatchError(ContainSubstring("cannot convert float")))
			})

			Specify("float64 to uint64 with decimal", func() {
				var dest uint64
				Expect(
					zyn.Number().Parse(12.5, &dest),
				).To(MatchError(ContainSubstring("cannot convert float")))
			})

			Specify("float64 to uint64 with negative", func() {
				var dest uint64
				Expect(
					zyn.Number().Parse(float64(-12), &dest),
				).To(MatchError(ContainSubstring("cannot convert negative value")))
			})
		})

		Describe("Overflow", func() {
			Specify("int64 to int8", func() {
				var dest int8
				Expect(
					zyn.Number().Parse(int64(1<<63-1), &dest),
				).To(MatchError(ContainSubstring("value out of range")))
			})

			Specify("uint64 to int64", func() {
				var dest int64
				Expect(
					zyn.Number().Parse(uint64(1<<63), &dest),
				).To(MatchError(ContainSubstring("unsigned integer value too large")))
			})

			Specify("uint64 to uint8", func() {
				var dest uint8
				Expect(
					zyn.Number().Parse(uint64(1<<64-1), &dest),
				).To(MatchError(ContainSubstring("out of range")))
			})
		})

		Describe("Custom DataTypes", func() {
			type MyInt int
			type MyFloat float64
			type MyUint uint64

			Specify("custom int type", func() {
				var dest int
				Expect(zyn.Number().Parse(MyInt(12), &dest)).To(Succeed())
				Expect(dest).To(Equal(12))
			})

			Specify("custom float type", func() {
				var dest float64
				Expect(zyn.Number().Parse(MyFloat(12.5), &dest)).To(Succeed())
				Expect(dest).To(Equal(12.5))
			})

			Specify("custom uint type", func() {
				var dest uint64
				Expect(zyn.Number().Parse(MyUint(1<<63), &dest)).To(Succeed())
				Expect(dest).To(Equal(uint64(1 << 63)))
			})
		})

		Describe("Invalid Destination", func() {
			Specify("non-numeric type", func() {
				var dest string
				Expect(
					zyn.Number().Parse(12, &dest),
				).To(MatchError(zyn.ErrInvalidDestinationType))
			})

			Specify("nil pointer", func() {
				var dest *int
				Expect(
					zyn.Number().Parse(12, dest),
				).To(MatchError(zyn.ErrInvalidDestinationType))
			})

			Specify("non-pointer destination", func() {
				var dest int
				Expect(
					zyn.Number().Parse(12, dest),
				).To(MatchError(zyn.ErrInvalidDestinationType))
			})

			Specify("nil interface", func() {
				var dest any
				Expect(
					zyn.Number().Parse(12, dest),
				).To(MatchError(zyn.ErrInvalidDestinationType))
			})

			Specify("channel destination", func() {
				var dest chan int
				Expect(
					zyn.Number().Parse(12, &dest),
				).To(MatchError(zyn.ErrInvalidDestinationType))
			})

			Specify("slice destination", func() {
				var dest []int
				Expect(
					zyn.Number().Parse(12, &dest),
				).To(MatchError(zyn.ErrInvalidDestinationType))
			})

			Specify("map destination", func() {
				var dest map[string]int
				Expect(
					zyn.Number().Parse(12, &dest),
				).To(MatchError(zyn.ErrInvalidDestinationType))
			})

			Specify("struct destination", func() {
				var dest struct{ Value int }
				Expect(
					zyn.Number().Parse(12, &dest),
				).To(MatchError(zyn.ErrInvalidDestinationType))
			})

			Specify("bool destination", func() {
				var dest bool
				Expect(
					zyn.Number().Parse(12, &dest),
				).To(MatchError(zyn.ErrInvalidDestinationType))
			})
		})
	})

	Describe("Optional Fields", func() {
		Specify("optional field with nil value", func() {
			var dest *int
			Expect(zyn.Number().Optional().Parse(nil, &dest)).To(Succeed())
			Expect(dest).To(BeNil())
		})

		Specify("required field with nil value", func() {
			var dest int
			Expect(zyn.Number().Parse(nil, &dest)).To(MatchError(validate.ErrRequired))
		})

		Specify("optional field with value", func() {
			var dest *int
			Expect(zyn.Number().Optional().Parse(42, &dest)).To(Succeed())
			Expect(*dest).To(Equal(42))
		})

		Specify("optional field with custom type", func() {
			type MyInt int
			var dest *MyInt
			Expect(zyn.Number().Optional().Parse(42, &dest)).To(Succeed())
			Expect(*dest).To(Equal(MyInt(42)))
		})
	})

	Describe("Dump", func() {
		Describe("Basic DataTypes", func() {
			Specify("float64", func() {
				result := MustSucceed(zyn.Number().Dump(12.5))
				Expect(result).To(Equal(12.5))
			})

			Specify("float32", func() {
				result := MustSucceed(zyn.Number().Dump(float32(12.5)))
				Expect(result).To(Equal(float64(12.5)))
			})

			Specify("int", func() {
				result := MustSucceed(zyn.Number().Dump(12))
				Expect(result).To(Equal(int64(12)))
			})

			Specify("uint", func() {
				result := MustSucceed(zyn.Number().Dump(uint(12)))
				Expect(result).To(Equal(uint64(12)))
			})
		})

		Describe("DataType Validation", func() {
			Specify("valid float64", func() {
				result := MustSucceed(zyn.Number().Float64().Dump(12.5))
				Expect(result).To(Equal(12.5))
			})

			Specify("invalid type", func() {
				Expect(
					zyn.Number().Float64().Dump(12),
				).Error().
					To(MatchError(ContainSubstring("expected float64 but received int")))
			})

			Specify("invalid type for int64", func() {
				Expect(
					zyn.Number().Int64().Dump(12.5),
				).Error().
					To(MatchError(ContainSubstring("expected int64 but received float64")))
			})

			Specify("valid int64 strict", func() {
				result := MustSucceed(zyn.Number().Int64().Dump(int64(12)))
				Expect(result).To(Equal(int64(12)))
			})
			Specify("valid uint32 strict", func() {
				result := MustSucceed(zyn.Number().Uint32().Dump(uint32(12)))
				Expect(result).To(Equal(uint64(12)))
			})
			Specify("valid uint64 strict", func() {
				result := MustSucceed(zyn.Number().Uint64().Dump(uint64(12)))
				Expect(result).To(Equal(uint64(12)))
			})
			Specify("valid uint16 strict", func() {
				result := MustSucceed(zyn.Number().Uint16().Dump(uint16(12)))
				Expect(result).To(Equal(uint64(12)))
			})
			Specify("Number dumpFast int32", func() {
				result := MustSucceed(zyn.Number().Dump(int32(12)))
				Expect(result).To(Equal(int64(12)))
			})
			Specify("Number dumpFast uint32", func() {
				result := MustSucceed(zyn.Number().Dump(uint32(12)))
				Expect(result).To(Equal(uint64(12)))
			})
			Specify("Uint8 strict matching type via reflect", func() {
				result := MustSucceed(zyn.Number().Uint8().Dump(uint8(12)))
				Expect(result).To(Equal(uint8(12)))
			})
		})

		Describe("Edge Cases", func() {
			Specify("max int64", func() {
				result := MustSucceed(zyn.Number().Dump(int64(1<<63 - 1)))
				Expect(result).To(Equal(int64(1<<63 - 1)))
			})

			Specify("max uint64", func() {
				result := MustSucceed(zyn.Number().Dump(uint64(1<<64 - 1)))
				Expect(result).To(Equal(uint64(1<<64 - 1)))
			})

			Specify("max float64", func() {
				result := MustSucceed(zyn.Number().Dump(1.7976931348623157e+308))
				Expect(result).To(Equal(1.7976931348623157e+308))
			})
		})

		Describe("Custom DataTypes", func() {
			type MyInt int
			type MyFloat float64
			type MyUint uint64

			Specify("custom int type", func() {
				result := MustSucceed(zyn.Number().Dump(MyInt(12)))
				Expect(result).To(Equal(int64(12)))
			})

			Specify("custom float type", func() {
				result := MustSucceed(zyn.Number().Dump(MyFloat(12.5)))
				Expect(result).To(Equal(12.5))
			})

			Specify("custom uint type", func() {
				result := MustSucceed(zyn.Number().Dump(MyUint(1 << 63)))
				Expect(result).To(Equal(uint64(1 << 63)))
			})
		})

		Describe("Invalid Inputs", func() {
			Specify("non-numeric type", func() {
				Expect(
					zyn.Number().Dump("not a number"),
				).Error().
					To(MatchError(ContainSubstring("expected number or convertible to number")))
			})
			Specify("non-nil pointer is dereferenced", func() {
				n := 42
				result := MustSucceed(zyn.Number().Dump(&n))
				Expect(result).To(Equal(int64(42)))
			})

			Specify("nil value", func() {
				Expect(
					zyn.Number().Dump(nil),
				).Error().
					To(MatchError(validate.ErrRequired))
			})

			Specify("nil pointer", func() {
				var n *int
				Expect(
					zyn.Number().Dump(n),
				).Error().
					To(MatchError(validate.ErrRequired))
			})

			Specify("optional nil value", func() {
				result := MustSucceed(zyn.Number().Optional().Dump(nil))
				Expect(result).To(BeNil())
			})

			Specify("optional nil pointer", func() {
				var n *int
				result := MustSucceed(zyn.Number().Optional().Dump(n))
				Expect(result).To(BeNil())
			})
		})
	})

	Describe("Dump with Coerce", func() {
		Specify("coerce int to float64", func() {
			result := MustSucceed(zyn.Number().Float64().Coerce().Dump(12))
			Expect(result).To(Equal(12.0))
		})

		Specify("coerce uint to int64", func() {
			result := MustSucceed(zyn.Number().Int64().Coerce().Dump(uint(12)))
			Expect(result).To(Equal(int64(12)))
		})

		Specify("coerce float64 to uint16", func() {
			result := MustSucceed(zyn.Number().Uint16().Coerce().Dump(12.0))
			Expect(result).To(Equal(uint16(12)))
		})

		Specify("coerce custom type to float64", func() {
			type MyInt int
			result := MustSucceed(zyn.Number().Float64().Coerce().Dump(MyInt(12)))
			Expect(result).To(Equal(12.0))
		})

		Specify("coerce whole float above max int64 to uint64", func() {
			Expect(
				zyn.Number().Uint64().Coerce().Dump(float64(1 << 63)),
			).To(Equal(uint64(1 << 63)))
		})

		Specify("coerce float above max int64 to int64 fails", func() {
			Expect(
				zyn.Number().Int64().Coerce().Dump(float64(1 << 63)),
			).Error().To(And(
				MatchError(validate.ErrConversion),
				MatchError(ContainSubstring("out of range")),
			))
		})

		Specify("coerce float below min int64 to int64 fails", func() {
			Expect(
				zyn.Number().Int64().Coerce().Dump(-1e19),
			).Error().To(And(
				MatchError(validate.ErrConversion),
				MatchError(ContainSubstring("out of range")),
			))
		})

		Specify("coerce float above max uint64 to uint64 fails", func() {
			Expect(
				zyn.Number().Uint64().Coerce().Dump(float64(1 << 64)),
			).Error().To(And(
				MatchError(validate.ErrConversion),
				MatchError(ContainSubstring("out of range")),
			))
		})

		Specify("coerce float with decimal to int fails", func() {
			Expect(
				zyn.Number().Int64().Coerce().Dump(12.5),
			).Error().
				To(MatchError(ContainSubstring("cannot convert float")))
		})

		Specify("coerce negative int to uint fails", func() {
			Expect(
				zyn.Number().Uint64().Coerce().Dump(-12),
			).Error().
				To(MatchError(ContainSubstring("cannot convert negative value")))
		})

		Specify("coerce large uint64 to uint16 fails", func() {
			Expect(
				zyn.Number().Uint16().Coerce().Dump(uint64(1<<64 - 1)),
			).Error().
				To(MatchError(ContainSubstring("out of range for destination type uint16")))
		})

		Specify("coerce uint to float64", func() {
			result := MustSucceed(zyn.Number().Float64().Coerce().Dump(uint(12)))
			Expect(result).To(Equal(12.0))
		})
		Specify("coerce float to int64", func() {
			result := MustSucceed(zyn.Number().Int64().Coerce().Dump(12.0))
			Expect(result).To(Equal(int64(12)))
		})
		Specify("coerce uint64 too large for int64 fails", func() {
			Expect(
				zyn.Number().Int64().Coerce().Dump(uint64(1 << 63)),
			).Error().
				To(MatchError(ContainSubstring("unsigned integer value too large")))
		})
		Specify("coerce int64 out of uint8 range fails", func() {
			Expect(
				zyn.Number().Uint8().Coerce().Dump(int64(1 << 40)),
			).Error().
				To(MatchError(ContainSubstring("out of range for destination type")))
		})
		Specify("coerce float with fractional to uint fails", func() {
			Expect(
				zyn.Number().Uint64().Coerce().Dump(12.5),
			).Error().
				To(MatchError(ContainSubstring("cannot convert float")))
		})
		Specify("coerce negative float to uint fails", func() {
			Expect(
				zyn.Number().Uint64().Coerce().Dump(-12.0),
			).Error().
				To(MatchError(ContainSubstring("cannot convert negative value")))
		})
		Specify("coerce custom string type via reflect convert", func() {
			type MyInt int
			result := MustSucceed(zyn.Number().Int64().Coerce().Dump(MyInt(12)))
			Expect(result).To(Equal(int64(12)))
		})
	})
})
