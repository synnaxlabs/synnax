// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package msgpack_test

import (
	"bytes"
	"encoding/hex"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"math"
	"reflect"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	xmsgpack "github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
	"github.com/vmihailenco/msgpack/v5"
)

type toEncode struct {
	Value int
}

// rejected fails every decode with a validation error.
type rejected struct{}

func (*rejected) DecodeMsgpack(*msgpack.Decoder) error {
	return errors.Wrap(validate.ErrValidation, "rejected")
}

// decoderOf returns a decoder over the msgpack encoding of value.
func decoderOf(value any) *msgpack.Decoder {
	GinkgoHelper()
	return msgpack.NewDecoder(bytes.NewReader(MustSucceed(msgpack.Marshal(value))))
}

var _ = Describe("Codec", func() {
	It("Should keep a validation error in the error chain", func() {
		err := xmsgpack.Codec.Decode([]byte{0x80}, &rejected{})
		Expect(err).To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("failed to decode")),
		))
		codec := errors.NewCodec(validate.ErrorProvider())
		Expect(codec.Encode(err, false).Type).To(Equal("sy.validation"))
	})

	It("Should name the decoded type when a stream does not decode", func() {
		Expect(xmsgpack.Codec.DecodeStream(bytes.NewReader([]byte{0xc1}), &toEncode{})).
			To(MatchError(ContainSubstring("failed to decode msgpack_test.toEncode")))
	})

	Describe("ContentType", func() {
		It("Should report the MessagePack content type", func() {
			Expect(xmsgpack.Codec.ContentType()).To(Equal("application/msgpack"))
		})
	})
	It("Should encode and decode", func() {
		b := MustSucceed(xmsgpack.Codec.Encode(toEncode{1}))
		var d toEncode
		Expect(xmsgpack.Codec.Decode(b, &d)).To(Succeed())
		Expect(d).To(Equal(toEncode{1}))
		var d2 toEncode
		Expect(xmsgpack.Codec.DecodeStream(bytes.NewReader(b), &d2)).To(Succeed())
		Expect(d2).To(Equal(toEncode{1}))
	})
	It("Should add error info with custom type", func() {
		type custom struct {
			Chan  chan int
			Value int
		}
		Expect(xmsgpack.Codec.Encode(custom{Chan: make(chan int)})).Error().
			To(MatchError(ContainSubstring("failed to encode msgpack_test.custom")))
	})
	It("Should keep the value out of encoding errors", func() {
		type credentials struct {
			Password string
			Chan     chan int
		}
		value := credentials{Password: "fake-secret", Chan: make(chan int)}
		noSecret := SatisfyAll(
			MatchError(ContainSubstring("failed to encode msgpack_test.credentials")),
			WithTransform(
				func(err error) string { return fmt.Sprintf("%+v", err) },
				Not(ContainSubstring("fake-secret")),
			),
		)
		Expect(xmsgpack.Codec.Encode(value)).Error().To(noSecret)
		Expect(xmsgpack.Codec.Encode(&value)).Error().To(noSecret)
		Expect(xmsgpack.Codec.EncodeStream(&bytes.Buffer{}, value)).To(noSecret)
	})
	It("Should include a stack trace on encoding errors", func() {
		_, err := xmsgpack.Codec.Encode(make(chan int))
		Expect(err).To(MatchError(ContainSubstring("failed to encode chan int")))
		stack := errors.GetStackTrace(err)
		Expect(stack.String()).ToNot(BeEmpty())
		Expect(stack.String()).To(ContainSubstring(".go"))
	})
	It("Should include a stack trace on decoding errors", func() {
		var d toEncode
		err := xmsgpack.Codec.Decode([]byte("invalid"), &d)
		Expect(err).To(MatchError(ContainSubstring("failed to decode")))
		stack := errors.GetStackTrace(err)
		Expect(stack.String()).ToNot(BeEmpty())
		Expect(stack.String()).To(ContainSubstring(".go"))
	})
})

