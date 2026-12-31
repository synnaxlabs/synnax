// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package segment_test

import (
	"bytes"
	"encoding/binary"
	"io"
	"math"
	"math/rand/v2"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/domain"
	"github.com/synnaxlabs/cesium/internal/place"
	"github.com/synnaxlabs/cesium/internal/segment"
	xfs "github.com/synnaxlabs/x/io/fs"
	fstestutil "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// clockCfg is the configuration of a version 2 clock segment.
var clockCfg = segment.Config{
	DB:       7,
	ID:       9,
	DataType: 8,
	Clock:    5,
	Version:  segment.ProgressionVersion,
}

// stampBytes returns stamps as int64 values, little-endian.
func stampBytes(stamps []int64) []byte {
	b := make([]byte, 0, 8*len(stamps))
	for _, x := range stamps {
		b = binary.LittleEndian.AppendUint64(b, uint64(x))
	}
	return b
}

// encode writes stamps as a version 2 segment to a new file of fs, adding them in
// chunks of chunk stamps, and returns the file and its committed part. It returns false
// when the result takes more than limit bytes or the stamps do not rise. The file
// closes at the end of the spec.
func encode(
	fs xfs.FS,
	stamps []int64,
	chunk int,
	limit int64,
) (*segment.Handle, segment.Committed, bool) {
	GinkgoHelper()
	h := MustSucceed(MustSucceed(segment.NewBudget(4, 4, goExec)).Create(fs, "9.seg"))
	DeferCleanup(func() { Expect(h.Close()).To(Succeed()) })
	w := MustSucceed(segment.NewWriter(h, clockCfg))
	e := segment.NewProgressionEncoder(w, limit)
	b := stampBytes(stamps)
	add := func() {
		GinkgoHelper()
		for i := 0; i < len(b); i += 8 * chunk {
			Expect(e.Add(b[i:min(i+8*chunk, len(b))])).To(Succeed())
		}
	}
	add()
	if !MustSucceed(e.Rewind()) {
		return h, segment.Committed{}, false
	}
	add()
	Expect(e.Close()).To(Succeed())
	length, tail := w.Commit()
	return h, segment.Committed{Config: clockCfg, Length: int64(length), TailCRC: tail},
		true
}

// written writes the stream bytes b, whole blocks, to a new file of fs as a version 2
// segment, and returns the file and its committed part. Each block passes its check.
// The file closes at the end of the spec.
func written(fs xfs.FS, b []byte) (*segment.Handle, segment.Committed) {
	GinkgoHelper()
	h := MustSucceed(MustSucceed(segment.NewBudget(4, 4, goExec)).Create(fs, "9.seg"))
	DeferCleanup(func() { Expect(h.Close()).To(Succeed()) })
	w := MustSucceed(segment.NewWriter(h, clockCfg))
	Expect(w.Write(b)).To(Succeed())
	length, tail := w.Commit()
	return h, segment.Committed{Config: clockCfg, Length: int64(length), TailCRC: tail}
}

// footer returns the entry count, the sample count, and the raw stamp count of the
// version 2 segment s in r.
func footer(r io.ReaderAt, s segment.Committed) (entries, samples, raw uint32) {
	GinkgoHelper()
	b := make([]byte, 20)
	Expect(segment.NewReader(nil).Read(r, s, b, s.Length-20)).To(Succeed())
	return binary.LittleEndian.Uint32(b[8:]), binary.LittleEndian.Uint32(b[12:]),
		binary.LittleEndian.Uint32(b[16:])
}

// regular returns n stamps from start with one step.
func regular(start, step int64, n int) []int64 {
	s := make([]int64, n)
	for i := range s {
		s[i] = start + int64(i)*step
	}
	return s
}

// driver returns the stamps of writes of per stamps at one step, with a gap of a varied
// length before each write.
func driver(writes, per int, step int64) []int64 {
	r := rand.New(rand.NewPCG(1, 2))
	s := make([]int64, 0, writes*per)
	x := int64(1_000_000_000)
	for range writes {
		x += step + 1 + r.Int64N(step)
		for range per {
			s = append(s, x)
			x += step
		}
	}
	return s
}

// irregular returns n stamps with random gaps.
func irregular(n int, seed uint64) []int64 {
	r := rand.New(rand.NewPCG(seed, 3))
	s := make([]int64, n)
	x := int64(5)
	for i := range s {
		x += 1 + r.Int64N(1_000)
		s[i] = x
	}
	return s
}

var _ = Describe("Progressions", func() {
	for fsName, makeFS := range fstestutil.FileSystems {
		Context(fsName, func() {
			var rd *segment.Reader
			BeforeEach(func() { rd = segment.NewReader(segment.NewCache(1 << 20)) })

			// mustEncode encodes stamps that fit.
			mustEncode := func(stamps []int64) (*segment.Handle, segment.Committed) {
				GinkgoHelper()
				h, s, fits := encode(makeFS(), stamps, 1000, math.MaxInt64)
				Expect(fits).To(BeTrue())
				return h, s
			}

			DescribeTable(
				"Should read every stamp back and find each one",
				func(stamps []int64) {
					h, s := mustEncode(stamps)
					Expect(s.Length % segment.BlockSize).To(BeZero())
					_, samples, _ := footer(h, s)
					Expect(samples).To(BeEquivalentTo(len(stamps)))
					got := make([]byte, 8*len(stamps))
					Expect(rd.Stamps(h, s, got, 0)).To(Succeed())
					Expect(got).To(Equal(stampBytes(stamps)))
					for _, at := range [][2]int{{0, 1}, {3, 17}, {len(stamps) - 9, 9}} {
						got = make([]byte, 8*at[1])
						Expect(rd.Stamps(h, s, got, int64(at[0]))).To(Succeed())
						Expect(got).To(Equal(stampBytes(stamps[at[0] : at[0]+at[1]])))
					}
					Expect(s.Stamp(rd, h, 8*3, 2)).To(Equal(stamps[5]))
					got = make([]byte, 8*4)
					Expect(s.Stamps(rd, h, got, 8*3, 2)).To(Succeed())
					Expect(got).To(Equal(stampBytes(stamps[5:9])))
					search := func(x int64) (int64, bool) {
						GinkgoHelper()
						lower, upper := MustSucceed2(
							rd.Search(h, s, x, 0, int64(len(stamps))),
						)
						return upper, lower == upper
					}
					for i, x := range stamps {
						pos, exact := search(x)
						Expect(pos).To(BeEquivalentTo(i))
						Expect(exact).To(BeTrue())
						if i > 0 && stamps[i-1] < x-1 {
							pos, exact = search(x - 1)
							Expect(pos).To(BeEquivalentTo(i))
							Expect(exact).To(BeFalse())
						}
					}
					pos, exact := search(stamps[0] - 1)
					Expect(pos).To(BeZero())
					Expect(exact).To(BeFalse())
					pos, exact = search(stamps[len(stamps)-1] + 1)
					Expect(pos).To(BeEquivalentTo(len(stamps)))
					Expect(exact).To(BeFalse())
				},
				Entry("one step", regular(100, 40_000, 20_000)),
				Entry("writes of a Driver clock", driver(400, 125, 40_000)),
				Entry("random gaps", irregular(9_000, 1)),
				Entry("random gaps and runs", append(irregular(20, 2),
					regular(1_000_000, 3, 50)...)),
				Entry("entries in more than one table block", driver(9_000, 5, 1_000)),
				Entry(
					"a run, then a stamp more than 2^63 later",
					append(regular(math.MinInt64+10, 1_000, 20), math.MaxInt64-10),
				),
			)

			DescribeTable(
				"Should search a range of the stamps as a search of those stamps alone does",
				func(first, n int) {
					stamps := driver(400, 125, 40_000)
					h, s := mustEncode(stamps)
					part := stamps[first : first+n]
					raw := bytes.NewReader(stampBytes(part))
					probes := []int64{
						stamps[0] - 1, part[0] - 1, part[0], part[n/2], part[n/2] + 1,
						part[n-1], part[n-1] + 1, stamps[len(stamps)-1] + 1,
					}
					if first > 0 {
						probes = append(probes, stamps[first-1])
					}
					if first+n < len(stamps) {
						probes = append(probes, stamps[first+n])
					}
					for _, x := range probes {
						wantLower, wantUpper := MustSucceed2(domain.SearchStamps(
							raw,
							telem.Size(8*n),
							telem.TimeStamp(x),
						))
						lower, upper := MustSucceed2(
							rd.Search(h, s, x, int64(first), int64(n)),
						)
						Expect([2]int64{lower, upper}).
							To(Equal([2]int64{wantLower, wantUpper}), "stamp %d", x)
					}
				},
				Entry("at the start", 0, 1_000),
				Entry("inside", 10_000, 5_000),
				Entry("at the end", 49_000, 1_000),
			)

			It("Should store a Driver clock in 16 bytes per write", func() {
				h, s := mustEncode(driver(10_000, 125, 40_000))
				entries, _, raw := footer(h, s)
				Expect(entries).To(BeEquivalentTo(10_000))
				Expect(raw).To(BeZero())
				Expect(s.Length).To(BeEquivalentTo(3 * segment.BlockSize))
			})

			It("Should search a held table with one read of a table block", func() {
				stamps := driver(9_000, 5, 1_000)
				h, s := mustEncode(stamps)
				n := int64(len(stamps))
				bare := segment.NewReader(nil)
				MustSucceed2(bare.Search(h, s, stamps[0], 0, n))
				c := &countingReader{ReaderAt: h}
				for _, i := range []int{len(stamps) - 1, 0, len(stamps) / 2} {
					c.reads = 0
					lower, upper := MustSucceed2(bare.Search(c, s, stamps[i], 0, n))
					Expect(lower).To(BeEquivalentTo(i))
					Expect(upper).To(BeEquivalentTo(i))
					Expect(c.reads).To(Equal(1), "stamp %d", i)
				}
			})

			DescribeTable("Should write the same bytes for any size of its adds",
				func(chunk int) {
					stamps := append(irregular(9_000, 7), driver(400, 125, 40_000)...)
					file := func(chunk int) []byte {
						GinkgoHelper()
						h, s, fits := encode(makeFS(), stamps, chunk, math.MaxInt64)
						Expect(fits).To(BeTrue())
						b := make([]byte, s.FileOffset(s.Length))
						MustSucceed(h.ReadAt(b, 0))
						return b
					}
					Expect(file(chunk)).To(Equal(file(len(stamps))))
				},
				Entry("one stamp", 1),
				Entry("7 stamps", 7),
				Entry("4,096 stamps", 4_096),
			)

			DescribeTable(
				"Should split the stamps into entries at the format's limits",
				func(stamps []int64, entries, raw int) {
					h, s := mustEncode(stamps)
					gotEntries, _, gotRaw := footer(h, s)
					Expect(gotEntries).To(BeEquivalentTo(entries))
					Expect(gotRaw).To(BeEquivalentTo(raw))
					got := make([]byte, 8*len(stamps))
					Expect(rd.Stamps(h, s, got, 0)).To(Succeed())
					Expect(got).To(Equal(stampBytes(stamps)))
				},
				Entry("a run of 4 is raw", regular(10, 3, 4), 1, 4),
				Entry("a run of 5 is a progression", regular(10, 3, 5), 1, 0),
				Entry("a raw entry holds 8,192 stamps", irregular(8_192, 4), 1, 8_192),
				Entry(
					"a raw entry of 8,193 stamps splits",
					irregular(8_193, 4),
					2,
					8_193,
				),
				Entry("a step of 2^31 - 1", regular(0, math.MaxInt32, 5), 1, 0),
				Entry("a step of 2^31 is raw", regular(0, math.MaxInt32+1, 5), 1, 5),
				Entry(
					"a raw stamp, then a run",
					append([]int64{1}, regular(10, 2, 6)...),
					2,
					1,
				),
				Entry(
					"a run, then raw stamps",
					append(regular(10, 2, 6), 30, 33),
					2,
					2,
				),
			)

			DescribeTable("Should not fit stamps that do not rise",
				func(stamps []int64) {
					_, _, fits := encode(makeFS(), stamps, 1, math.MaxInt64)
					Expect(fits).To(BeFalse())
				},
				Entry("equal stamps", []int64{1, 2, 2, 3}),
				Entry("a stamp that falls", []int64{5, 4}),
			)

			It("Should not fit a result past its limit", func() {
				stamps := irregular(20_000, 5)
				_, _, fits := encode(makeFS(), stamps, 1000, 2*segment.BlockSize)
				Expect(fits).To(BeFalse())
				_, _, fits = encode(makeFS(), stamps, 1000, 3*segment.BlockSize)
				Expect(fits).To(BeTrue())
			})

			It("Should fail a second pass that adds other stamps", func() {
				h := MustSucceed(
					MustSucceed(segment.NewBudget(4, 4, goExec)).
						Create(makeFS(), "9.seg"),
				)
				DeferCleanup(func() { Expect(h.Close()).To(Succeed()) })
				e := segment.NewProgressionEncoder(
					MustSucceed(segment.NewWriter(h, clockCfg)),
					math.MaxInt64,
				)
				Expect(e.Add(stampBytes(regular(0, 5, 10)))).To(Succeed())
				Expect(e.Rewind()).To(BeTrue())
				Expect(e.Add(stampBytes(regular(0, 5, 9)))).To(Succeed())
				Expect(e.Close()).To(MatchError(ContainSubstring(
					"second pass of 9 stamps and 1 entries, not 10 and 1",
				)))
			})

			DescribeTable(
				"Should refuse a table byte that fails its check",
				func(at func(s segment.Committed) int64) {
					h, s := mustEncode(append(irregular(10, 6),
						regular(1_000_000, 7, 30)...))
					f := &flipReader{ReaderAt: h, at: s.FileOffset(at(s)), left: -1}
					got := make([]byte, 8*40)
					Expect(rd.Stamps(f, s, got, 0)).
						To(MatchError(place.ErrCorrupt))
					Expect(rd.Search(f, s, 1_000_000, 0, 40)).Error().
						To(MatchError(place.ErrCorrupt))
				},
				Entry("a raw stamp", func(segment.Committed) int64 { return 0 }),
				Entry("an entry", func(segment.Committed) int64 { return 80 + 17 }),
				Entry("a fence", func(segment.Committed) int64 { return 80 + 32 + 3 }),
				Entry(
					"the footer",
					func(s segment.Committed) int64 { return s.Length - 9 },
				),
			)

			It("Should refuse a footer whose counts do not fit the length", func() {
				b := make([]byte, segment.BlockSize)
				binary.LittleEndian.PutUint32(b[len(b)-12:], 1<<30)
				binary.LittleEndian.PutUint32(b[len(b)-8:], 1<<30)
				h, s := written(makeFS(), b)
				Expect(rd.Search(h, s, 5, 0, 1)).Error().To(SatisfyAll(
					MatchError(place.ErrCorrupt),
					MatchError(ContainSubstring("footer of 1073741824 entries")),
				))
			})

			DescribeTable(
				"Should refuse a fence that differs from the entry it names",
				func(edit func(stamp, pos []byte)) {
					stamps := driver(9_000, 5, 1_000)
					h, s := mustEncode(stamps)
					entries, _, raw := footer(h, s)
					b := make([]byte, s.Length)
					Expect(rd.Read(h, s, b, 0)).To(Succeed())
					// The fences follow the entries, which start at a multiple of 16.
					second := (8*int(raw)+15)&^15 + 16*int(entries) + 12
					edit(b[second:second+8], b[second+8:second+12])
					h, s = written(makeFS(), b)
					rd = segment.NewReader(nil)
					disagrees := SatisfyAll(
						MatchError(place.ErrCorrupt),
						MatchError(ContainSubstring("differs from its fence")),
					)
					got := make([]byte, 8*len(stamps))
					Expect(rd.Stamps(h, s, got, 0)).To(disagrees)
					// Each entry holds 5 stamps in 16 bytes.
					first := stamps[5*segment.BlockSize/16]
					Expect(rd.Search(h, s, first, 0, int64(len(stamps)))).
						Error().To(disagrees)
				},
				Entry("by a position before it", func(_, pos []byte) {
					binary.LittleEndian.PutUint32(
						pos,
						binary.LittleEndian.Uint32(pos)-2,
					)
				}),
				Entry("by a position after it", func(_, pos []byte) {
					binary.LittleEndian.PutUint32(
						pos,
						binary.LittleEndian.Uint32(pos)+7,
					)
				}),
				Entry("by a stamp", func(stamp, _ []byte) {
					binary.LittleEndian.PutUint64(
						stamp,
						binary.LittleEndian.Uint64(stamp)-1,
					)
				}),
			)
		})
	}
})

var _ = Describe("Pad", func() {
	var (
		fs xfs.FS
		h  *segment.Handle
	)
	BeforeEach(func() {
		fs = xfs.NewMem()
		h = MustSucceed(MustSucceed(segment.NewBudget(4, 4, goExec)).
			Create(fs, "3.seg"))
		DeferCleanup(func() { Expect(h.Close()).To(Succeed()) })
	})

	It("Should fill a fixed-density block with zeros and its trailer", func() {
		w := MustSucceed(segment.NewWriter(h, cfg))
		Expect(w.Write(pattern(100))).To(Succeed())
		Expect(w.Pad()).To(Succeed())
		padded, _ := w.Pending()
		Expect(padded).To(BeEquivalentTo(segment.BlockSize))
		Expect(w.Pad()).To(Succeed())
		padded, _ = w.Pending()
		Expect(padded).To(BeEquivalentTo(segment.BlockSize))
		length, tail := w.Commit()
		got := make([]byte, segment.BlockSize)
		s := segment.Committed{Config: cfg, Length: int64(length), TailCRC: tail}
		Expect(segment.NewReader(nil).Read(h, s, got, 0)).To(Succeed())
		Expect(got[:100]).To(Equal(pattern(100)))
		Expect(got[100:]).To(Equal(make([]byte, segment.BlockSize-100)))
	})

	It("Should count no variable-density sample in its zeros", func() {
		w := MustSucceed(segment.NewWriter(h, varCfg))
		first, _ := samples(10, 20)
		Expect(w.Write(first)).To(Succeed())
		Expect(w.Pad()).To(Succeed())
		next, _ := samples(segment.BlockSize - 4)
		Expect(w.Write(next)).To(Succeed())
		trailer := make([]byte, 8)
		// The trailer of a variable-density block is its last 16 bytes.
		at := varCfg.FileOffset(2*segment.BlockSize) - 16
		MustSucceed(h.ReadAt(trailer, at))
		Expect(binary.LittleEndian.Uint32(trailer)).To(BeEquivalentTo(2))
		Expect(binary.LittleEndian.Uint32(trailer[4:])).To(BeZero())
	})
})
