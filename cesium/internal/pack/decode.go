// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package pack

import (
	"encoding/binary"
	"sort"

	"github.com/synnaxlabs/x/unsafe"
)

// Decoder unpacks blocks. It keeps its memory between them, and it is not safe for
// concurrent use.
type Decoder struct {
	// list holds the values of a List, for any density.
	list [maxList]uint64
}

// Decode fills dst with the samples of b from sample from. dst holds whole samples, and
// the block holds each of them. It returns place.ErrCorrupt for a block that breaks the
// format, and then dst holds any bytes. An index past the end of its list reads as
// zero, since only the checksum of a file finds a wrong sample.
func (d *Decoder) Decode(dst []byte, b Block, from int) error {
	if err := b.check(); err != nil {
		return err
	}
	if from < 0 || from+len(dst)/b.Density > b.Samples {
		return b.damaged()
	}
	switch b.Density {
	case 1:
		return decode[uint8](d, dst, b, from)
	case 2:
		return decode[uint16](d, dst, b, from)
	case 4:
		return decode[uint32](d, dst, b, from)
	}
	return decode[uint64](d, dst, b, from)
}

func decode[T sample](d *Decoder, dst []byte, b Block, from int) error {
	var (
		err error
		out = unsafe.CastSlice[byte, T](dst)
	)
	switch b.Method {
	case Raw:
		copy(dst, b.Bytes[from*b.Density:b.size()])
		return nil
	case Runs:
		err = decodeRuns(out, b, from)
	case List:
		list := (*[maxList]T)(unsafe.CastSlice[uint64, T](d.list[:]))
		decodeList(out, b, from, list)
	case Steps:
		err = decodeSteps(out, b, from)
	default:
		return b.damaged()
	}
	// The cast of memory that is not aligned for T is a copy of it.
	copy(dst, unsafe.CastSlice[T, byte](out))
	return err
}

func decodeRuns[T sample](dst []T, b Block, from int) error {
	count := int(b.Count)
	lasts := b.Bytes[count*b.Density:]
	endOf := func(run int) int { return int(binary.LittleEndian.Uint16(lasts[2*run:])) + 1 }
	run := sort.Search(count, func(i int) bool { return endOf(i) > from })
	for ; len(dst) > 0; run++ {
		if run >= count {
			return b.damaged()
		}
		end := endOf(run)
		n := min(end-from, len(dst))
		if n <= 0 || end > b.Samples {
			return b.damaged()
		}
		fill(dst[:n], load[T](b.Bytes[run*b.Density:]))
		dst, from = dst[n:], end
	}
	return nil
}

func fill[T sample](dst []T, v T) {
	if len(dst) < 64 {
		for i := range dst {
			dst[i] = v
		}
		return
	}
	dst[0] = v
	for n := 1; n < len(dst); n *= 2 {
		copy(dst[n:], dst[:n])
	}
}

// decodeList decodes a list that passed its check. It unpacks 8 samples at a time from
// two loads of 8 bytes, each of 4 indexes, since 8 indexes always take whole bytes.
func decodeList[T sample](dst []T, b Block, from int, list *[maxList]T) {
	const last = maxList - 1
	width, count := uint(b.Width), int(b.Count)
	for i := range count {
		list[i&last] = load[T](b.Bytes[i*b.Density:])
	}
	clear(list[count : 1<<width])
	src, mask := b.Bytes[count*b.Density:], uint64(1)<<width-1
	one := func() {
		bit := from * int(width)
		x := binary.LittleEndian.Uint64(src[bit/8:]) >> (bit % 8)
		dst[0] = list[x&mask&last]
		dst, from = dst[1:], from+1
	}
	for len(dst) > 0 && from%8 != 0 {
		one()
	}
	if width == 1 && b.Density == 1 {
		n := expandBits(unsafe.CastSlice[T, byte](dst), src[from/8:],
			byte(list[0]), byte(list[1]))
		dst, from = dst[n:], from+n
	}
	p, half := from/8*int(width), int(4*width/8)
	shift := 4 * width % 8 & 63
	for len(dst) >= 8 {
		out := (*[8]T)(dst)
		x := binary.LittleEndian.Uint64(src[p:])
		y := binary.LittleEndian.Uint64(src[p+half:]) >> shift
		out[0] = list[x&mask&last]
		x >>= width & 63
		out[1] = list[x&mask&last]
		x >>= width & 63
		out[2] = list[x&mask&last]
		x >>= width & 63
		out[3] = list[x&mask&last]
		out[4] = list[y&mask&last]
		y >>= width & 63
		out[5] = list[y&mask&last]
		y >>= width & 63
		out[6] = list[y&mask&last]
		y >>= width & 63
		out[7] = list[y&mask&last]
		dst, from, p = dst[8:], from+8, p+int(width)
	}
	for len(dst) > 0 {
		one()
	}
}