var _ = Describe("Struct tags", func() {
	type jsonTagged struct {
		Name    string `json:"name"`
		Count   int    `json:"count,omitzero"`
		Skipped string `json:"-"`
	}
	// preOrcRow is a row as a Core before Orc wrote it: the plain library encodes a
	// map keyed by the field names.
	preOrcRow := func(v map[string]any) []byte {
		GinkgoHelper()
		return MustSucceed(msgpack.Marshal(v))
	}

	It("Should decode a pre-Orc row by the json tags", func() {
		row := preOrcRow(map[string]any{"name": "valve", "count": 3, "Skipped": "x"})
		var got jsonTagged
		Expect(xmsgpack.Codec.Decode(row, &got)).To(Succeed())
		Expect(got).To(Equal(jsonTagged{Name: "valve", Count: 3}))
	})

	It("Should decode a stream by the json tags", func() {
		row := preOrcRow(map[string]any{"name": "valve"})
		var got jsonTagged
		Expect(xmsgpack.Codec.DecodeStream(bytes.NewReader(row), &got)).
			To(Succeed())
		Expect(got.Name).To(Equal("valve"))
	})

	It("Should prefer a msgpack tag over a json tag", func() {
		type bothTagged struct {
			Name string `json:"name" msgpack:"Name"`
		}
		row := preOrcRow(map[string]any{"Name": "pump", "name": "valve"})
		var got bothTagged
		Expect(xmsgpack.Unmarshal(row, &got)).To(Succeed())
		Expect(got.Name).To(Equal("pump"))
	})

	It("Should use the Go field name when a field has no tag", func() {
		type untagged struct{ Name string }
		row := preOrcRow(map[string]any{"Name": "pump"})
		var got untagged
		Expect(xmsgpack.Unmarshal(row, &got)).To(Succeed())
		Expect(got.Name).To(Equal("pump"))
	})

	It("Should encode by the json tags", func() {
		b := MustSucceed(xmsgpack.Marshal(jsonTagged{Name: "valve", Skipped: "x"}))
		var got map[string]any
		Expect(msgpack.Unmarshal(b, &got)).To(Succeed())
		Expect(got).To(Equal(map[string]any{"name": "valve", "count": int8(0)}))
	})
})

