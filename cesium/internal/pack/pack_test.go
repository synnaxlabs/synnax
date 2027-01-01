// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package pack_test

import (
	"encoding/binary"
	"fmt"
	"math"
	"math/rand/v2"
	"slices"
	"sort"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/pack"
	"github.com/synnaxlabs/cesium/internal/place"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/unsafe"
)

// bytesOf returns the n samples that at gives, each in density little-endian bytes.
func bytesOf(density, n int, at func(i int) uint64) []byte {
	b := make([]byte, 0, n*density)
	for i := range n {
		word := binary.LittleEndian.AppendUint64(nil, at(i))
		b = append(b, word[:density]...)
	}
	return b
}

// packed packs raw and returns the block. Its spare bytes are all ones, so a decode
// that uses one fails, and its memory ends after them, so a decode that passes them
// panics.
func packed(raw []byte, density int) pack.Block {
	out, h := new(pack.Encoder).Encode(nil, raw, density)
	return blockOf(out, h, density, len(raw)/density)
}

func blockOf(b []byte, h pack.Header, density, samples int) pack.Block {
	for range pack.Spare {
		b = append(b, 0xff)
	}
	return pack.Block{
		Header:  h,
		Density: density,
		Samples: samples,
		Bytes:   slices.Clip(b),
	}
}

func size(b pack.Block) int { return len(b.Bytes) - pack.Spare }

// expectExact expects each of a set of windows of b to decode to that part of raw.
func expectExact(b pack.Block, raw []byte) {
	GinkgoHelper()
	var (
		d    pack.Decoder
		n    = b.Samples
		cuts = []int{0, 1, 7, 8, 9, 63, 64, 1023, 1024, 1025, n / 2, n - 9, n - 1, n}
	)
	for _, from := range cuts {
		for _, to := range cuts {
			if from < 0 || from > to || to > n {
				continue
			}
			dst := make([]byte, (to-from)*b.Density)
			Expect(d.Decode(dst, b, from)).To(Succeed())
			if !slices.Equal(dst, raw[from*b.Density:to*b.Density]) {
				Fail("a decode changed a sample")
			}
		}
	}
}