// expandBits fills whole groups of 8 bytes of dst with off for each bit of src that is
// 0 and with on for each that is 1, and returns the number of bytes that it filled.
func expandBits(dst, src []byte, off, on byte) int {
	const ones = 0x0101010101010101
	base, diff := uint64(off)*ones, uint64(off^on)
	n := len(dst) &^ 7
	for i := 0; i < n; i += 8 {
		// Copy the byte to each of 8 bytes, keep another bit in each, and make a byte
		// with its bit set 1.
		x := uint64(src[i/8]) * ones & 0x8040201008040201
		x = (x + 0x7f7f7f7f7f7f7f7f) >> 7 & ones
		binary.LittleEndian.PutUint64(dst[i:], base^x*diff)
	}
	return n
}

func decodeSteps[T sample](dst []T, b Block, from int) error {
	for len(dst) > 0 {
		g, err := b.group(from / groupLen)
		if err != nil {
			return err
		}
		skip := from % groupLen
		n := min(groupLen-skip, len(dst))
		if g.width == 0 {
			v := T(g.first) + T(skip)*T(g.low)
			for i := range dst[:n] {
				dst[i] = v
				v += T(g.low)
			}
		} else {
			addSteps(dst[:n], g, skip)
		}
		dst, from = dst[n:], from+n
	}
	return nil
}

// addSteps fills dst with the samples of g from sample skip.
func addSteps[T sample](dst []T, g group, skip int) {
	var (
		v, low = T(g.first), T(g.low)
		mask   = uint64(1)<<g.width - 1
		bit    = uint(0)
		i      = 0
	)
	next := func() T {
		x := binary.LittleEndian.Uint64(g.bits[bit/8:]) >> (bit % 8) & mask
		bit += g.width
		return low + T(x)
	}
	for range skip {
		v += next()
	}
	for ; i < len(dst) && bit%8 != 0; i++ {
		dst[i] = v
		v += next()
	}
	n := 0
	switch src := g.bits[bit/8:]; {
	case g.width <= 14:
		n, v = addNarrowSteps(dst[i:], src, v, low, g.width)
	case g.width <= 28:
		n, v = addMiddleSteps(dst[i:], src, v, low, g.width)
	}
	i, bit = i+n, bit+uint(n)*g.width
	for ; i < len(dst); i++ {
		dst[i] = v
		v += next()
	}
}

