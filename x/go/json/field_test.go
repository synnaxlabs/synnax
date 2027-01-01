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
	"encoding/json/jsontext"
	"math"
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	xjson "github.com/synnaxlabs/x/json"
	"github.com/synnaxlabs/x/payload"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var onOff = []xjson.Enum{xjson.NewEnum("OFF", 0.0), xjson.NewEnum("ON", 1.0)}

// past2To53 is the first integer that a float64 does not hold.
const past2To53 = 1<<53 + 1

func sample[T telem.Sample](v T) []byte { return telem.NewSeriesV(v).Data }

func text(s string) []byte { return telem.MarshalVariableSample([]byte(s)) }

var id = uuid.MustParse("6ba7b810-9dad-11d1-80b4-00c04fd430c8")

var _ = Describe("Field", func() {
	Describe("Type", func() {
		DescribeTable("Should round trip the config form",
			func(text string) {
				var t xjson.Type
				Expect(t.UnmarshalText([]byte(text))).To(Succeed())
				Expect(t.String()).To(Equal(text))
			},
			Entry("number", "number"),
			Entry("string", "string"),
			Entry("boolean", "boolean"),
		)
		It("Should reject an unknown type", func() {
			var t xjson.Type
			Expect(t.UnmarshalText([]byte("object"))).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(`unknown JSON type "object"`)),
			))
		})
	})

	Describe("NewEnum", func() {
		DescribeTable("Should read its label as its sample and write it back",
			func(en xjson.Enum, dt telem.DataType, expected []byte) {
				f := xjson.Field{
					DataType: dt,
					Type:     xjson.String,
					Enums:    []xjson.Enum{en},
				}
				d := MustSucceed(xjson.NewDecoder(f))
				Expect(d.Append(nil, jsontext.Value(`"L"`))).To(Equal(expected))
				e := MustSucceed(xjson.NewEncoder(f))
				written := expected
				if dt == telem.StringT {
					written, _ = telem.UnmarshalVariableSample(expected)
				}
				Expect(string(MustSucceed(e.Append(nil, written)))).To(Equal(`"L"`))
			},
			Entry("an int", xjson.NewEnum("L", int32(-7)), telem.Int32T,
				sample[int32](-7)),
			Entry("a uint", xjson.NewEnum("L", uint16(7)), telem.Uint16T,
				sample[uint16](7)),
			Entry("a float", xjson.NewEnum("L", 2.5), telem.Float64T, sample(2.5)),
			Entry("a string", xjson.NewEnum("L", "on"), telem.StringT, text("on")),
			Entry("a bool", xjson.NewEnum("L", true), telem.BooleanT, []byte{1}),
		)
	})

	Describe("DecodeBase64", func() {
		It("Should decode standard, padded base64", func() {
			Expect(xjson.DecodeBase64("AP8/")).To(Equal([]byte{0x00, 0xFF, 0x3F}))
		})
		DescribeTable("Should refuse text that is not standard, padded base64",
			func(text, message string) {
				Expect(xjson.DecodeBase64(text)).Error().To(And(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(message)),
				))
			},
			Entry("no padding", "YQ", "not canonical base64"),
			Entry("padding bits set", "YR==", "not canonical base64"),
			Entry("a line feed", "YQ\n==", "base64 must not hold a line break"),
			Entry("a carriage return", "YQ\r==", "base64 must not hold a line break"),
		)
	})

	Describe("Decoder", func() {
		DescribeTable("Should convert a JSON value into a sample",
			func(f xjson.Field, raw string, expected []byte) {
				d := MustSucceed(xjson.NewDecoder(f))
				Expect(d.Append(nil, jsontext.Value(raw))).To(Equal(expected))
			},
			Entry("a float", xjson.Field{DataType: telem.Float64T}, `1.5`, sample(1.5)),
			Entry("a float32", xjson.Field{DataType: telem.Float32T}, `0.25`,
				sample[float32](0.25)),
			Entry("a number past the largest float32 that rounds to it",
				xjson.Field{DataType: telem.Float32T}, `3.4028235e38`,
				sample[float32](math.MaxFloat32)),
			Entry("an int64 past the precision of a float",
				xjson.Field{DataType: telem.Int64T}, `9007199254740993`,
				sample[int64](9007199254740993)),
			Entry("the largest uint64", xjson.Field{DataType: telem.Uint64T},
				`18446744073709551615`, sample[uint64](math.MaxUint64)),
			Entry("a negative int8", xjson.Field{DataType: telem.Int8T}, `-2`,
				sample[int8](-2)),
			Entry("a whole float into an integer", xjson.Field{DataType: telem.Int16T},
				`-3.0`, sample[int16](-3)),
			Entry("a whole decimal past the precision of a float",
				xjson.Field{DataType: telem.Int64T}, `9007199254740993.0`,
				sample[int64](9007199254740993)),
			Entry("an exponent past the precision of a float",
				xjson.Field{DataType: telem.Int64T}, `9007199254740993e0`,
				sample[int64](9007199254740993)),
			Entry("a whole number with a negative exponent",
				xjson.Field{DataType: telem.Int32T}, `4000e-3`, sample[int32](4)),
			Entry("the largest uint64 with an exponent",
				xjson.Field{DataType: telem.Uint64T}, `1.8446744073709551615e19`,
				sample[uint64](math.MaxUint64)),
			Entry("the smallest int64 with a decimal point",
				xjson.Field{DataType: telem.Int64T}, `-9223372036854775808.0`,
				sample[int64](math.MinInt64)),
			Entry("a negative zero into an unsigned integer",
				xjson.Field{DataType: telem.Uint8T}, `-0.0`, sample[uint8](0)),
			Entry("a negative zero into a float", xjson.Field{DataType: telem.Float64T},
				`-0.0`, sample(math.Copysign(0, -1))),
			Entry("true into a number", xjson.Field{DataType: telem.Uint8T}, `true`,
				sample[uint8](1)),
			Entry("a number into a boolean", xjson.Field{DataType: telem.BooleanT},
				`2`, []byte{1}),
			Entry("an enum label", xjson.Field{DataType: telem.Uint8T, Enums: onOff},
				`"ON"`, sample[uint8](1)),
			Entry("an escaped enum label",
				xjson.Field{DataType: telem.Uint8T, Enums: onOff}, `"\u004fN"`,
				sample[uint8](1)),
			Entry("an int64 enum past 2^53",
				xjson.Field{
					DataType: telem.Int64T,
					Enums:    []xjson.Enum{xjson.NewEnum("BIG", int64(past2To53))},
				},
				`"BIG"`, sample[int64](past2To53)),
			Entry("the largest uint64 enum",
				xjson.Field{
					DataType: telem.Uint64T,
					Enums: []xjson.Enum{
						xjson.NewEnum("MAX", uint64(math.MaxUint64)),
					},
				},
				`"MAX"`, sample[uint64](math.MaxUint64)),
			Entry("a NaN enum",
				xjson.Field{
					DataType: telem.Float32T,
					Enums:    []xjson.Enum{xjson.NewEnum("FAULT", math.NaN())},
				},
				`"FAULT"`, sample(float32(math.NaN()))),
			Entry("a boolean enum into a number",
				xjson.Field{
					DataType: telem.Int8T,
					Enums:    []xjson.Enum{xjson.NewEnum("ON", true)},
				},
				`"ON"`, sample[int8](1)),
			Entry("a string enum",
				xjson.Field{
					DataType: telem.StringT,
					Enums:    []xjson.Enum{xjson.NewEnum("ON", "1")},
				},
				`"ON"`, text("1")),
			Entry("a string that is not an enum label",
				xjson.Field{
					DataType: telem.StringT,
					Enums:    []xjson.Enum{xjson.NewEnum("ON", "1")},
				},
				`"OFF"`, text("OFF")),
			Entry("a string", xjson.Field{DataType: telem.StringT}, `"a\nb"`,
				text("a\nb")),
			Entry("a number as its JSON text into a string",
				xjson.Field{
					DataType: telem.StringT,
					Enums:    []xjson.Enum{xjson.NewEnum("1.50", "ON")},
				},
				`1.50`, text("1.50")),
			Entry("a boolean as its JSON text into a string",
				xjson.Field{DataType: telem.StringT}, `true`, text("true")),
			Entry("an object as its compacted JSON text into a string",
				xjson.Field{DataType: telem.StringT}, `{ "a" : [ 1 , 2 ] }`,
				text(`{"a":[1,2]}`)),
			Entry("JSON as the document spells it", xjson.Field{DataType: telem.JSONT},
				`{ "z" : 1.0, "a" : [ 1 , 2 ] }`, text(`{"z":1.0,"a":[1,2]}`)),
			Entry("a scalar as JSON", xjson.Field{DataType: telem.JSONT}, `1e999`,
				text(`1e999`)),
			Entry("a UUID", xjson.Field{DataType: telem.UUIDT}, `"`+id.String()+`"`,
				id[:]),
			Entry("bytes as base64", xjson.Field{DataType: telem.BytesT}, `"AP8/"`,
				telem.MarshalVariableSample([]byte{0x00, 0xff, 0x3f})),
			Entry("base64 with an escaped slash", xjson.Field{DataType: telem.BytesT},
				`"AP8\/"`, telem.MarshalVariableSample([]byte{0x00, 0xff, 0x3f})),
			Entry("empty bytes", xjson.Field{DataType: telem.BytesT}, `""`, text("")),
			Entry(
				"an ISO 8601 timestamp",
				xjson.Field{
					DataType:   telem.TimestampT,
					TimeFormat: payload.TimeFormatISO8601,
				},
				`"2026-01-02T03:04:05.000000006Z"`,
				sample(
					telem.NewTimeStamp(
						time.Date(2026, time.January, 2, 3, 4, 5, 6, time.UTC),
					),
				),
			),
			Entry(
				"an ISO 8601 timestamp with a space and a lowercase zone",
				xjson.Field{
					DataType:   telem.TimestampT,
					TimeFormat: payload.TimeFormatISO8601,
				},
				`"2026-01-02 03:04:05z"`,
				sample(
					telem.NewTimeStamp(
						time.Date(2026, time.January, 2, 3, 4, 5, 0, time.UTC),
					),
				),
			),
			Entry(
				"Unix seconds with every digit to the nanosecond",
				xjson.Field{
					DataType:   telem.TimestampT,
					TimeFormat: payload.TimeFormatUnixSec,
				},
				`1767323045.123456789`,
				sample(telem.TimeStamp(1767323045123456789)),
			),
			Entry("Unix milliseconds in a string",
				xjson.Field{
					DataType:   telem.TimestampT,
					TimeFormat: payload.TimeFormatUnixMs,
				},
				`"1767323045123"`, sample(telem.TimeStamp(1767323045123000000))),
			Entry("Unix microseconds with an exponent",
				xjson.Field{
					DataType:   telem.TimestampT,
					TimeFormat: payload.TimeFormatUnixUs,
				},
				`1.5e3`, sample(telem.TimeStamp(1500000))),
			Entry(
				"negative Unix seconds",
				xjson.Field{
					DataType:   telem.TimestampT,
					TimeFormat: payload.TimeFormatUnixSec,
				},
				`-1.5`,
				sample(telem.TimeStamp(-1500000000)),
			),
			Entry("a fraction of a nanosecond, truncated",
				xjson.Field{
					DataType:   telem.TimestampT,
					TimeFormat: payload.TimeFormatUnixNs,
				},
				`10.9`, sample(telem.TimeStamp(10))),
			Entry(
				"Unix seconds in hex with whitespace",
				xjson.Field{
					DataType:   telem.TimestampT,
					TimeFormat: payload.TimeFormatUnixSec,
				},
				`" 0x10\t"`,
				sample(telem.TimeStamp(16000000000)),
			),
			Entry(
				"Unix seconds with every digit in a string with whitespace",
				xjson.Field{
					DataType:   telem.TimestampT,
					TimeFormat: payload.TimeFormatUnixSec,
				},
				`" 1767323045.123456789 "`,
				sample(telem.TimeStamp(1767323045123456789)),
			),
			Entry("a hex float of nanoseconds, truncated",
				xjson.Field{
					DataType:   telem.TimestampT,
					TimeFormat: payload.TimeFormatUnixNs,
				},
				`"-0x1.8"`, sample(telem.TimeStamp(-1))),
			Entry("an integer in range into a float",
				xjson.Field{DataType: telem.Float64T, Range: new(telem.Int64T)}, `-3`,
				sample(-3.0)),
			Entry("a whole decimal in range into a float32",
				xjson.Field{DataType: telem.Float32T, Range: new(telem.Uint64T)}, `7.0`,
				sample[float32](7)),
			Entry(
				"true in an unsigned range",
				xjson.Field{
					DataType: telem.Float64T,
					Range:    new(telem.Uint64T),
				},
				`true`,
				sample(1.0),
			),
			Entry("a number in a string with whitespace and a sign",
				xjson.Field{DataType: telem.Float64T}, `" +1.5e1\n"`, sample(15.0)),
			Entry("a hex integer in a string past the precision of a float",
				xjson.Field{DataType: telem.Int64T}, `"0x20000000000001"`,
				sample[int64](9007199254740993)),
			Entry("a hex float in a string", xjson.Field{DataType: telem.Float64T},
				`"-0x1.8p1"`, sample(-3.0)),
			Entry("infinity in a string", xjson.Field{DataType: telem.Float64T},
				`"-Infinity"`, sample(math.Inf(-1))),
			Entry("NaN in a string", xjson.Field{DataType: telem.Float64T},
				`"nan(1)"`, sample(math.NaN())),
		)

		DescribeTable("Should reject a JSON value that does not convert",
			func(f xjson.Field, raw, message string) {
				d := MustSucceed(xjson.NewDecoder(f))
				out, err := d.Append([]byte{9}, jsontext.Value(raw))
				Expect(err).To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(message)),
				))
				Expect(out).To(BeNil())
			},
			Entry("a string that holds no number into a number",
				xjson.Field{DataType: telem.Float64T}, `"x"`, `invalid number "x"`),
			Entry("a string that holds two numbers into a number",
				xjson.Field{DataType: telem.Float64T}, `"1 2"`, `invalid number "1 2"`),
			Entry("a hex prefix with no digits into a number",
				xjson.Field{DataType: telem.Float64T}, `"0x"`, `invalid number "0x"`),
			Entry("NaN in a string into an integer",
				xjson.Field{DataType: telem.Int32T}, `"NaN"`, "NaN is not an integer"),
			Entry("a string that is no label into a number with enums",
				xjson.Field{
					DataType: telem.Uint8T,
					Enums:    []xjson.Enum{xjson.NewEnum("ON", uint8(1))},
				}, `"1x"`, `unknown enum label "1x"`),
			Entry("null into a number", xjson.Field{DataType: telem.Float64T}, `null`,
				"expected a number or boolean, got null"),
			Entry("a number past an int8", xjson.Field{DataType: telem.Int8T}, `128`,
				"128 is out of range for int8"),
			Entry("a negative number into a uint", xjson.Field{DataType: telem.Uint8T},
				`-1`, "-1 is out of range for uint8"),
			Entry("a fraction into an integer", xjson.Field{DataType: telem.Int32T},
				`1.5`, "1.5 is not an integer"),
			Entry("a fraction that a float rounds away",
				xjson.Field{DataType: telem.Int64T}, `9007199254740993.5`,
				"9007199254740993.5 is not an integer"),
			Entry("a whole decimal past an int64", xjson.Field{DataType: telem.Int64T},
				`1e19`, "10000000000000000000 is out of range for int64"),
			Entry("an integer below an int64", xjson.Field{DataType: telem.Int64T},
				`-9223372036854775809`, "is out of range for int64"),
			Entry("an integer past an int64", xjson.Field{DataType: telem.Int64T},
				`9223372036854775808`, "is out of range for int64"),
			Entry("an integer past a uint64", xjson.Field{DataType: telem.Uint64T},
				`18446744073709551616`, "is out of range for uint64"),
			Entry("a float past a float32", xjson.Field{DataType: telem.Float32T},
				`1e39`, "1e39 overflows float32"),
			Entry("a float halfway past the largest float32",
				xjson.Field{DataType: telem.Float32T}, `3.4028235677973366e38`,
				"3.4028235677973366e38 overflows float32"),
			Entry("a quoted decimal past the smallest exponent",
				xjson.Field{DataType: telem.Float64T}, `"1e-1048577"`,
				`invalid number "1e-1048577"`),
			Entry("a quoted hex past the smallest exponent",
				xjson.Field{DataType: telem.Float64T}, `"0x1p-1048577"`,
				`invalid number "0x1p-1048577"`),
			Entry("an object into a UUID", xjson.Field{DataType: telem.UUIDT}, `{}`,
				"expected a UUID string, got an object"),
			Entry("text that is not a UUID", xjson.Field{DataType: telem.UUIDT},
				`"x"`, `invalid UUID "x"`),
			Entry(
				"a number in ISO 8601",
				xjson.Field{
					DataType:   telem.TimestampT,
					TimeFormat: payload.TimeFormatISO8601,
				},
				`1`,
				"expected an ISO 8601 string, got a number",
			),
			Entry(
				"text that is not ISO 8601",
				xjson.Field{
					DataType:   telem.TimestampT,
					TimeFormat: payload.TimeFormatISO8601,
				},
				`"now"`,
				`invalid ISO 8601 timestamp "now"`,
			),
			Entry(
				"a boolean in Unix seconds",
				xjson.Field{
					DataType:   telem.TimestampT,
					TimeFormat: payload.TimeFormatUnixSec,
				},
				`true`,
				"expected a number, got a boolean",
			),
			Entry(
				"text that is not a number in Unix seconds",
				xjson.Field{
					DataType:   telem.TimestampT,
					TimeFormat: payload.TimeFormatUnixSec,
				},
				`"soon"`,
				`invalid number "soon"`,
			),
			Entry(
				"Unix seconds past the range of a timestamp",
				xjson.Field{
					DataType:   telem.TimestampT,
					TimeFormat: payload.TimeFormatUnixSec,
				},
				`1e12`,
				"1e12 is out of range for a unix_sec timestamp",
			),
			Entry(
				"Unix seconds past the smallest exponent",
				xjson.Field{
					DataType:   telem.TimestampT,
					TimeFormat: payload.TimeFormatUnixSec,
				},
				`1e-1048577`,
				`invalid number "1e-1048577"`,
			),
			Entry(
				"infinity in Unix seconds",
				xjson.Field{
					DataType:   telem.TimestampT,
					TimeFormat: payload.TimeFormatUnixSec,
				},
				`"inf"`,
				"inf is out of range for a unix_sec timestamp",
			),
			Entry(
				"hex Unix seconds past the range of a timestamp",
				xjson.Field{
					DataType:   telem.TimestampT,
					TimeFormat: payload.TimeFormatUnixSec,
				},
				`"0x7fffffffffffffff"`,
				"0x7fffffffffffffff is out of range for a unix_sec timestamp",
			),
			Entry("hex Unix nanoseconds below an int64",
				xjson.Field{
					DataType:   telem.TimestampT,
					TimeFormat: payload.TimeFormatUnixNs,
				},
				`"-0x8000000000000001"`,
				"-0x8000000000000001 is out of range for a unix_ns timestamp"),
			Entry("hex Unix nanoseconds past an int64",
				xjson.Field{
					DataType:   telem.TimestampT,
					TimeFormat: payload.TimeFormatUnixNs,
				},
				`"0x8000000000000000"`,
				"0x8000000000000000 is out of range for a unix_ns timestamp"),
			Entry("JSON with a repeated member", xjson.Field{DataType: telem.JSONT},
				`{"a":1,"a":2}`, "duplicate object member name"),
			Entry("a number into bytes", xjson.Field{DataType: telem.BytesT}, `1`,
				"expected a base64 string, got a number"),
			Entry("text that is not base64", xjson.Field{DataType: telem.BytesT},
				`"a*b="`, "not canonical base64"),
			Entry("base64 without padding", xjson.Field{DataType: telem.BytesT},
				`"YQ"`, "not canonical base64"),
			Entry("base64 with padding bits set", xjson.Field{DataType: telem.BytesT},
				`"YR=="`, "not canonical base64"),
			Entry("base64 with a line feed", xjson.Field{DataType: telem.BytesT},
				`"Y\nQ=="`, "base64 must not hold a line break"),
			Entry("base64 with a carriage return", xjson.Field{DataType: telem.BytesT},
				`"YQ==\r"`, "base64 must not hold a line break"),
			Entry("a fraction that a float rounds away from an integer range",
				xjson.Field{DataType: telem.Float64T, Range: new(telem.Int64T)},
				`9007199254740993.5`, "9007199254740993.5 is not an integer"),
			Entry("a negative number outside an unsigned range",
				xjson.Field{DataType: telem.Int64T, Range: new(telem.Uint64T)}, `-1`,
				"-1 is out of range for uint64"),
			Entry("a whole decimal past an integer range",
				xjson.Field{DataType: telem.Float64T, Range: new(telem.Int64T)}, `1e19`,
				"10000000000000000000 is out of range for int64"),
		)

		It("Should reject a data type that no JSON value converts to", func() {
			Expect(xjson.NewDecoder(xjson.Field{DataType: "custom"})).Error().
				To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring("cannot convert a JSON value to")),
				))
		})

		It("Should reject a range that is not an integer data type", func() {
			Expect(xjson.NewDecoder(xjson.Field{
				DataType: telem.Float64T,
				Range:    new(telem.Float32T),
			})).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(
					"range float32 is not an integer data type",
				)),
			))
		})

		DescribeTable("Should convert a float into a sample",
			func(f xjson.Field, v float64, expected []byte) {
				d := MustSucceed(xjson.NewDecoder(f))
				Expect(d.AppendFloat(nil, v)).To(Equal(expected))
			},
			Entry("a float64", xjson.Field{DataType: telem.Float64T}, 0.1, sample(0.1)),
			Entry("a float32", xjson.Field{DataType: telem.Float32T}, 0.25,
				sample[float32](0.25)),
			Entry("a float past the largest float32 that rounds to it",
				xjson.Field{DataType: telem.Float32T}, 3.4028235e38,
				sample[float32](math.MaxFloat32)),
			Entry("a whole float into an integer", xjson.Field{DataType: telem.Int16T},
				-3.0, sample[int16](-3)),
			Entry("a whole float in an integer range",
				xjson.Field{DataType: telem.Float64T, Range: new(telem.Int64T)}, 4.0,
				sample(4.0)),
			Entry("NaN into a float32", xjson.Field{DataType: telem.Float32T},
				math.NaN(), sample(float32(math.NaN()))),
			Entry("infinity into a float64", xjson.Field{DataType: telem.Float64T},
				math.Inf(-1), sample(math.Inf(-1))),
		)

		DescribeTable("Should reject a float that does not convert",
			func(f xjson.Field, v float64, message string) {
				d := MustSucceed(xjson.NewDecoder(f))
				Expect(d.AppendFloat(nil, v)).Error().To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(message)),
				))
			},
			Entry("NaN into an integer", xjson.Field{DataType: telem.Int32T},
				math.NaN(), "NaN is not an integer"),
			Entry("infinity into an integer", xjson.Field{DataType: telem.Int64T},
				math.Inf(1), "Infinity is out of range for int64"),
			Entry("a float past a float32", xjson.Field{DataType: telem.Float32T},
				1e39, "1e+39 overflows float32"),
			Entry("a fraction into an integer", xjson.Field{DataType: telem.Int32T},
				1.5, "1.5 is not an integer"),
			Entry("a fraction outside an integer range",
				xjson.Field{DataType: telem.Float64T, Range: new(telem.Int64T)}, 2.5,
				"2.5 is not an integer"),
			Entry("a float into a string", xjson.Field{DataType: telem.StringT}, 1.0,
				"cannot convert a float to string"),
		)

		DescribeTable(
			"Should reject an enum value that does not convert",
			func(dt telem.DataType, en xjson.Enum, message string) {
				f := xjson.Field{
					DataType:   dt,
					TimeFormat: payload.TimeFormatISO8601,
					Type:       xjson.String,
					Enums:      []xjson.Enum{en},
				}
				matcher := SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(message)),
				)
				Expect(xjson.NewDecoder(f)).Error().To(matcher)
				Expect(xjson.NewEncoder(f)).Error().To(matcher)
			},
			Entry(
				"a fraction into an integer",
				telem.Uint8T,
				xjson.NewEnum("HALF", 0.5),
				`enum label "HALF": 0.5 is not an integer`,
			),
			Entry(
				"a value past the data type",
				telem.Int8T,
				xjson.NewEnum("BIG", int64(128)),
				"128 is out of range for int8",
			),
			Entry(
				"a NaN into an integer",
				telem.Int32T,
				xjson.NewEnum("FAULT", math.NaN()),
				"NaN is not an integer",
			),
			Entry(
				"a fraction into a boolean",
				telem.BooleanT,
				xjson.NewEnum("HALF", 0.5),
				"0.5 is not a boolean",
			),
			Entry("a negative number into a boolean", telem.BooleanT,
				xjson.NewEnum("ERR", int64(-1)), "-1 is not a boolean"),
			Entry(
				"a NaN into a boolean",
				telem.BooleanT,
				xjson.NewEnum("FAULT", math.NaN()),
				"NaN is not a boolean",
			),
			Entry("a number into a string", telem.StringT, xjson.NewEnum("ON", 1.0),
				"a float64 value does not convert to string"),
			Entry("a string into a number", telem.Float64T, xjson.NewEnum("ON", "1"),
				"a string value does not convert to float64"),
			Entry("a timestamp", telem.TimestampT, xjson.NewEnum("EPOCH", int64(0)),
				"a int64 value does not convert to timestamp"),
		)

		It("Should append samples one after another", func() {
			d := MustSucceed(xjson.NewDecoder(xjson.Field{DataType: telem.StringT}))
			dst := MustSucceed(d.Append(nil, jsontext.Value(`"a"`)))
			dst = MustSucceed(d.Append(dst, jsontext.Value(`"bc"`)))
			Expect(dst).To(Equal(append(text("a"), text("bc")...)))
		})

		DescribeTable("Should report whether a JSON value is the label of an enum",
			func(f xjson.Field, raw string, expected bool) {
				d := MustSucceed(xjson.NewDecoder(f))
				Expect(d.Labeled(jsontext.Value(raw))).To(Equal(expected))
			},
			Entry("a label", xjson.Field{DataType: telem.Float64T, Enums: onOff},
				`"ON"`, true),
			Entry("a label that holds an escape",
				xjson.Field{DataType: telem.Float64T, Enums: onOff}, `"\u004fN"`, true),
			Entry("a string that is not a label",
				xjson.Field{DataType: telem.Float64T, Enums: onOff}, `"1"`, false),
			Entry("a field with no enums", xjson.Field{DataType: telem.Float64T},
				`"ON"`, false),
			Entry("a value that is not a string",
				xjson.Field{DataType: telem.Float64T, Enums: onOff}, `1`, false),
		)
	})

	Describe("Encoder", func() {
		DescribeTable("Should convert a sample into a JSON value",
			func(f xjson.Field, s []byte, expected string) {
				e := MustSucceed(xjson.NewEncoder(f))
				Expect(string(MustSucceed(e.Append(nil, s)))).To(Equal(expected))
			},
			Entry("a whole float", xjson.Field{DataType: telem.Float64T},
				sample(100000.0), "100000"),
			Entry("a fraction", xjson.Field{DataType: telem.Float64T}, sample(0.1),
				"0.1"),
			Entry("negative zero", xjson.Field{DataType: telem.Float64T},
				sample(math.Copysign(0, -1)), "-0"),
			Entry("a large float", xjson.Field{DataType: telem.Float64T}, sample(1e21),
				"1e+21"),
			Entry("a small float", xjson.Field{DataType: telem.Float64T},
				sample(1e-7), "1e-7"),
			Entry("the largest uint64", xjson.Field{DataType: telem.Uint64T},
				sample[uint64](math.MaxUint64), "18446744073709551615"),
			Entry("a negative int16", xjson.Field{DataType: telem.Int16T},
				sample[int16](-300), "-300"),
			Entry("a number as a boolean",
				xjson.Field{DataType: telem.Uint8T, Type: xjson.Boolean},
				sample[uint8](2), "true"),
			Entry("a number as a string",
				xjson.Field{DataType: telem.Float32T, Type: xjson.String},
				sample[float32](0.5), `"0.5"`),
			Entry("a float32 as a string at its own precision",
				xjson.Field{DataType: telem.Float32T, Type: xjson.String},
				sample[float32](0.1), `"0.1"`),
			Entry("a large float as a string without an exponent",
				xjson.Field{DataType: telem.Float64T, Type: xjson.String},
				sample(1e10), `"10000000000"`),
			Entry("a small float as a string with an exponent",
				xjson.Field{DataType: telem.Float64T, Type: xjson.String},
				sample(1.5e-7), `"1.5e-7"`),
			Entry("a value as its enum label",
				xjson.Field{DataType: telem.Uint8T, Type: xjson.String, Enums: onOff},
				sample[uint8](1), `"ON"`),
			Entry("a value with no enum label as text",
				xjson.Field{DataType: telem.Uint8T, Type: xjson.String, Enums: onOff},
				sample[uint8](5), `"5"`),
			Entry("an enum label for a number",
				xjson.Field{DataType: telem.Float64T, Enums: onOff}, sample(1.0),
				`"ON"`),
			Entry("an int64 past 2^53 by its exact enum",
				xjson.Field{
					DataType: telem.Int64T,
					Type:     xjson.String,
					Enums: []xjson.Enum{
						xjson.NewEnum("LOW", int64(past2To53-1)),
						xjson.NewEnum("HIGH", int64(past2To53)),
					},
				},
				sample[int64](past2To53), `"HIGH"`),
			Entry("a uint64 by its exact enum",
				xjson.Field{
					DataType: telem.Uint64T,
					Type:     xjson.String,
					Enums: []xjson.Enum{
						xjson.NewEnum("LOW", uint64(math.MaxUint64-1)),
						xjson.NewEnum("HIGH", uint64(math.MaxUint64)),
					},
				},
				sample[uint64](math.MaxUint64), `"HIGH"`),
			Entry("negative zero as the enum of zero",
				xjson.Field{DataType: telem.Float64T, Type: xjson.String, Enums: onOff},
				sample(math.Copysign(0, -1)), `"OFF"`),
			Entry("any NaN as the NaN enum",
				xjson.Field{
					DataType: telem.Float32T,
					Enums:    []xjson.Enum{xjson.NewEnum("FAULT", math.NaN())},
				},
				sample(math.Float32frombits(0x7fc00001)), `"FAULT"`),
			Entry("infinity as its enum",
				xjson.Field{
					DataType: telem.Float64T,
					Enums:    []xjson.Enum{xjson.NewEnum("OVER", math.Inf(1))},
				},
				sample(math.Inf(1)), `"OVER"`),
			Entry("a float32 infinity as its enum",
				xjson.Field{
					DataType: telem.Float32T,
					Enums:    []xjson.Enum{xjson.NewEnum("UNDER", math.Inf(-1))},
				},
				sample(float32(math.Inf(-1))), `"UNDER"`),
			Entry("a float enum narrowed to a float32",
				xjson.Field{
					DataType: telem.Float32T,
					Type:     xjson.String,
					Enums:    []xjson.Enum{xjson.NewEnum("TENTH", 0.1)},
				},
				sample(float32(0.1)), `"TENTH"`),
			Entry("a string by its enum",
				xjson.Field{
					DataType: telem.StringT,
					Type:     xjson.String,
					Enums:    []xjson.Enum{xjson.NewEnum("ON", "1")},
				},
				[]byte("1"), `"ON"`),
			Entry("a boolean by its enum",
				xjson.Field{
					DataType: telem.BooleanT,
					Type:     xjson.Boolean,
					Enums:    []xjson.Enum{xjson.NewEnum("ON", true)},
				},
				[]byte{1}, `"ON"`),
			Entry("NaN as text",
				xjson.Field{DataType: telem.Float64T, Type: xjson.String},
				sample(math.NaN()), `"NaN"`),
			Entry("infinity as text",
				xjson.Field{DataType: telem.Float32T, Type: xjson.String},
				sample(float32(math.Inf(1))), `"Infinity"`),
			Entry("negative infinity as text",
				xjson.Field{DataType: telem.Float64T, Type: xjson.String},
				sample(math.Inf(-1)), `"-Infinity"`),
			Entry("infinity as a boolean",
				xjson.Field{DataType: telem.Float64T, Type: xjson.Boolean},
				sample(math.Inf(-1)), "true"),
			Entry("a string", xjson.Field{DataType: telem.StringT, Type: xjson.String},
				[]byte("a\"b"), `"a\"b"`),
			Entry("a UUID", xjson.Field{DataType: telem.UUIDT, Type: xjson.String},
				id[:], `"`+id.String()+`"`),
			Entry("bytes as base64",
				xjson.Field{DataType: telem.BytesT, Type: xjson.String},
				[]byte{0x00, 0xff, 0x3f}, `"AP8/"`),
			Entry("empty bytes",
				xjson.Field{DataType: telem.BytesT, Type: xjson.String},
				[]byte{}, `""`),
			Entry(
				"an ISO 8601 timestamp",
				xjson.Field{
					DataType:   telem.TimestampT,
					TimeFormat: payload.TimeFormatISO8601,
				},
				sample(telem.TimeStamp(1500000006)),
				`"1970-01-01T00:00:01.500000006Z"`,
			),
			Entry(
				"Unix seconds with every digit",
				xjson.Field{
					DataType:   telem.TimestampT,
					TimeFormat: payload.TimeFormatUnixSec,
				},
				sample(telem.TimeStamp(1767323045123456789)),
				"1767323045.123456789",
			),
			Entry("whole Unix milliseconds",
				xjson.Field{
					DataType:   telem.TimestampT,
					TimeFormat: payload.TimeFormatUnixMs,
				},
				sample(telem.TimeStamp(5000000)), "5"),
			Entry(
				"negative Unix seconds",
				xjson.Field{
					DataType:   telem.TimestampT,
					TimeFormat: payload.TimeFormatUnixSec,
				},
				sample(telem.TimeStamp(-500000000)),
				"-0.5",
			),
			Entry("Unix nanoseconds",
				xjson.Field{
					DataType:   telem.TimestampT,
					TimeFormat: payload.TimeFormatUnixNs,
				},
				sample(telem.TimeStamp(math.MinInt64)), "-9223372036854775808"),
		)

		DescribeTable("Should reject a sample with no JSON value",
			func(f xjson.Field, s []byte, message string) {
				e := MustSucceed(xjson.NewEncoder(f))
				Expect(e.Append(nil, s)).Error().To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(message)),
				))
			},
			Entry("NaN", xjson.Field{DataType: telem.Float64T}, sample(math.NaN()),
				"NaN is not a JSON number"),
			Entry("infinity", xjson.Field{DataType: telem.Float32T},
				sample(float32(math.Inf(1))), "Infinity is not a JSON number"),
			Entry("NaN with no enum",
				xjson.Field{DataType: telem.Float64T, Enums: onOff},
				sample(math.NaN()), "NaN is not a JSON number"),
			Entry("NaN as a boolean",
				xjson.Field{DataType: telem.Float32T, Type: xjson.Boolean},
				sample(float32(math.NaN())), "NaN is not a JSON boolean"),
		)

		DescribeTable("Should return the number of a sample",
			func(dt telem.DataType, s []byte, expected float64) {
				e := MustSucceed(xjson.NewEncoder(xjson.Field{DataType: dt}))
				n, ok := MustSucceed2(e.Number(s))
				Expect(ok).To(BeTrue())
				Expect(math.Float64bits(n.Float64())).
					To(Equal(math.Float64bits(expected)))
			},
			Entry("a float64", telem.Float64T, sample(0.1), 0.1),
			Entry("a float32 at its own value", telem.Float32T, sample(float32(0.1)),
				float64(float32(0.1))),
			Entry("negative zero", telem.Float64T, sample(math.Copysign(0, -1)),
				math.Copysign(0, -1)),
			Entry("a negative int16", telem.Int16T, sample[int16](-300), -300.0),
			Entry("a true boolean", telem.BooleanT, []byte{2}, 1.0),
		)

		It("Should return an integer sample exactly", func() {
			e := MustSucceed(xjson.NewEncoder(xjson.Field{DataType: telem.Uint64T}))
			n, ok := MustSucceed2(e.Number(sample[uint64](math.MaxUint64)))
			Expect(ok).To(BeTrue())
			Expect(MustBeOK(n.Uint64())).To(Equal(uint64(math.MaxUint64)))
		})

		It("Should return no number for a sample that matches an enum", func() {
			e := MustSucceed(xjson.NewEncoder(
				xjson.Field{DataType: telem.Float64T, Enums: onOff},
			))
			_, ok := MustSucceed2(e.Number(sample(1.0)))
			Expect(ok).To(BeFalse())
		})

		DescribeTable("Should reject a sample with no JSON number",
			func(f xjson.Field, s []byte, message string) {
				e := MustSucceed(xjson.NewEncoder(f))
				Expect(e.Number(s)).Error().To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(message)),
				))
			},
			Entry("NaN", xjson.Field{DataType: telem.Float64T}, sample(math.NaN()),
				"NaN is not a JSON number"),
			Entry("negative infinity", xjson.Field{DataType: telem.Float32T},
				sample(float32(math.Inf(-1))), "-Infinity is not a JSON number"),
			Entry("NaN with no enum",
				xjson.Field{DataType: telem.Float64T, Enums: onOff},
				sample(math.NaN()), "NaN is not a JSON number"),
		)

		DescribeTable("Should reject a JSON type that cannot hold the data type",
			func(dt telem.DataType, t xjson.Type) {
				Expect(xjson.NewEncoder(xjson.Field{DataType: dt, Type: t})).Error().
					To(SatisfyAll(
						MatchError(validate.ErrValidation),
						MatchError(ContainSubstring("only serializes as a string")),
					))
			},
			Entry("a string as a number", telem.StringT, xjson.Number),
			Entry("a UUID as a boolean", telem.UUIDT, xjson.Boolean),
			Entry("JSON as a number", telem.JSONT, xjson.Number),
			Entry("bytes as a number", telem.BytesT, xjson.Number),
		)

		It("Should reject video, which no JSON value holds", func() {
			f := xjson.Field{DataType: telem.VideoT, Type: xjson.String}
			Expect(xjson.NewEncoder(f)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("cannot convert video to a JSON value")),
			))
		})
	})

	It("Should round trip bytes through base64", func() {
		f := xjson.Field{DataType: telem.BytesT, Type: xjson.String}
		data := make([]byte, 256)
		for i := range data {
			data[i] = byte(i)
		}
		raw := MustSucceed(MustSucceed(xjson.NewEncoder(f)).Append(nil, data))
		Expect(MustSucceed(xjson.NewDecoder(f)).Append(nil, jsontext.Value(raw))).
			To(Equal(telem.MarshalVariableSample(data)))
	})
})
