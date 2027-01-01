// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package orc

import (
	"io"
	"math"
	"unsafe"

	"github.com/synnaxlabs/x/errors"
	xmath "github.com/synnaxlabs/x/math"
	"github.com/synnaxlabs/x/override"
)

// ErrRecursionDepth is returned when decoding exceeds the maximum recursion depth.
var ErrRecursionDepth = errors.New("[orc] recursion depth exceeded")

// ErrExceedStringLen is returned when a string length prefix exceeds the reader's
// Config.MaxStringLen.
var ErrExceedStringLen = errors.New("[orc] string length exceeded")

// ErrExceedCollectionLen is returned when a collection length prefix exceeds the
// reader's Config.MaxCollectionLen.
var ErrExceedCollectionLen = errors.New("[orc] collection length exceeded")

const (
	defaultMaxStringLen     uint32 = 128 << 20
	defaultMaxCollectionLen uint32 = 10_000_000
)

// Config sets the decode limits of a Reader. A zero field takes its default.
type Config struct {
	// MaxStringLen is the maximum byte length of a string in io.Reader mode, so a
	// corrupt length prefix cannot cause a massive allocation. In direct mode, the
	// data bounds the length.
	//
	// [OPTIONAL] - defaults to 128 MB.
	MaxStringLen uint32
	// MaxCollectionLen is the maximum number of elements in a slice, map, or byte
	// array, so a corrupt length prefix cannot cause a massive allocation or an
	// effectively infinite loop.
	//
	// [OPTIONAL] - defaults to 10 million.
	MaxCollectionLen uint32
}

// MaxDecodeDepth is the maximum nesting depth when decoding recursive types. Generated
// codecs for recursive schemas guard DecodeOrc with PushDepth(MaxDecodeDepth), so a
// crafted input cannot drive unbounded stack growth. Defaults to 10,000.
var MaxDecodeDepth = 10_000

// stringBufMax is the size limit of a buffer that String allocates in direct mode.
const stringBufMax = 8 << 10

// Reader reads primitive data types using big-endian byte order. It supports two modes:
// direct byte-slice mode (via ResetBytes) for zero-copy decoding from in-memory data,
// and io.Reader mode (via NewReader) for streaming. Direct mode avoids intermediate
// buffer allocations and io.ReadFull overhead.
type Reader struct {
	r     io.Reader
	buf   [8]byte
	depth int
	data  []byte
	pos   int
	// stringBuf holds the bytes of the strings read since ResetBytes. String only
	// appends to it, so the strings that point into it never change.
	stringBuf []byte
	cfg       Config
}

// NewReader creates a new Reader in io.Reader mode. The non-zero fields of later
// configs override those of earlier ones. ResetBytes keeps the limits.
func NewReader(r io.Reader, cfgs ...Config) *Reader {
	cfg := Config{
		MaxStringLen:     defaultMaxStringLen,
		MaxCollectionLen: defaultMaxCollectionLen,
	}
	for _, c := range cfgs {
		cfg.MaxStringLen = override.Numeric(cfg.MaxStringLen, c.MaxStringLen)
		cfg.MaxCollectionLen = override.Numeric(
			cfg.MaxCollectionLen,
			c.MaxCollectionLen,
		)
	}
	return &Reader{r: r, cfg: cfg}
}

// ResetBytes resets the reader to decode directly from a byte slice. This avoids the
// bytes.NewReader allocation and enables zero-copy reads for fixed-size types.
func (r *Reader) ResetBytes(data []byte) {
	r.data = data
	r.pos = 0
	r.r = nil
	r.depth = 0
	r.stringBuf = nil
}

// Uint8 reads a single byte.
func (r *Reader) Uint8() (uint8, error) {
	if r.data != nil {
		if r.pos >= len(r.data) {
			return 0, io.EOF
		}
		v := r.data[r.pos]
		r.pos++
		return v, nil
	}
	if _, err := io.ReadFull(r.r, r.buf[:1]); err != nil {
		return 0, err
	}
	return r.buf[0], nil
}

// Uint16 reads a 16-bit unsigned integer.
func (r *Reader) Uint16() (uint16, error) {
	if r.data != nil {
		if r.pos+2 > len(r.data) {
			return 0, r.shortDataErr()
		}
		v := order.Uint16(r.data[r.pos:])
		r.pos += 2
		return v, nil
	}
	if _, err := io.ReadFull(r.r, r.buf[:2]); err != nil {
		return 0, err
	}
	return order.Uint16(r.buf[:2]), nil
}

// Uint32 reads a 32-bit unsigned integer.
func (r *Reader) Uint32() (uint32, error) {
	if r.data != nil {
		if r.pos+4 > len(r.data) {
			return 0, r.shortDataErr()
		}
		v := order.Uint32(r.data[r.pos:])
		r.pos += 4
		return v, nil
	}
	if _, err := io.ReadFull(r.r, r.buf[:4]); err != nil {
		return 0, err
	}
	return order.Uint32(r.buf[:4]), nil
}

// Uint64 reads a 64-bit unsigned integer.
func (r *Reader) Uint64() (uint64, error) {
	if r.data != nil {
		if r.pos+8 > len(r.data) {
			return 0, r.shortDataErr()
		}
		v := order.Uint64(r.data[r.pos:])
		r.pos += 8
		return v, nil
	}
	if _, err := io.ReadFull(r.r, r.buf[:8]); err != nil {
		return 0, err
	}
	return order.Uint64(r.buf[:8]), nil
}

// Int8 reads a signed 8-bit integer.
func (r *Reader) Int8() (int8, error) {
	v, err := r.Uint8()
	if err != nil {
		return 0, err
	}
	return xmath.Reinterpret[int8](v), nil
}