var _ = Describe("EncodedJSON", func() {
	Describe("NewEncodedJSON", func() {
		It("Should encode a struct by its JSON tags", func() {
			type result struct {
				Topics []string `json:"topics"`
				Count  int      `json:"count"`
			}
			encoded := MustSucceed(xmsgpack.NewEncodedJSON(
				result{Topics: []string{"plant/line1"}, Count: 2},
			))
			Expect(encoded).To(Equal(xmsgpack.EncodedJSON{
				"topics": []any{"plant/line1"},
				"count":  2.0,
			}))
			var decoded result
			Expect(encoded.Unmarshal(&decoded)).To(Succeed())
			Expect(decoded.Count).To(Equal(2))
		})
		It("Should reject a value that is not a JSON object", func() {
			Expect(xmsgpack.NewEncodedJSON(3)).Error().
				To(MatchError(ContainSubstring("int does not marshal to a JSON object")))
		})
	})

	It("Should round-trip through msgpack encoding and decoding", func() {
		original := xmsgpack.EncodedJSON{"key": "value", "count": int64(42)}
		b := MustSucceed(msgpack.Marshal(original))
		var result xmsgpack.EncodedJSON
		Expect(msgpack.Unmarshal(b, &result)).To(Succeed())
		Expect(result).To(Equal(original))
	})
	It("Should decode a JSON string for backwards compatibility", func() {
		jsonStr := `{"key":"value","count":42}`
		b := MustSucceed(msgpack.Marshal(jsonStr))
		var result xmsgpack.EncodedJSON
		Expect(msgpack.Unmarshal(b, &result)).To(Succeed())
		Expect(result).To(Equal(xmsgpack.EncodedJSON{"key": "value", "count": 42.0}))
	})
	It(
		"Should decode a struct field from a JSON string for backwards compatibility",
		func() {
			type oldConfig struct {
				Name   string `msgpack:"name"`
				Schema string `msgpack:"schema"`
			}
			type newConfig struct {
				Name   string               `msgpack:"name"`
				Schema xmsgpack.EncodedJSON `msgpack:"schema"`
			}
			old := oldConfig{
				Name:   "test",
				Schema: `{"field":"value"}`,
			}
			b := MustSucceed(msgpack.Marshal(old))
			var result newConfig
			Expect(msgpack.Unmarshal(b, &result)).To(Succeed())
			Expect(result).To(Equal(newConfig{
				Name:   "test",
				Schema: xmsgpack.EncodedJSON{"field": "value"},
			}))
		},
	)
	It("Should decode nil to nil", func() {
		b := MustSucceed(msgpack.Marshal(nil))
		var result xmsgpack.EncodedJSON
		Expect(msgpack.Unmarshal(b, &result)).To(Succeed())
		Expect(result).To(BeNil())
	})
	It("Should handle map[any]any with string keys", func() {
		m := map[string]any{"key": "value"}
		dec := decoderOf(m)
		dec.SetMapDecoder(func(dec *msgpack.Decoder) (any, error) {
			return dec.DecodeUntypedMap()
		})
		var result xmsgpack.EncodedJSON
		Expect(result.DecodeMsgpack(dec)).To(Succeed())
		Expect(result["key"]).To(Equal("value"))
	})
	It("Should work as a struct field with map data", func() {
		type config struct {
			Name   string               `msgpack:"name"`
			Schema xmsgpack.EncodedJSON `msgpack:"schema"`
		}
		original := config{
			Name:   "test",
			Schema: xmsgpack.EncodedJSON{"field": "value"},
		}
		b := MustSucceed(msgpack.Marshal(original))
		var result config
		Expect(msgpack.Unmarshal(b, &result)).To(Succeed())
		Expect(result).To(Equal(original))
	})
	It("Should decode an empty string to an empty map", func() {
		b := MustSucceed(msgpack.Marshal(""))
		var result xmsgpack.EncodedJSON
		Expect(msgpack.Unmarshal(b, &result)).To(Succeed())
		Expect(result).To(BeEmpty())
	})
	It("Should decode an empty string struct field to an empty map", func() {
		type oldConfig struct {
			Name   string `msgpack:"name"`
			Schema string `msgpack:"schema"`
		}
		type newConfig struct {
			Name   string               `msgpack:"name"`
			Schema xmsgpack.EncodedJSON `msgpack:"schema"`
		}
		old := oldConfig{Name: "test", Schema: ""}
		b := MustSucceed(msgpack.Marshal(old))
		var result newConfig
		Expect(msgpack.Unmarshal(b, &result)).To(Succeed())
		Expect(result).To(Equal(newConfig{
			Name:   "test",
			Schema: xmsgpack.EncodedJSON{},
		}))
	})
	It("Should replace a lone surrogate in a stored record with U+FFFD", func() {
		// A workspace as a 0.49.5 Core stored it, with a JSON string layout.
		b := MustSucceed(hex.DecodeString(
			"84a36b6579c41060b8f07d72ec4200b8b4d7acbfd9d3aca46e616d65a9737572726f" +
				"67617465a6617574686f72c41091232286a84b472497b6f871dbbddb58a66c61796f" +
				"7574bc7b226e6f7465223a2254616e6b205c7564383364206c6576656c227d",
		))
		var result struct {
			Layout xmsgpack.EncodedJSON `msgpack:"layout"`
		}
		Expect(msgpack.Unmarshal(b, &result)).To(Succeed())
		Expect(result.Layout).To(Equal(xmsgpack.EncodedJSON{"note": "Tank � level"}))
	})
	It("Should replace invalid UTF-8 in a JSON string with U+FFFD", func() {
		b := MustSucceed(msgpack.Marshal("{\"note\":\"Tank \xff level\"}"))
		var result xmsgpack.EncodedJSON
		Expect(msgpack.Unmarshal(b, &result)).To(Succeed())
		Expect(result).To(Equal(xmsgpack.EncodedJSON{"note": "Tank � level"}))
	})
	It("Should keep the last value of a duplicate key in a JSON string", func() {
		b := MustSucceed(msgpack.Marshal(`{"note":"first","note":"last"}`))
		var result xmsgpack.EncodedJSON
		Expect(msgpack.Unmarshal(b, &result)).To(Succeed())
		Expect(result).To(Equal(xmsgpack.EncodedJSON{"note": "last"}))
	})
	It("Should return an error for an invalid JSON string", func() {
		b := MustSucceed(msgpack.Marshal("not valid json"))
		var result xmsgpack.EncodedJSON
		Expect(
			msgpack.Unmarshal(b, &result),
		).To(MatchError(ContainSubstring("failed to unmarshal JSON string")))
	})
	It("Should return an error for unsupported types", func() {
		b := MustSucceed(msgpack.Marshal(42))
		var result xmsgpack.EncodedJSON
		Expect(
			msgpack.Unmarshal(b, &result),
		).To(MatchError(ContainSubstring("unsupported type")))
	})
	It("Should return an error for non-string map keys", func() {
		m := map[int]string{1: "a"}
		dec := decoderOf(m)
		dec.SetMapDecoder(func(dec *msgpack.Decoder) (any, error) {
			return dec.DecodeUntypedMap()
		})
		var result xmsgpack.EncodedJSON
		Expect(
			result.DecodeMsgpack(dec),
		).To(MatchError(ContainSubstring("non-string key")))
	})
	Describe("Unmarshal", func() {
		It("Should unmarshal into a typed struct", func() {
			type config struct {
				Name    string `json:"name"`
				Count   int    `json:"count"`
				Enabled bool   `json:"enabled"`
			}
			m := xmsgpack.EncodedJSON{
				"name":    "test",
				"count":   float64(42),
				"enabled": true,
			}
			var cfg config
			Expect(m.Unmarshal(&cfg)).To(Succeed())
			Expect(cfg).To(Equal(config{
				Name:    "test",
				Count:   42,
				Enabled: true,
			}))
		})
		It("Should handle nil map", func() {
			var m xmsgpack.EncodedJSON
			type config struct {
				Name string `json:"name"`
			}
			var cfg config
			Expect(m.Unmarshal(&cfg)).To(Succeed())
			Expect(cfg).To(Equal(config{}))
		})
		It("Should return an error for incompatible types", func() {
			m := xmsgpack.EncodedJSON{"count": "not a number"}
			type config struct {
				Count int `json:"count"`
			}
			semErr := MustBeOK(
				errors.AsType[*json.SemanticError](m.Unmarshal(&config{})),
			)
			Expect(semErr.JSONPointer).To(Equal(jsontext.Pointer("/count")))
			Expect(semErr.GoType).To(Equal(reflect.TypeFor[int]()))
		})
	})
	It("Should work with Codec", func() {
		jsonStr := `{"name":"test","value":123}`
		b := MustSucceed(xmsgpack.Codec.Encode(jsonStr))
		var result xmsgpack.EncodedJSON
		Expect(xmsgpack.Codec.Decode(b, &result)).To(Succeed())
		Expect(result).To(Equal(xmsgpack.EncodedJSON{"name": "test", "value": 123.0}))
	})
})

