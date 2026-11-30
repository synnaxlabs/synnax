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
			To(MatchError(
				SatisfyAll(
					ContainSubstring("failed to encode value"),
					ContainSubstring("kind=struct, type=msgpack_test.custom"),
				),
			))
	})
	It("Should include a stack trace on encoding errors", func() {
		_, err := xmsgpack.Codec.Encode(make(chan int))
		Expect(err).To(MatchError(ContainSubstring("failed to encode value")))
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

var _ = Describe("UnmarshalUint32", func() {
	DescribeTable("Should decode various types to uint32",
		func(value any, expected uint32) {
			b := MustSucceed(msgpack.Marshal(value))
			dec := msgpack.NewDecoder(bytes.NewReader(b))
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
		b := MustSucceed(msgpack.Marshal(map[string]int{"a": 1}))
		dec := msgpack.NewDecoder(bytes.NewReader(b))
		Expect(
			xmsgpack.UnmarshalUint32(dec),
		).Error().
			To(MatchError(ContainSubstring("cannot unmarshal")))
	})
	It("Should return an error for invalid string", func() {
		b := MustSucceed(msgpack.Marshal("invalid"))
		dec := msgpack.NewDecoder(bytes.NewReader(b))
		Expect(
			xmsgpack.UnmarshalUint32(dec),
		).Error().
			To(MatchError(ContainSubstring("invalid")))
	})
	DescribeTable("Should return an error for negative values",
		func(value any) {
			b := MustSucceed(msgpack.Marshal(value))
			dec := msgpack.NewDecoder(bytes.NewReader(b))
			Expect(
				xmsgpack.UnmarshalUint32(dec),
			).Error().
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
			b := MustSucceed(msgpack.Marshal(value))
			dec := msgpack.NewDecoder(bytes.NewReader(b))
			Expect(
				xmsgpack.UnmarshalUint32(dec),
			).Error().
				To(MatchError(Or(ContainSubstring("exceeds uint32 max"), ContainSubstring("out of uint32 range"))))
		},
		Entry("uint64 overflow", uint64(5000000000)),
		Entry("int64 overflow", int64(5000000000)),
		Entry("float64 overflow", float64(5000000000)),
	)
})

var _ = Describe("UnmarshalUint64", func() {
	DescribeTable("Should decode various types to uint64",
		func(value any, expected uint64) {
			b := MustSucceed(msgpack.Marshal(value))
			dec := msgpack.NewDecoder(bytes.NewReader(b))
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
		b := MustSucceed(msgpack.Marshal([]int{1, 2, 3}))
		dec := msgpack.NewDecoder(bytes.NewReader(b))
		Expect(
			xmsgpack.UnmarshalUint64(dec),
		).Error().
			To(MatchError(ContainSubstring("cannot unmarshal")))
	})
	It("Should return an error for invalid string", func() {
		b := MustSucceed(msgpack.Marshal("not-a-number"))
		dec := msgpack.NewDecoder(bytes.NewReader(b))
		Expect(
			xmsgpack.UnmarshalUint64(dec),
		).Error().
			To(MatchError(ContainSubstring("invalid")))
	})
	DescribeTable("Should return an error for negative values",
		func(value any) {
			b := MustSucceed(msgpack.Marshal(value))
			dec := msgpack.NewDecoder(bytes.NewReader(b))
			Expect(
				xmsgpack.UnmarshalUint64(dec),
			).Error().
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
})