// Int16 reads a signed 16-bit integer.
func (r *Reader) Int16() (int16, error) {
	v, err := r.Uint16()
	if err != nil {
		return 0, err
	}
	return xmath.Reinterpret[int16](v), nil
}

// Int32 reads a signed 32-bit integer.
func (r *Reader) Int32() (int32, error) {
	v, err := r.Uint32()
	if err != nil {
		return 0, err
	}
	return xmath.Reinterpret[int32](v), nil
}

// Int64 reads a signed 64-bit integer.
func (r *Reader) Int64() (int64, error) {
	v, err := r.Uint64()
	if err != nil {
		return 0, err
	}
	return xmath.Reinterpret[int64](v), nil
}

// Float32 reads a 32-bit float.
func (r *Reader) Float32() (float32, error) {
	v, err := r.Uint32()
	if err != nil {
		return 0, err
	}
	return math.Float32frombits(v), nil
}

// Float64 reads a 64-bit float.
func (r *Reader) Float64() (float64, error) {
	v, err := r.Uint64()
	if err != nil {
		return 0, err
	}
	return math.Float64frombits(v), nil
}

// Bool reads a single byte and returns true if non-zero.
func (r *Reader) Bool() (bool, error) {
	v, err := r.Uint8()
	if err != nil {
		return false, err
	}
	return v != 0, nil
}

// String reads a length-prefixed string (4-byte length + raw bytes). In io.Reader mode,
// a length above Config.MaxStringLen is an error, so a corrupt prefix cannot cause a
// massive allocation. In direct mode, the strings read after one ResetBytes share
// buffers of up to 8 KB, so a string that stays alive keeps its buffer alive.
func (r *Reader) String() (string, error) {
	b, err := r.StringBytes()
	if err != nil || len(b) == 0 {
		return "", err
	}
	if r.data == nil {
		return unsafe.String(&b[0], len(b)), nil
	}
	if cap(r.stringBuf)-len(r.stringBuf) < len(b) {
		// The rest of the data bounds the bytes of the strings still to read.
		size := max(len(b), min(len(b)+len(r.data)-r.pos, stringBufMax))
		r.stringBuf = make([]byte, 0, size)
	}
	start := len(r.stringBuf)
	r.stringBuf = append(r.stringBuf, b...)
	return unsafe.String(&r.stringBuf[start], len(b)), nil
}

// StringBytes reads a length-prefixed string like String, but returns its bytes without
// copying them. In direct mode, the bytes alias the decoded data, so the caller must
// not modify them or keep them after the decode.
func (r *Reader) StringBytes() ([]byte, error) {
	n, err := r.Uint32()
	if err != nil {
		return nil, err
	}
	if r.data != nil {
		end := r.pos + int(n)
		if end > len(r.data) {
			return nil, io.ErrUnexpectedEOF
		}
		b := r.data[r.pos:end:end]
		r.pos = end
		return b, nil
	}
	if n > r.cfg.MaxStringLen {
		return nil, errors.Wrapf(
			ErrExceedStringLen,
			"length %d exceeds maximum %d",
			n,
			r.cfg.MaxStringLen,
		)
	}
	buf := make([]byte, n)
	if _, err = io.ReadFull(r.r, buf); err != nil {
		return nil, err
	}
	return buf, nil
}

// CollectionLen reads a uint32 element count and validates it against
// Config.MaxCollectionLen. Use this instead of Uint32 when the value controls a slice,
// map, or byte array allocation. Every element encodes to at least one byte, so in
// direct mode a count above the number of unread bytes returns io.ErrUnexpectedEOF.
func (r *Reader) CollectionLen() (uint32, error) {
	n, err := r.Uint32()
	if err != nil {
		return 0, err
	}
	if n > r.cfg.MaxCollectionLen {
		return 0, errors.Wrapf(
			ErrExceedCollectionLen,
			"length %d exceeds maximum %d",
			n,
			r.cfg.MaxCollectionLen,
		)
	}
	if r.data != nil && int(n) > len(r.data)-r.pos {
		return 0, io.ErrUnexpectedEOF
	}
	return n, nil
}

// ReadWithLen reads a length-prefixed byte slice (4-byte length + raw bytes). The
// declared length is validated against Config.MaxCollectionLen to prevent a corrupt
// prefix from causing a massive allocation.
func (r *Reader) ReadWithLen() ([]byte, error) {
	n, err := r.CollectionLen()
	if err != nil {
		return nil, err
	}
	buf := make([]byte, n)
	if _, err = r.Read(buf); err != nil {
		return nil, err
	}
	return buf, nil
}

// Read reads exactly len(data) bytes into the provided buffer.
func (r *Reader) Read(data []byte) (int, error) {
	if r.data != nil {
		n := len(data)
		if r.pos+n > len(r.data) {
			copied := copy(data, r.data[r.pos:])
			r.pos = len(r.data)
			if copied == 0 {
				return 0, io.EOF
			}
			return copied, io.ErrUnexpectedEOF
		}
		copy(data, r.data[r.pos:r.pos+n])
		r.pos += n
		return n, nil
	}
	return io.ReadFull(r.r, data)
}

// PushDepth increments the recursion depth counter and returns an error if the limit is
// exceeded. Use this when decoding recursive types.
func (r *Reader) PushDepth(limit int) error {
	r.depth++
	if r.depth > limit {
		r.depth--
		return ErrRecursionDepth
	}
	return nil
}

// PopDepth decrements the recursion depth counter.
func (r *Reader) PopDepth() { r.depth-- }

func (r *Reader) shortDataErr() error {
	if r.pos >= len(r.data) {
		return io.EOF
	}
	return io.ErrUnexpectedEOF
}