var _ = Describe("UnmarshalUint32", func() {
	DescribeTable("Should decode various types to uint32",
		func(value any, expected uint32) {
			dec := decoderOf(value)
			result := MustSucceed(xmsgpack.UnmarshalUint32(dec))
			Expect(result).To(Equal(expected))
		},
		Entry("uint64", uint64(123456), uint32(123456)),
		Entry("uint32", uint32(123456), uint32(123456)),
		Entry("uint16", uint16(1234), uint32(1234)),
		Entry("uint8", uint8(123), uint32(123)),
		Entry("int64", int64(123456), uint32(123456)),
		Entry("int32", int32(123456), uint32(123456)),
		Entry("int16", int16(1234), uint32(1234)),
		Entry("int8", int8(123), uint32(123)),
		Entry("int", int(123456), uint32(123456)),
		Entry("float64", float64(65536), uint32(65536)),
		Entry("float32", float32(1234), uint32(1234)),
		Entry("string", "65537", uint32(65537)),
	)
	It("Should return an error for unsupported types", func() {
		dec := decoderOf(map[string]int{"a": 1})
		Expect(xmsgpack.UnmarshalUint32(dec)).Error().
			To(MatchError(ContainSubstring("cannot unmarshal")))
	})
	It("Should return an error for invalid string", func() {
		dec := decoderOf("invalid")
		Expect(xmsgpack.UnmarshalUint32(dec)).Error().
			To(MatchError(ContainSubstring("invalid")))
	})
	DescribeTable("Should return an error for negative values",
		func(value any) {
			dec := decoderOf(value)
			Expect(xmsgpack.UnmarshalUint32(dec)).Error().
				To(MatchError(Or(ContainSubstring("negative"), ContainSubstring("out of uint32 range"))))
		},
		Entry("negative int64", int64(-1)),
		Entry("negative int32", int32(-1)),
		Entry("negative int16", int16(-1)),
		Entry("negative int8", int8(-1)),
		Entry("negative int", int(-1)),
		Entry("negative float64", float64(-1.5)),
		Entry("negative float32", float32(-1.5)),
	)
	DescribeTable("Should return an error for overflow values",
		func(value any) {
			dec := decoderOf(value)
			Expect(xmsgpack.UnmarshalUint32(dec)).Error().
				To(MatchError(Or(ContainSubstring("exceeds uint32 max"), ContainSubstring("out of uint32 range"))))
		},
		Entry("uint64 overflow", uint64(5000000000)),
		Entry("int64 overflow", int64(5000000000)),
		Entry("float64 overflow", float64(5000000000)),
		Entry("float64 at 2^32", float64(1<<32)),
		Entry("float32 at 2^32", float32(1<<32)),
		Entry("float64 positive infinity", math.Inf(1)),
		Entry("float32 positive infinity", float32(math.Inf(1))),
	)
	DescribeTable("Should return an error for NaN",
		func(value any) {
			Expect(xmsgpack.UnmarshalUint32(decoderOf(value))).Error().
				To(MatchError(ContainSubstring("out of uint32 range")))
		},
		Entry("float64", math.NaN()),
		Entry("float32", float32(math.NaN())),
	)
})