var _ = Describe("Encode", func() {
	const full = pack.MaxBytes
	rng := func() *rand.Rand { return rand.New(rand.NewPCG(1, 2)) }
	valve := func(i int) uint64 { return uint64(i / 1000 % 2) }
	DescribeTable(
		"should pick the smallest method and give each sample back",
		func(density, n int, at func(r *rand.Rand) func(int) uint64, method pack.Method) {
			raw := bytesOf(density, n, at(rng()))
			b := packed(raw, density)
			Expect(b.Method).To(Equal(method))
			if method == pack.Raw {
				Expect(size(b)).To(Equal(len(raw)))
			} else {
				Expect(size(b)).To(BeNumerically("<", len(raw)*4/5))
			}
			expectExact(b, raw)
		},
		Entry("a valve, 1 byte", 1, full, func(*rand.Rand) func(int) uint64 {
			return valve
		}, pack.Runs),
		Entry("a setpoint, 2 bytes", 2, full/2, func(*rand.Rand) func(int) uint64 {
			return valve
		}, pack.Runs),
		Entry("a setpoint, 4 bytes", 4, full/4, func(*rand.Rand) func(int) uint64 {
			return valve
		}, pack.Runs),
		Entry("a setpoint, 8 bytes", 8, full/8, func(*rand.Rand) func(int) uint64 {
			return valve
		}, pack.Runs),
		Entry("one value for the whole block", 8, full/8,
			func(*rand.Rand) func(int) uint64 {
				return func(int) uint64 { return math.MaxUint64 }
			}, pack.Runs),
		Entry("a fast on and off signal", 1, full, func(r *rand.Rand) func(int) uint64 {
			return func(int) uint64 { return r.Uint64N(2) }
		}, pack.List),
		Entry("a sensor behind a converter, 2 bytes", 2, full/2,
			func(r *rand.Rand) func(int) uint64 {
				return func(int) uint64 { return 40 * r.Uint64N(500) }
			}, pack.List),
		Entry("a sensor behind a converter, 4 bytes", 4, full/4,
			func(r *rand.Rand) func(int) uint64 {
				return func(int) uint64 {
					return uint64(math.Float32bits(float32(r.IntN(900)) * 0.013))
				}
			}, pack.List),
		Entry("a sensor behind a converter, 8 bytes", 8, full/8,
			func(r *rand.Rand) func(int) uint64 {
				return func(int) uint64 { return math.Float64bits(float64(r.IntN(900)) * 0.013) }
			}, pack.List),
		Entry("a clock with jitter", 8, full/8, func(r *rand.Rand) func(int) uint64 {
			return func(i int) uint64 {
				return 1_700_000_000_000_000_000 + uint64(
					i,
				)*1_000_000 + r.Uint64N(
					20_000,
				)
			}
		}, pack.Steps),
		Entry("a counter that falls and wraps", 4, full/4,
			func(r *rand.Rand) func(int) uint64 {
				x := uint32(900)
				return func(int) uint64 {
					x -= r.Uint32N(5)
					return uint64(x)
				}
			}, pack.Steps),
		Entry("noise, 1 byte", 1, full, func(r *rand.Rand) func(int) uint64 {
			return func(int) uint64 { return r.Uint64() }
		}, pack.Raw),
		Entry("noise, 4 bytes", 4, full/4, func(r *rand.Rand) func(int) uint64 {
			return func(int) uint64 { return r.Uint64() }
		}, pack.Raw),
		Entry("noise around zero, 8 bytes", 8, full/8,
			func(r *rand.Rand) func(int) uint64 {
				return func(int) uint64 { return math.Float64bits(r.NormFloat64()) }
			}, pack.Raw),
		Entry("a short block", 4, 100, func(*rand.Rand) func(int) uint64 {
			return func(i int) uint64 { return uint64(i % 3) }
		}, pack.List),
		Entry("a single sample", 8, 1, func(*rand.Rand) func(int) uint64 {
			return func(int) uint64 { return 5 }
		}, pack.Raw),
		Entry("no samples", 8, 0, func(*rand.Rand) func(int) uint64 {
			return func(int) uint64 { return 5 }
		}, pack.Raw),
	)

	// Files hold these bytes, so no later version may write or read others.
	DescribeTable("should write the bytes of the format",
		func(density, n int, at func(int) uint64, h pack.Header, want []byte) {
			raw := bytesOf(density, n, at)
			out, got := new(pack.Encoder).Encode([]byte{0xaa}, raw, density)
			Expect(got).To(Equal(h))
			Expect(out).To(Equal(append([]byte{0xaa}, want...)))
			expectExact(blockOf(want, h, density, n), raw)
		},
		Entry("runs", 2, 100, func(i int) uint64 { return []uint64{0x0102, 7}[i/60] },
			pack.Header{Method: pack.Runs, Count: 2},
			[]byte{0x02, 0x01, 7, 0, 59, 0, 99, 0}),
		Entry(
			"list",
			4,
			10,
			func(i int) uint64 { return []uint64{9, 5, 0x0403}[i%3] },
			pack.Header{Method: pack.List, Width: 2, Count: 3},
			[]byte{
				9,
				0,
				0,
				0,
				5,
				0,
				0,
				0,
				3,
				4,
				0,
				0,
				0b00_10_01_00,
				0b01_00_10_01,
				0b00_10,
			},
		),
		Entry("steps", 8, 1026,
			func(i int) uint64 { return 1000 + 10*uint64(i) + uint64(i%2) },
			pack.Header{Method: pack.Steps},
			slices.Concat(
				// The first sample, the smallest step, the offset and the width of the
				// bits.
				[]byte{
					0xe8,
					3,
					0,
					0,
					0,
					0,
					0,
					0,
					9,
					0,
					0,
					0,
					0,
					0,
					0,
					0,
					48,
					0,
					0,
					0,
					2,
					0,
					0,
					0,
				},
				[]byte{
					0xe8,
					43,
					0,
					0,
					0,
					0,
					0,
					0,
					11,
					0,
					0,
					0,
					0,
					0,
					0,
					0,
					48,
					1,
					0,
					0,
					0,
					0,
					0,
					0,
				},
				slices.Repeat([]byte{0b00_10_00_10}, 255),
				[]byte{0b00_10_00_10},
			)),
		Entry("raw", 2, 3, func(i int) uint64 { return uint64(300 * i) },
			pack.Header{}, []byte{0, 0, 0x2c, 1, 0x58, 2}),
	)

	It("should keep the bits of a float that equals another one", func() {
		values := []uint64{
			math.Float64bits(0), math.Float64bits(math.Copysign(0, -1)),
			0x7ff8000000000001, 0x7ff8000000000002, math.Float64bits(math.Inf(-1)),
		}
		raw := bytesOf(8, 1000, func(i int) uint64 { return values[i%len(values)] })
		b := packed(raw, 8)
		Expect(b.Method).To(Equal(pack.List))
		expectExact(b, raw)
	})

	DescribeTable("should give back a list with indexes of each width",
		func(width int) {
			for _, density := range []int{1, 2, 4, 8} {
				if density == 1 && width > 6 || density == 2 && width > 11 {
					// So many values save less than a fifth.
					continue
				}
				n, values := pack.MaxBytes/density, uint64(1)<<width
				if width == 13 {
					// All of them save less than a fifth too.
					values = 1<<12 + 1
				}
				r := rng()
				raw := bytesOf(density, n, func(i int) uint64 {
					v := r.Uint64N(values)
					if uint64(i) < values {
						v = uint64(i)
					}
					// Spread the values, so that steps take more space.
					return v * 0x9E3779B97F4A7C15
				})
				b := packed(raw, density)
				Expect(b.Method).To(Equal(pack.List))
				Expect(b.Width).To(BeEquivalentTo(width))
				Expect(b.Count).To(BeEquivalentTo(values))
				expectExact(b, raw)
			}
		},
		func(width int) string { return fmt.Sprintf("%d bits", width) },
		Entry(nil, 1), Entry(nil, 2), Entry(nil, 3), Entry(nil, 4), Entry(nil, 5),
		Entry(nil, 6), Entry(nil, 7), Entry(nil, 8), Entry(nil, 9), Entry(nil, 10),
		Entry(nil, 11), Entry(nil, 12), Entry(nil, 13),
	)

	It("should give back steps of each width that it writes", func() {
		seen := set.New[uint8]()
		for _, density := range []int{4, 8} {
			for width := range 8 * density {
				r, x := rng(), uint64(1)<<40
				raw := bytesOf(density, 3000, func(int) uint64 {
					x += 1_000_000 + r.Uint64()>>(64-width)
					return x
				})
				b := packed(raw, density)
				if b.Method == pack.Steps {
					seen.Add(b.Bytes[20])
				}
				expectExact(b, raw)
			}
		}
		// A step of 41 bits or more saves less than steps must.
		Expect(seen).To(HaveLen(41))
	})

	It("should start each block afresh", func() {
		var (
			e pack.Encoder
			d pack.Decoder
			r = rng()
		)
		for i := range 30 {
			density := []int{1, 2, 4, 8}[i%4]
			values := r.Uint64N(30) + 1
			raw := bytesOf(
				density,
				5000,
				func(int) uint64 { return r.Uint64N(values) * 5 },
			)
			out, h := e.Encode(nil, raw, density)
			dst := make([]byte, len(raw))
			Expect(d.Decode(dst, blockOf(out, h, density, 5000), 0)).To(Succeed())
			Expect(dst).To(Equal(raw))
		}
	})

	It("should keep its memory between blocks", func() {
		var (
			r   = rand.New(rand.NewPCG(5, 6))
			raw = bytesOf(8, pack.MaxBytes/8, func(int) uint64 { return r.Uint64() })
			e   pack.Encoder
			out = make([]byte, 0, 2*pack.MaxBytes)
		)
		Expect(testing.AllocsPerRun(10, func() {
			out, _ = e.Encode(out[:0], raw, 8)
		})).To(BeZero())
	})

	It("should store samples of another density raw", func() {
		raw := make([]byte, 160)
		out, h := new(pack.Encoder).Encode(nil, raw, 16)
		Expect(h).To(Equal(pack.Header{}))
		Expect(out).To(Equal(raw))
	})
})