// addNarrowSteps fills whole groups of 8 samples of dst from v, with steps of at most
// 14 bits from the first bit of src. Two loads of 8 bytes hold 4 steps each. It returns
// the number of samples that it filled and the next sample.
func addNarrowSteps[T sample](dst []T, src []byte, v, low T, width uint) (int, T) {
	mask, w := uint64(1)<<width-1, width&63
	half, shift := int(4*width/8), 4*width%8&63
	n := len(dst) &^ 7
	for i := 0; i < n; i += 8 {
		out, p := (*[8]T)(dst[i:]), i/8*int(width)
		x := binary.LittleEndian.Uint64(src[p:])
		y := binary.LittleEndian.Uint64(src[p+half:]) >> shift
		out[0] = v
		v += low + T(x&mask)
		x >>= w
		out[1] = v
		v += low + T(x&mask)
		x >>= w
		out[2] = v
		v += low + T(x&mask)
		x >>= w
		out[3] = v
		v += low + T(x&mask)
		out[4] = v
		v += low + T(y&mask)
		y >>= w
		out[5] = v
		v += low + T(y&mask)
		y >>= w
		out[6] = v
		v += low + T(y&mask)
		y >>= w
		out[7] = v
		v += low + T(y&mask)
	}
	return n, v
}

// addMiddleSteps is addNarrowSteps for steps of at most 28 bits: four loads of 8 bytes
// hold 2 steps each.
func addMiddleSteps[T sample](dst []T, src []byte, v, low T, width uint) (int, T) {
	mask, w := uint64(1)<<width-1, width&63
	at1, at2, at3 := int(2*width/8), int(4*width/8), int(6*width/8)
	shift1, shift2, shift3 := 2*width%8&63, 4*width%8&63, 6*width%8&63
	n := len(dst) &^ 7
	for i := 0; i < n; i += 8 {
		out, p := (*[8]T)(dst[i:]), i/8*int(width)
		in := src[p : p+Spare : p+Spare]
		x := binary.LittleEndian.Uint64(in)
		y := binary.LittleEndian.Uint64(in[at1:]) >> shift1
		z := binary.LittleEndian.Uint64(in[at2:]) >> shift2
		u := binary.LittleEndian.Uint64(in[at3:]) >> shift3
		out[0] = v
		v += low + T(x&mask)
		out[1] = v
		v += low + T(x>>w&mask)
		out[2] = v
		v += low + T(y&mask)
		out[3] = v
		v += low + T(y>>w&mask)
		out[4] = v
		v += low + T(z&mask)
		out[5] = v
		v += low + T(z>>w&mask)
		out[6] = v
		v += low + T(u&mask)
		out[7] = v
		v += low + T(u>>w&mask)
	}
	return n, v
}

// Search returns the number of samples of a block of stamps that are below stamp. The
// stamps are int64 values that rise. No two are equal, so their block is Raw or Steps,
// and Search returns place.ErrCorrupt for another one.
func (b Block) Search(stamp int64) (int, error) {
	if b.Density != 8 || b.Method != Raw && b.Method != Steps {
		return 0, b.damaged()
	}
	if err := b.check(); err != nil {
		return 0, err
	}
	stampAt := func(offset int) int64 {
		return int64(binary.LittleEndian.Uint64(b.Bytes[offset:]))
	}
	if b.Method == Raw {
		return sort.Search(
			b.Samples,
			func(i int) bool { return stampAt(8*i) >= stamp },
		), nil
	}
	// The stamp is in the last group that starts below it.
	i := sort.Search(groups(b.Samples), func(i int) bool {
		return stampAt(i*groupSize) >= stamp
	}) - 1
	if i < 0 {
		return 0, nil
	}
	g, err := b.group(i)
	if err != nil {
		return 0, err
	}
	var (
		first = i * groupLen
		n     = min(groupLen, b.Samples-first)
		v     = g.first
		mask  = uint64(1)<<g.width - 1
	)
	if g.width == 0 {
		return first + sort.Search(n, func(k int) bool {
			return int64(v+uint64(k)*g.low) >= stamp
		}), nil
	}
	for k, bit := 0, uint(0); k < n; k, bit = k+1, bit+g.width {
		if int64(v) >= stamp {
			return first + k, nil
		}
		v += g.low + binary.LittleEndian.Uint64(g.bits[bit/8:])>>(bit%8)&mask
	}
	return first + n, nil
}
