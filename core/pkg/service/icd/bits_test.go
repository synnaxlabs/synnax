// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package icd_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/x/payload"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// layout returns the shared parts of a binary field at startBit of bitLength bits.
func layout(
	startBit uint16,
	bitLength uint8,
	order icd.ByteOrder,
) icd.BinaryBaseField {
	return icd.BinaryBaseField{
		StartBit:  startBit,
		BitLength: bitLength,
		ByteOrder: order,
	}
}

var _ = Describe("BitRange", func() {
	DescribeTable("Should read and write the bits of a field",
		func(f icd.BinaryBaseField, raw uint64, want []byte, end int) {
			r := MustSucceed(icd.NewBitRange(f))
			Expect(r.Width()).To(Equal(int(f.BitLength)))
			Expect(r.End()).To(Equal(end))
			written := make([]byte, len(want))
			r.Write(written, raw)
			Expect(written).To(Equal(want))
			Expect(r.Read(want)).To(Equal(raw))
		},
		Entry("little endian across two bytes",
			layout(4, 12, icd.ByteOrderLittleEndian), uint64(0xABC),
			[]byte{0xC0, 0xAB}, 2),
		Entry("big endian across two bytes",
			layout(7, 12, icd.ByteOrderBigEndian), uint64(0xABC),
			[]byte{0xAB, 0xC0}, 2),
		Entry("64 bits across nine bytes",
			layout(4, 64, icd.ByteOrderLittleEndian), uint64(0xFEDCBA9876543210),
			[]byte{0x00, 0x21, 0x43, 0x65, 0x87, 0xA9, 0xCB, 0xED, 0x0F}, 9),
	)

	It("Should keep the bits outside the field when it writes", func() {
		r := MustSucceed(icd.NewBitRange(layout(4, 4, icd.ByteOrderLittleEndian)))
		p := []byte{0x0F}
		r.Write(p, 0xA)
		Expect(p).To(Equal([]byte{0xAF}))
	})

	It("Should read the bits of a signed field as a negative integer", func() {
		r := MustSucceed(icd.NewBitRange(layout(0, 4, icd.ByteOrderLittleEndian)))
		Expect(r.ReadSigned([]byte{0x0F})).To(Equal(int64(-1)))
		Expect(r.ReadSigned([]byte{0x07})).To(Equal(int64(7)))
	})

	It("Should equal a range of the other byte order that reads the same bits", func() {
		little := MustSucceed(icd.NewBitRange(layout(0, 4, icd.ByteOrderLittleEndian)))
		big := MustSucceed(icd.NewBitRange(layout(3, 4, icd.ByteOrderBigEndian)))
		Expect(big).To(Equal(little))
		wide := MustSucceed(icd.NewBitRange(layout(7, 16, icd.ByteOrderBigEndian)))
		Expect(wide).ToNot(Equal(
			MustSucceed(icd.NewBitRange(layout(0, 16, icd.ByteOrderLittleEndian))),
		))
	})

	DescribeTable("Should refuse a field with an invalid layout",
		func(f icd.BinaryBaseField, message string) {
			Expect(icd.NewBitRange(f)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(message)),
			))
		},
		Entry("no bits", layout(0, 0, icd.ByteOrderLittleEndian),
			"bit length must be from 1 to 64, got 0"),
		Entry("65 bits", layout(0, 65, icd.ByteOrderLittleEndian),
			"bit length must be from 1 to 64, got 65"),
		Entry("an unknown byte order", layout(0, 8, "middle_endian"),
			"unknown byte order middle_endian"),
	)

	Describe("CheckLength", func() {
		r := MustSucceed(icd.NewBitRange(layout(8, 8, icd.ByteOrderLittleEndian)))

		It(
			"Should accept a payload with no length or one that holds the field",
			func() {
				Expect(r.CheckLength(icd.BinaryPayload{})).To(Succeed())
				Expect(r.CheckLength(icd.BinaryPayload{Length: new(uint16(2))})).
					To(Succeed())
			},
		)

		It("Should refuse a payload that ends before the field", func() {
			Expect(
				r.CheckLength(icd.BinaryPayload{Length: new(uint16(1))}),
			).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("the field ends past the 1-byte payload")),
			))
		})
	})
})