var _ = Describe("UnmarshalUint64", func() {
	DescribeTable("Should decode various types to uint64",
		func(value any, expected uint64) {
			dec := decoderOf(value)
			result := MustSucceed(xmsgpack.UnmarshalUint64(dec))
			Expect(result).To(Equal(expected))
		},
		Entry("uint64", uint64(12345678901234), uint64(12345678901234)),
		Entry("uint32", uint32(123456), uint64(123456)),
		Entry("uint16", uint16(1234), uint64(1234)),
		Entry("uint8", uint8(123), uint64(123)),
		Entry("int64", int64(12345678901234), uint64(12345678901234)),
		Entry("int32", int32(123456), uint64(123456)),
		Entry("int16", int16(1234), uint64(1234)),
		Entry("int8", int8(123), uint64(123)),
		Entry("int", int(123456789), uint64(123456789)),
		Entry("float64", float64(123456), uint64(123456)),
		Entry("float32", float32(1234), uint64(1234)),
		Entry("string", "281543696187399", uint64(281543696187399)),
	)
	It("Should return an error for unsupported types", func() {
		dec := decoderOf([]int{1, 2, 3})
		Expect(xmsgpack.UnmarshalUint64(dec)).Error().
			To(MatchError(ContainSubstring("cannot unmarshal")))
	})
	It("Should return an error for invalid string", func() {
		dec := decoderOf("not-a-number")
		Expect(xmsgpack.UnmarshalUint64(dec)).Error().
			To(MatchError(ContainSubstring("invalid")))
	})
	DescribeTable("Should return an error for negative values",
		func(value any) {
			dec := decoderOf(value)
			Expect(xmsgpack.UnmarshalUint64(dec)).Error().
				To(MatchError(ContainSubstring("negative")))
		},
		Entry("negative int64", int64(-1)),
		Entry("negative int32", int32(-1)),
		Entry("negative int16", int16(-1)),
		Entry("negative int8", int8(-1)),
		Entry("negative int", int(-1)),
		Entry("negative float64", float64(-1.5)),
		Entry("negative float32", float32(-1.5)),
	)
	DescribeTable("Should return an error for a float outside the uint64 range",
		func(value any) {
			Expect(xmsgpack.UnmarshalUint64(decoderOf(value))).Error().
				To(MatchError(ContainSubstring("out of uint64 range")))
		},
		Entry("float64 at 2^64", math.Pow(2, 64)),
		Entry("float64 above 2^64", float64(1e20)),
		Entry("float64 positive infinity", math.Inf(1)),
		Entry("float64 NaN", math.NaN()),
		Entry("float32 at 2^64", float32(math.Pow(2, 64))),
		Entry("float32 positive infinity", float32(math.Inf(1))),
		Entry("float32 NaN", float32(math.NaN())),
	)
	It("Should decode the largest float64 below 2^64", func() {
		Expect(xmsgpack.UnmarshalUint64(decoderOf(math.Nextafter(math.Pow(2, 64), 0)))).
			To(Equal(uint64(math.MaxUint64 - 2047)))
	})
})
