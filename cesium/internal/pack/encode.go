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
	"math"
	"math/bits"

	"github.com/synnaxlabs/x/unsafe"
)

// minRunLen is the fewest samples of a run, on average, for which runs read fast.
const minRunLen = 32

// Encoder packs blocks. It keeps its memory between them, and it is not safe for
// concurrent use.
type Encoder struct {
	// slots is a hash table of the values of a list: the index of each plus one.
	slots [2 * maxList]uint16
	// indexes holds the index of the value of each sample.
	indexes []uint16
	// list holds the values of a list, for any density.
	list [maxList]uint64
}

// Encode packs src, a block of at most MaxBytes of samples of density bytes each. It
// appends the packed block to out and returns out and the header. A block that no
// method makes a fifth smaller stays Raw, as does one of another density than 1, 2, 4,
// or 8.
func (e *Encoder) Encode(out, src []byte, density int) ([]byte, Header) {
	switch density {
	case 1:
		return encode(e, out, src, src)
	case 2:
		return encode(e, out, src, unsafe.CastSlice[byte, uint16](src))
	case 4:
		return encode(e, out, src, unsafe.CastSlice[byte, uint32](src))
	case 8:
		return encode(e, out, src, unsafe.CastSlice[byte, uint64](src))
	}
	return append(out, src...), Header{}
}

func encode[T sample](e *Encoder, out, raw []byte, src []T) ([]byte, Header) {
	var (
		d, n = density[T](), len(src)
		best = len(raw) * 4 / 5
		h    Header
	)
	runs := countRuns(src)
	if size := runsSize(runs, d); runs*minRunLen <= n && size < best {
		best, h = size, Header{Method: Runs, Count: uint16(runs)}
	}
	list := distinct(e, src, best/d)
	if len(list) > 0 {
		width := max(1, bits.Len(uint(len(list)-1)))
		if size := listSize(len(list), width, n, d); size < best {
			best = size
			h = Header{Method: List, Width: uint8(width), Count: uint16(len(list))}
		}
	}
	// Steps read slower than the rest, so they must save a fifth more.
	if d >= 4 && stepsSize(src) < best*4/5 {
		h = Header{Method: Steps}
	}
	switch h.Method {
	case Runs:
		return appendRuns(out, src), h
	case List:
		for _, v := range list {
			out = appendSample(out, v)
		}
		w := bitWriter{out: out}
		for _, i := range e.indexes {
			w.add(uint64(i), uint(h.Width))
		}
		return w.close(), h
	case Steps:
		return appendSteps(out, src), h
	case Raw:
	default:
	}
	return append(out, raw...), h
}

func countRuns[T sample](src []T) int {
	runs := min(1, len(src))
	for i := 1; i < len(src); i++ {
		if src[i] != src[i-1] {
			runs++
		}
	}
	return runs
}

func appendRuns[T sample](out []byte, src []T) []byte {
	last := func(i int) bool { return i+1 == len(src) || src[i+1] != src[i] }
	for i, v := range src {
		if last(i) {
			out = appendSample(out, v)
		}
	}
	for i := range src {
		if last(i) {
			out = binary.LittleEndian.AppendUint16(out, uint16(i))
		}
	}
	return out
}

// distinct returns the values of src in the order that they first come, and sets
// e.indexes. It returns nil when there are more than limit or maxList of them.
func distinct[T sample](e *Encoder, src []T, limit int) []T {
	const (
		hash = 0x9E3779B97F4A7C15
		mask = uint64(len(e.slots) - 1)
	)
	limit = min(limit, maxList)
	clear(e.slots[:])
	e.indexes = e.indexes[:0]
	list := unsafe.CastSlice[uint64, T](e.list[:])[:0]
	for _, v := range src {
		slot := uint64(v) * hash >> (64 - maxListWidth - 1)
		for e.slots[slot] != 0 && list[e.slots[slot]-1] != v {
			slot = (slot + 1) & mask
		}
		if e.slots[slot] == 0 {
			if len(list) == limit {
				return nil
			}
			list = append(list, v)
			e.slots[slot] = uint16(len(list))
		}
		e.indexes = append(e.indexes, e.slots[slot]-1)
	}
	return list
}

// measure returns the smallest step of a group, and the bits of the largest step less
// the smallest. Steps wrap at the size of the sample and compare as signed numbers.
func measure[T sample](g []T) (T, uint) {
	if len(g) < 2 {
		return 0, 0
	}
	// Adding half orders signed steps as unsigned ones.
	half := T(1) << (8*density[T]() - 1)
	low, high := ^T(0), T(0)
	for i := 1; i < len(g); i++ {
		step := g[i] - g[i-1] + half
		low, high = min(low, step), max(high, step)
	}
	return low - half, uint(bits.Len64(uint64(high - low)))
}

// groupOf returns the samples of group i.
func groupOf[T sample](src []T, i int) []T {
	return src[i*groupLen : min((i+1)*groupLen, len(src))]
}

// stepsSize returns the size of src as steps, or math.MaxInt when they do not fit.
func stepsSize[T sample](src []T) int {
	size := groups(len(src)) * groupSize
	for i := range groups(len(src)) {
		g := groupOf(src, i)
		_, width := measure(g)
		if width > maxStepWidth {
			return math.MaxInt
		}
		size += (int(width)*len(g) + 7) / 8
	}
	return size
}

func appendSteps[T sample](out []byte, src []T) []byte {
	start, n := len(out), groups(len(src))
	out = append(out, make([]byte, n*groupSize)...)
	for i := range n {
		g := groupOf(src, i)
		low, width := measure(g)
		entry := out[start+i*groupSize:]
		binary.LittleEndian.PutUint64(entry, uint64(g[0]))
		binary.LittleEndian.PutUint64(entry[8:], uint64(low))
		binary.LittleEndian.PutUint32(entry[16:], uint32(len(out)-start))
		entry[20] = uint8(width)
		w := bitWriter{out: out}
		for k := 1; k < len(g); k++ {
			w.add(uint64(g[k]-g[k-1]-low), width)
		}
		// The last sample has no step, but takes its bits.
		w.add(0, width)
		out = w.close()
	}
	return out
}

// bitWriter appends numbers of up to maxStepWidth bits to out. They fill each byte from
// its lowest bit.
type bitWriter struct {
	out []byte
	// word holds the n bits that do not fill a byte yet.
	word uint64
	n    uint
}

func (w *bitWriter) add(v uint64, width uint) {
	w.word |= v << w.n
	w.n += width
	for w.n >= 8 {
		w.out = append(w.out, byte(w.word))
		w.word >>= 8
		w.n -= 8
	}
}

func (w *bitWriter) close() []byte {
	if w.n > 0 {
		w.out = append(w.out, byte(w.word))
	}
	return w.out
}