var _ = Describe("IdentifierBits", func() {
	signed := icd.BinaryField{Variant: icd.IntegerBinaryField{
		BinaryBaseField: icd.BinaryBaseField{
			BaseField: icd.BaseField{Key: uuid.New(), Name: "kind"},
			BitLength: 8,
			ByteOrder: icd.ByteOrderLittleEndian,
		},
	}}
	level := icd.BinaryField{Variant: icd.FloatBinaryField{
		BinaryBaseField: icd.BinaryBaseField{
			BaseField: icd.BaseField{Key: uuid.New(), Name: "level"},
			BitLength: 32,
			ByteOrder: icd.ByteOrderLittleEndian,
		},
	}}
	body := icd.BinaryPayload{Fields: []icd.BinaryField{signed, level}}
	identify := func(f icd.BinaryField, value icd.RawValue) icd.FieldIdentifier {
		return icd.FieldIdentifier{Field: f.Base().Key, Value: value}
	}
	signedValue := func(v int64) icd.RawValue {
		return icd.RawValue{Variant: icd.IntegerRawValue{Value: payload.Integer(v)}}
	}

	It(
		"Should return the bits of the field and the value as wide as the field",
		func() {
			bits, raw := MustSucceed2(
				icd.IdentifierBits(identify(signed, signedValue(-1)), body),
			)
			Expect(bits).To(Equal(MustSucceed(icd.NewBitRange(signed.Base()))))
			Expect(raw).To(Equal(uint64(0xFF)))
		},
	)

	only := func(update func(*icd.BinaryBaseField)) icd.BinaryPayload {
		return icd.BinaryPayload{Fields: []icd.BinaryField{updateBase(signed, update)}}
	}

	DescribeTable("Should refuse an identifier that reads no integer field",
		func(id icd.FieldIdentifier, p icd.BinaryPayload, message string) {
			Expect(icd.IdentifierBits(id, p)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(message)),
			))
		},
		Entry(
			"a missing field",
			icd.FieldIdentifier{
				Field: uuid.New(),
				Value: signedValue(1),
			},
			body,
			"does not exist",
		),
		Entry("a float field", identify(level, signedValue(1)), body,
			"field level is a float field"),
		Entry("a field with a bit length past 64",
			identify(signed, signedValue(1)),
			only(func(b *icd.BinaryBaseField) { b.BitLength = 65 }),
			"field kind: bit length must be from 1 to 64, got 65"),
		Entry("a field with an unknown byte order",
			identify(signed, signedValue(1)),
			only(func(b *icd.BinaryBaseField) { b.ByteOrder = "middle" }),
			"field kind: unknown byte order middle"),
		Entry("a field that ends past the payload length",
			identify(signed, signedValue(1)),
			icd.BinaryPayload{
				Length: new(uint16(1)),
				Fields: []icd.BinaryField{
					updateBase(signed, func(b *icd.BinaryBaseField) {
						b.StartBit = 8
					}),
				},
			},
			"field kind: the field ends past the 1-byte payload"),
		Entry("a value the field cannot hold", identify(signed, signedValue(200)), body,
			"200 is out of range for field kind"),
		Entry("no value", identify(signed, icd.RawValue{}), body,
			"field kind: the identifier has no value"),
	)
})

var _ = Describe("PayloadLength", func() {
	field := func(start uint16, bits uint8) icd.BinaryField {
		return icd.BinaryField{Variant: icd.IntegerBinaryField{
			BinaryBaseField: icd.BinaryBaseField{
				BaseField: icd.BaseField{Key: uuid.New(), Name: "f"},
				StartBit:  start,
				BitLength: bits,
				ByteOrder: icd.ByteOrderLittleEndian,
			},
		}}
	}

	It("Should return the length of a payload that has one", func() {
		Expect(icd.PayloadLength(icd.BinaryPayload{
			Length: new(uint16(6)),
			Fields: []icd.BinaryField{field(0, 8)},
		})).To(Equal(6))
	})

	It("Should return the end of the last field of a payload with no length", func() {
		Expect(icd.PayloadLength(icd.BinaryPayload{
			Fields: []icd.BinaryField{field(16, 16), field(0, 8)},
		})).To(Equal(4))
	})

	It("Should skip a field whose bits are not valid", func() {
		Expect(icd.PayloadLength(icd.BinaryPayload{
			Fields: []icd.BinaryField{field(0, 8), field(64, 0)},
		})).To(Equal(1))
	})

	It("Should return 0 for a payload with no length and no fields", func() {
		Expect(icd.PayloadLength(icd.BinaryPayload{})).To(Equal(0))
	})
})
