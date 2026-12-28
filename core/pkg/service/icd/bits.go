// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package icd

import (
	"slices"

	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
)

// BitRange reads the raw bits of one binary field in a payload. Two ranges are equal
// when they read the same bits in the same order.
type BitRange struct {
	// segments holds one entry for each byte, as a 64-bit field can span 9.
	segments [9]segment
	count    int
	width    int
	end      int
}

// segment is the part of a field that lies in one payload byte.
type segment struct {
	byte int
	// shift is the position of the lowest bit of the segment in its byte.
	shift uint8
	// mask selects the bits of the segment after the shift.
	mask uint8
	// dest is the position of the lowest bit of the segment in the raw value.
	dest uint8
}

// PayloadLength returns the number of bytes of each payload of p: its length, or else
// the end of its last field, as the encoder sizes it. It skips a field whose bits are
// not valid, which Check reports.
func PayloadLength(p BinaryPayload) int {
	if p.Length != nil {
		return int(*p.Length)
	}
	n := 0
	for _, f := range p.Fields {
		if r, err := NewBitRange(f.Base()); err == nil {
			n = max(n, r.End())
		}
	}
	return n
}

// NewBitRange returns the bit range of f, whose start bit is numbered as in a DBC file.
// It returns an error wrapping validate.ErrValidation when the bit length is not from 1
// to 64, or the byte order is unknown.
func NewBitRange(f BinaryBaseField) (BitRange, error) {
	width := int(f.BitLength)
	if width < 1 || width > 64 {
		return BitRange{}, errors.Wrapf(
			validate.ErrValidation, "bit length must be from 1 to 64, got %d", width,
		)
	}
	big := f.ByteOrder == ByteOrderBigEndian
	if !big && f.ByteOrder != ByteOrderLittleEndian {
		return BitRange{}, errors.Wrapf(
			validate.ErrValidation, "unknown byte order %s", f.ByteOrder,
		)
	}
	// Number the bits of either order as one run: a little-endian position counts up
	// from the least significant bit of byte 0, and a big-endian position counts up
	// from the most significant bit of byte 0.
	start := int(f.StartBit)
	first := start
	if big {
		first = start/8*8 + 7 - start%8
	}
	last := first + width - 1
	r := BitRange{width: width, end: last/8 + 1}
	for b := first / 8; b <= last/8; b++ {
		lo, hi := max(first, b*8), min(last, b*8+7)
		s := segment{byte: b, mask: uint8(1<<(hi-lo+1) - 1)}
		if big {
			s.shift, s.dest = uint8(7-(hi-b*8)), uint8(last-hi)
		} else {
			s.shift, s.dest = uint8(lo-b*8), uint8(lo-first)
		}
		r.segments[r.count] = s
		r.count++
	}
	return r, nil
}

// Width returns the number of bits in the range.
func (r *BitRange) Width() int { return r.width }

// End returns the number of payload bytes that the range needs.
func (r *BitRange) End() int { return r.end }

// Read returns the raw bits of the field. p must hold at least End bytes.
func (r *BitRange) Read(p []byte) uint64 {
	var raw uint64
	for _, s := range r.segments[:r.count] {
		raw |= uint64(p[s.byte]>>s.shift&s.mask) << s.dest
	}
	return raw
}

// ReadSigned returns the raw bits of the field as a two's complement integer of its
// width. p must hold at least End bytes.
func (r *BitRange) ReadSigned(p []byte) int64 {
	shift := 64 - r.width
	return int64(r.Read(p)<<shift) >> shift
}

// Write writes the low bits of raw into the field and leaves every other bit of p as it
// was. p must hold at least End bytes.
func (r *BitRange) Write(p []byte, raw uint64) {
	for _, s := range r.segments[:r.count] {
		kept := p[s.byte] &^ (s.mask << s.shift)
		p[s.byte] = kept | (uint8(raw>>s.dest)&s.mask)<<s.shift
	}
}

// CheckLength returns an error wrapping validate.ErrValidation when the range ends past
// the length of p.
func (r *BitRange) CheckLength(p BinaryPayload) error {
	if p.Length == nil || r.end <= int(*p.Length) {
		return nil
	}
	return errors.Wrapf(
		validate.ErrValidation, "the field ends past the %d-byte payload", *p.Length,
	)
}

// IdentifierBits returns the bits of p that id reads, and the raw value that id
// matches, as many bits wide as the range. Two field identifiers match the same
// payloads when both results are equal. It returns an error wrapping
// validate.ErrValidation when the field does not exist, is a float field, has an
// invalid layout, or ends past the payload length, or when the identifier has no value
// or a value the field cannot hold.
func IdentifierBits(id FieldIdentifier, p BinaryPayload) (BitRange, uint64, error) {
	i := slices.IndexFunc(p.Fields, func(f BinaryField) bool {
		return f.Base().Key == id.Field
	})
	if i < 0 {
		return BitRange{}, 0, errors.Wrapf(
			validate.ErrValidation, "field %s does not exist", id.Field,
		)
	}
	f := p.Fields[i]
	b := f.Base()
	if _, float := f.Variant.(FloatBinaryField); float {
		return BitRange{}, 0, errors.Wrapf(
			validate.ErrValidation, "field %s is a float field", b.Name,
		)
	}
	bits, err := NewBitRange(b)
	if err == nil {
		err = bits.CheckLength(p)
	}
	if err != nil {
		return BitRange{}, 0, errors.Wrapf(err, "field %s", b.Name)
	}
	if id.Value.Variant == nil {
		return BitRange{}, 0, errors.Wrapf(
			validate.ErrValidation, "field %s: the identifier has no value", b.Name,
		)
	}
	raw, fits := RawBits(f, id.Value)
	if !fits {
		return BitRange{}, 0, errors.Wrapf(
			validate.ErrValidation,
			"%s is out of range for field %s",
			id.Value,
			b.Name,
		)
	}
	shift := 64 - bits.width
	return bits, raw << shift >> shift, nil
}