var _ = Describe("Decode", func() {
	steps := func() pack.Block {
		GinkgoHelper()
		b := packed(bytesOf(8, 3000, func(i int) uint64 {
			return uint64(i)*1000 + uint64(i%7)
		}), 8)
		Expect(b.Method).To(Equal(pack.Steps))
		return b
	}
	list := func() pack.Block {
		GinkgoHelper()
		b := packed(bytesOf(4, 3000, func(i int) uint64 { return uint64(i % 5) }), 4)
		Expect(b.Method).To(Equal(pack.List))
		return b
	}
	runs := func() pack.Block {
		GinkgoHelper()
		b := packed(bytesOf(1, 3000, func(i int) uint64 { return uint64(i / 1000) }), 1)
		Expect(b.Method).To(Equal(pack.Runs))
		return b
	}
	raw := func() pack.Block {
		return blockOf(make([]byte, 24_000), pack.Header{}, 8, 3000)
	}

	DescribeTable(
		"should refuse a block that breaks the format",
		func(create func() pack.Block, damage func(*pack.Block)) {
			b := create()
			damage(&b)
			dst := make([]byte, 3000*max(1, min(b.Density, 8)))
			Expect(new(pack.Decoder).Decode(dst, b, 0)).To(MatchError(place.ErrCorrupt))
		},
		Entry("an unknown method", raw, func(b *pack.Block) { b.Method = 4 }),
		Entry("an unknown density", raw, func(b *pack.Block) { b.Density = 3 }),
		Entry("no spare bytes", raw, func(b *pack.Block) { b.Bytes = b.Bytes[:20] }),
		Entry("more samples than a block holds", raw, func(b *pack.Block) {
			b.Samples = 8193
			b.Bytes = make([]byte, 8*8193+pack.Spare)
		}),
		Entry("raw samples that are cut", raw, func(b *pack.Block) {
			b.Bytes = b.Bytes[8:]
		}),
		Entry("a list with no width", list, func(b *pack.Block) { b.Width = 0 }),
		Entry(
			"a list with too wide an index",
			list,
			func(b *pack.Block) { b.Width = 14 },
		),
		Entry("a list with more values than its indexes reach", list,
			func(b *pack.Block) { b.Count = 9 }),
		Entry("a list of another size", list, func(b *pack.Block) { b.Count = 4 }),
		Entry("runs of another size", runs, func(b *pack.Block) { b.Count = 2 }),
		Entry("runs that do not rise", runs, func(b *pack.Block) {
			binary.LittleEndian.PutUint16(b.Bytes[5:], 10)
		}),
		Entry("runs that end early", runs, func(b *pack.Block) {
			binary.LittleEndian.PutUint16(b.Bytes[7:], 2500)
		}),
		Entry("runs that end late", runs, func(b *pack.Block) {
			binary.LittleEndian.PutUint16(b.Bytes[7:], 3000)
		}),
		Entry("steps with no room for their groups", steps, func(b *pack.Block) {
			b.Bytes = b.Bytes[:71+pack.Spare]
		}),
		Entry("steps of a small sample", steps, func(b *pack.Block) { b.Density = 2 }),
		Entry(
			"steps with too many bits",
			steps,
			func(b *pack.Block) { b.Bytes[20] = 57 },
		),
		Entry("steps with more bits than a sample", func() pack.Block {
			b := packed(bytesOf(4, 3000, func(i int) uint64 {
				return uint64(i)*1000 + uint64(i%7)
			}), 4)
			Expect(b.Method).To(Equal(pack.Steps))
			return b
		}, func(b *pack.Block) { b.Bytes[20] = 33 }),
		Entry("steps with bits past the block", steps, func(b *pack.Block) {
			binary.LittleEndian.PutUint32(b.Bytes[2*24+16:], uint32(size(*b)-10))
		}),
		Entry("steps with bits in the entries", steps, func(b *pack.Block) {
			binary.LittleEndian.PutUint32(b.Bytes[16:], 71)
		}),
	)

	It("should refuse samples that the block does not hold", func() {
		d, b := new(pack.Decoder), raw()
		Expect(d.Decode(make([]byte, 16), b, 2999)).To(MatchError(place.ErrCorrupt))
		Expect(d.Decode(make([]byte, 16), b, -1)).To(MatchError(place.ErrCorrupt))
	})

	It("should read an index past the end of its list as zero", func() {
		d, dst := new(pack.Decoder), make([]byte, 4)
		// Leave other values in the memory of the decoder.
		full := packed(
			bytesOf(4, 3000, func(i int) uint64 { return uint64(i%8) + 1 }),
			4,
		)
		Expect(d.Decode(dst, full, 0)).To(Succeed())
		b := list()
		b.Bytes[5*4] |= 0b111
		Expect(d.Decode(dst, b, 0)).To(Succeed())
		Expect(dst).To(Equal([]byte{0, 0, 0, 0}))
	})

	It("should never read past a damaged block", func() {
		r := rand.New(rand.NewPCG(3, 4))
		var d pack.Decoder
		for _, create := range []func() pack.Block{raw, runs, list, steps} {
			whole := create()
			for range 2000 {
				b := whole
				b.Bytes = slices.Clone(whole.Bytes)
				for range 1 + r.IntN(3) {
					b.Bytes[r.IntN(min(size(b), 200))] = byte(r.Uint32())
				}
				switch r.IntN(4) {
				case 0:
					b.Method = pack.Method(r.IntN(5))
				case 1:
					b.Width = uint8(r.IntN(16))
				case 2:
					b.Count = uint16(r.IntN(9000))
				}
				from := r.IntN(b.Samples)
				dst := make([]byte, (b.Samples-from)*b.Density)
				Expect(
					d.Decode(dst, b, from),
				).To(Or(Succeed(), MatchError(place.ErrCorrupt)))
			}
		}
	})

	It("should fill memory of any alignment", func() {
		at := func(i int) uint64 { return uint64(i % 300) }
		raw := bytesOf(8, 4000, at)
		b := packed(raw, 8)
		dst := make([]byte, len(raw)+1)
		Expect(new(pack.Decoder).Decode(dst[1:], b, 0)).To(Succeed())
		Expect(dst[1:]).To(Equal(raw))
	})
})

var _ = Describe("Search", func() {
	DescribeTable("should count the stamps below each one",
		func(n int, step func(r *rand.Rand, i int) int64, method pack.Method) {
			r, x := rand.New(rand.NewPCG(5, 6)), int64(-5000)
			raw := bytesOf(8, n, func(i int) uint64 {
				x += step(r, i)
				return uint64(x)
			})
			b, stamps := packed(raw, 8), unsafe.CastSlice[byte, int64](raw)
			Expect(b.Method).To(Equal(method))
			for i := 0; i < n; i += 1 + i/40 {
				for _, stamp := range []int64{stamps[i] - 1, stamps[i], stamps[i] + 1} {
					want := sort.Search(
						n,
						func(k int) bool { return stamps[k] >= stamp },
					)
					Expect(b.Search(stamp)).To(Equal(want))
				}
			}
			Expect(b.Search(math.MinInt64)).To(Equal(0))
			Expect(b.Search(math.MaxInt64)).To(Equal(n))
		},
		Entry("a clock with jitter", 8192, func(r *rand.Rand, _ int) int64 {
			return 1_000_000 + r.Int64N(1000)
		}, pack.Steps),
		Entry("a last group of one stamp", 2049, func(r *rand.Rand, _ int) int64 {
			return 1_000_000 + r.Int64N(1000)
		}, pack.Steps),
		Entry("groups with one step", 3000, func(_ *rand.Rand, i int) int64 {
			return int64(1+i/1024) * 500
		}, pack.Steps),
		Entry("a clock that stays raw", 3000, func(r *rand.Rand, _ int) int64 {
			return 1 + r.Int64N(1<<50)
		}, pack.Raw),
	)

	DescribeTable("should refuse a damaged block",
		func(damage func(*pack.Block)) {
			b := packed(bytesOf(8, 3000, func(i int) uint64 {
				return uint64(i)*1000 + uint64(i%7)
			}), 8)
			Expect(b.Method).To(Equal(pack.Steps))
			damage(&b)
			Expect(b.Search(5000)).Error().To(MatchError(place.ErrCorrupt))
		},
		Entry("a list", func(b *pack.Block) { b.Method = pack.List }),
		Entry("samples that are no stamps", func(b *pack.Block) { b.Density = 4 }),
		Entry("no room for the groups", func(b *pack.Block) {
			b.Bytes = b.Bytes[:71+pack.Spare]
		}),
		Entry("bits past the block", func(b *pack.Block) {
			binary.LittleEndian.PutUint32(b.Bytes[16:], uint32(size(*b)-10))
		}),
	)
})
