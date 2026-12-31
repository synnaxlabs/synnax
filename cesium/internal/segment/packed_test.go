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
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/pack"
	"github.com/synnaxlabs/cesium/internal/place"
	"github.com/synnaxlabs/cesium/internal/segment"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	fstestutil "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// packedCfg returns the configuration of a version 5 segment of dt.
func packedCfg(dt telem.DataType) segment.Config {
	return segment.Config{
		DB:       7,
		ID:       9,
		DataType: uint8(telem.CodeOf(dt)),
		Clock:    5,
		Version:  segment.PackedVersion,
		Variable: dt.IsVariable(),
	}
}

// packTo writes raw as a version 5 segment of dt to a new file of fs, adding it in
// chunks of chunk bytes, and returns the file and its committed part. It returns false
// when the result takes more than limit bytes. The file closes at the end of the spec.
func packTo(
	fs xfs.FS,
	dt telem.DataType,
	raw []byte,
	chunk int,
	limit int64,
) (*segment.Handle, segment.Committed, bool) {
	GinkgoHelper()
	h := MustSucceed(MustSucceed(segment.NewBudget(4, 4, goExec)).Create(fs, "9.seg"))
	DeferCleanup(func() { Expect(h.Close()).To(Succeed()) })
	w := MustSucceed(segment.NewWriter(h, packedCfg(dt)))
	p := MustSucceed(segment.NewPacker(w, limit))
	for i := 0; i < len(raw); i += chunk {
		Expect(p.Add(raw[i:min(i+chunk, len(raw))])).To(Succeed())
	}
	if !MustSucceed(p.Close()) {
		Expect(p.Fits() && len(raw) > 0).To(BeFalse())
		return h, segment.Committed{}, false
	}
	Expect(p.Fits()).To(BeTrue())
	length, tail := w.Commit()
	return h, segment.Committed{
		Config:  packedCfg(dt),
		Key:     3,
		Length:  int64(length),
		TailCRC: tail,
	}, true
}

// mustPack packs raw samples of dt that fit.
func mustPack(
	fs xfs.FS,
	dt telem.DataType,
	raw []byte,
) (*segment.Handle, segment.Committed) {
	GinkgoHelper()
	h, s, fits := packTo(fs, dt, raw, segment.BlockSize, math.MaxInt64)
	Expect(fits).To(BeTrue())
	return h, s
}

// rewritten writes the stream bytes b of s to a new file of fs. Each block passes its
// check. The file closes at the end of the spec.
func rewritten(
	fs xfs.FS,
	s segment.Committed,
	b []byte,
) (*segment.Handle, segment.Committed) {
	GinkgoHelper()
	h := MustOpen(MustSucceed(segment.NewBudget(4, 4, goExec)).Create(fs, "9.seg"))
	w := MustSucceed(segment.NewWriter(h, s.Config))
	Expect(w.Write(b)).To(Succeed())
	_, s.TailCRC = w.Commit()
	return h, s
}

var errRead = errors.New("read failed")

// holeReader fails each read that covers a byte from from to to.
type holeReader struct {
	io.ReaderAt
	from, to int64
}

func (r *holeReader) ReadAt(p []byte, off int64) (int, error) {
	if off < r.to && off+int64(len(p)) > r.from {
		return 0, errRead
	}
	return r.ReaderAt.ReadAt(p, off)
}

// fixed returns n little-endian samples of density bytes, each from at.
func fixed(density, n int, at func(i int) uint64) []byte {
	var (
		b = make([]byte, density*n)
		v [8]byte
	)
	for i := range n {
		binary.LittleEndian.PutUint64(v[:], at(i))
		copy(b[i*density:], v[:density])
	}
	return b
}

// mixed returns blocks of samples of density bytes that pack in different ways: equal
// samples, noise, a few values, and small steps.
func mixed(density, blocks int) []byte {
	r := rand.New(rand.NewPCG(4, uint64(density)))
	perBlock := segment.BlockSize / density
	return fixed(density, blocks*perBlock, func(i int) uint64 {
		switch i / perBlock % 4 {
		case 0:
			return uint64(i / 3_000)
		case 1:
			return r.Uint64()
		case 2:
			return r.Uint64N(5) * 0x9E3779B97F4A7C15
		default:
			return uint64(i)*1_000 + r.Uint64N(200)
		}
	})
}

var _ = Describe("Packed", func() {
	for fsName, makeFS := range fstestutil.FileSystems {
		Context(fsName, func() {
			var rd *segment.Reader
			BeforeEach(func() { rd = segment.NewReader(segment.NewCache(1 << 20)) })

			DescribeTable("Should read every sample back",
				func(dt telem.DataType, blocks, less int) {
					density := int(dt.Density())
					raw := mixed(density, blocks)
					raw = raw[:len(raw)-less*density]
					h, s := mustPack(makeFS(), dt, raw)
					Expect(s.Length % segment.BlockSize).To(BeZero())
					r := rand.New(rand.NewPCG(8, 8))
					for _, checks := range []bool{true, false} {
						rd.UseChecks(checks)
						got := make([]byte, len(raw))
						Expect(rd.Unpack(h, s, got, 0)).To(Succeed())
						Expect(bytes.Equal(got, raw)).To(BeTrue())
						for range 50 {
							from := r.IntN(len(raw) / density)
							n := 1 + r.IntN(min(len(raw)/density-from, 30_000))
							got = got[:n*density]
							Expect(rd.Unpack(h, s, got, int64(from*density))).
								To(Succeed())
							want := raw[from*density:][:n*density]
							Expect(bytes.Equal(got, want)).To(BeTrue())
						}
					}
				},
				Entry("of 1 byte", telem.Uint8T, 9, 0),
				Entry("of 2 bytes", telem.Int16T, 9, 0),
				Entry("of 4 bytes", telem.Float32T, 9, 0),
				Entry("of 8 bytes", telem.Float64T, 9, 0),
				Entry("with a last block that is not full", telem.Float32T, 5, 3),
				Entry("with one block that is not full", telem.Float64T, 1, 8_000),
			)

			It(
				"Should read a segment whose table is longer than its last 4 KiB",
				func() {
					const blocks = 1_100
					raw := fixed(8, blocks*segment.BlockSize/8, func(i int) uint64 {
						return uint64(i / 1_000)
					})
					h, s := mustPack(makeFS(), telem.Int64T, raw)
					Expect(s.Length).To(BeEquivalentTo(2 * segment.BlockSize))
					got := make([]byte, 16)
					for _, k := range []int64{
						0, 511, 512, 588, 589, 590, 1_099, 1_023, 1_024, 3,
					} {
						// The two samples lie in block k and the block before it.
						off := max(k*segment.BlockSize-8, 0)
						Expect(rd.Unpack(h, s, got, off)).To(Succeed())
						Expect(got).To(Equal(raw[off : off+16]))
					}
					got = make([]byte, len(raw))
					Expect(rd.Unpack(h, s, got, 0)).To(Succeed())
					Expect(bytes.Equal(got, raw)).To(BeTrue())
				},
			)

			DescribeTable("Should refuse an entry before the last 4 KiB of the table",
				func(edit func(entry []byte), want string) {
					raw := fixed(8, 1_100*segment.BlockSize/8, func(i int) uint64 {
						return uint64(i) * 3
					})
					h, s := mustPack(makeFS(), telem.TimestampT, raw)
					b := make([]byte, s.Length)
					Expect(rd.Read(h, s, b, 0)).To(Succeed())
					edit(b[len(b)-8-1_101*8+20*8:])
					h, s = rewritten(makeFS(), s, b)
					rd = segment.NewReader(nil)
					got := make([]byte, 8)
					// The last entries are intact.
					Expect(rd.Unpack(h, s, got, 1_000*segment.BlockSize)).To(Succeed())
					refused := SatisfyAll(
						MatchError(place.ErrCorrupt),
						MatchError(ContainSubstring(want)),
					)
					Expect(rd.Unpack(h, s, got, 20*segment.BlockSize)).To(refused)
					// The search looks at block 20 of the first 41 first.
					Expect(rd.Search(h, s, 5, 0, 41*segment.BlockSize/8)).Error().
						To(refused)
				},
				Entry("that does not follow the one before it", func(e []byte) {
					binary.LittleEndian.PutUint32(e, 0)
				}, "block 19 lies from 3648 to 0"),
				Entry("of a raw block of another length", func(e []byte) {
					e[4] = byte(pack.Raw)
				}, "raw block 20 of 8192 samples"),
			)

			It("Should return the error of a read of the table", func() {
				raw := fixed(8, 1_100*segment.BlockSize/8, func(i int) uint64 {
					return uint64(i) * 3
				})
				h, s := mustPack(makeFS(), telem.TimestampT, raw)
				table := s.FileOffset(s.Length - 8 - 1_101*8)
				rd.UseChecks(false)
				got := make([]byte, 8)
				f := &holeReader{ReaderAt: h, from: table, to: table + 1}
				Expect(rd.Unpack(f, s, got, 1_000*segment.BlockSize)).To(Succeed())
				Expect(rd.Unpack(f, s, got, 0)).To(MatchError(errRead))
				Expect(rd.Search(f, s, 5, 0, 9)).Error().To(MatchError(errRead))
				f.from, f.to = 0, table
				Expect(rd.Search(f, s, 5, 0, 1_100*segment.BlockSize/8)).Error().
					To(MatchError(errRead))
				f.to = 1
				Expect(rd.Unpack(f, s, got, 0)).To(MatchError(errRead))
				Expect(rd.Search(f, s, 5, 0, 9)).Error().To(MatchError(errRead))
				rd.UseChecks(true)
				Expect(rd.Unpack(f, s, got, 0)).To(MatchError(errRead))
			})

			It("Should lay out the blocks, zeros, the table, and the footer", func() {
				const perBlock = segment.BlockSize / 2
				raw := fixed(2, 2*perBlock+3, func(i int) uint64 {
					if i < perBlock {
						return 7
					}
					// A noise that no method packs, then three more samples.
					return uint64(i) * 0x9E37 % 65_521
				})
				h, s := mustPack(makeFS(), telem.Uint16T, raw)
				got := make([]byte, s.Length)
				Expect(rd.Read(h, s, got, 0)).To(Succeed())
				const end = 4 + segment.BlockSize + 6
				want := binary.LittleEndian.AppendUint16(nil, 7)
				want = binary.LittleEndian.AppendUint16(want, perBlock-1)
				want = append(want, raw[segment.BlockSize:]...)
				Expect(want).To(HaveLen(end))
				want = append(want, make([]byte, 2*segment.BlockSize-end-4*8-8)...)
				for _, e := range []struct {
					at     uint32
					method pack.Method
					count  uint16
				}{{0, pack.Runs, 1}, {4, pack.Raw, 0}, {end - 6, pack.Raw, 0}, {at: end}} {
					want = binary.LittleEndian.AppendUint32(want, e.at)
					want = append(want, byte(e.method), 0)
					want = binary.LittleEndian.AppendUint16(want, e.count)
				}
				want = binary.LittleEndian.AppendUint64(want, uint64(len(raw)))
				Expect(bytes.Equal(got, want)).To(BeTrue())
			})

			It("Should write the same bytes for any size of its adds", func() {
				raw := mixed(4, 6)
				var want []byte
				for _, chunk := range []int{segment.BlockSize, 4, 70_004, len(raw)} {
					h, s, fits := packTo(
						makeFS(), telem.Float32T, raw, chunk, math.MaxInt64,
					)
					Expect(fits).To(BeTrue())
					got := make([]byte, s.Length)
					Expect(rd.Read(h, s, got, 0)).To(Succeed())
					// The segments share one identity, so drop what rd holds of it.
					rd = segment.NewReader(nil)
					if want == nil {
						want = got
					}
					Expect(bytes.Equal(got, want)).To(BeTrue())
				}
			})

			DescribeTable("Should fit up to its limit",
				func(blocks int, limit int64, want bool) {
					_, _, fits := packTo(
						makeFS(),
						telem.Float64T,
						fixed(8, blocks*segment.BlockSize/8, func(int) uint64 {
							return rand.Uint64()
						}),
						segment.BlockSize,
						limit,
					)
					Expect(fits).To(Equal(want))
				},
				Entry("at it", 3, int64(4*segment.BlockSize), true),
				Entry("a byte past it", 3, int64(4*segment.BlockSize-1), false),
				Entry("far past it", 9, int64(2*segment.BlockSize), false),
				Entry("with no samples", 0, int64(math.MaxInt64), false),
			)

			DescribeTable("NewClockPacker should fit only stamps that rise",
				func(edit func(stamps []int64), want bool) {
					stamps := irregular(3*segment.BlockSize/segment.StampSize-1, 9)
					edit(stamps)
					h := MustOpen(MustSucceed(segment.NewBudget(4, 4, goExec)).
						Create(makeFS(), "9.seg"))
					w := MustSucceed(segment.NewWriter(h, packedCfg(telem.TimestampT)))
					p := MustSucceed(segment.NewClockPacker(w, math.MaxInt64))
					Expect(p.Add(stampBytes(stamps))).To(Succeed())
					Expect(p.Close()).To(Equal(want))
					Expect(p.Fits()).To(Equal(want))
				},
				Entry("that rise", func([]int64) {}, true),
				Entry("the first of which is the least", func(stamps []int64) {
					stamps[0] = math.MinInt64
				}, true),
				Entry("that repeat in a block", func(stamps []int64) {
					stamps[10] = stamps[9]
				}, false),
				Entry("that repeat across blocks", func(stamps []int64) {
					first := segment.BlockSize / segment.StampSize
					stamps[first] = stamps[first-1]
				}, false),
				Entry("that repeat in the last block", func(stamps []int64) {
					stamps[len(stamps)-1] = stamps[len(stamps)-2]
				}, false),
				Entry("that fall", func(stamps []int64) {
					stamps[10] = stamps[8]
				}, false),
			)

			It("NewClockPacker should refuse a type that no method packs", func() {
				h := MustOpen(MustSucceed(segment.NewBudget(4, 4, goExec)).
					Create(makeFS(), "9.seg"))
				w := MustSucceed(segment.NewWriter(h, packedCfg(telem.UUIDT)))
				Expect(segment.NewClockPacker(w, math.MaxInt64)).Error().
					To(MatchError(validate.ErrValidation))
			})

			DescribeTable("NewPacker should refuse a type that no method packs",
				func(dt telem.DataType) {
					Expect(segment.Packable(uint8(telem.CodeOf(dt)))).To(BeFalse())
					h := MustOpen(MustSucceed(segment.NewBudget(4, 4, goExec)).
						Create(makeFS(), "9.seg"))
					w := MustSucceed(segment.NewWriter(h, packedCfg(dt)))
					Expect(segment.NewPacker(w, math.MaxInt64)).Error().
						To(MatchError(validate.ErrValidation))
				},
				Entry("of 16 bytes", telem.UUIDT),
				Entry("of variable density", telem.StringT),
				Entry("of video, which is compressed already", telem.VideoT),
			)

			DescribeTable("Packable should take a type of 1, 2, 4, or 8 bytes",
				func(dt telem.DataType) {
					Expect(segment.Packable(uint8(telem.CodeOf(dt)))).To(BeTrue())
				},
				Entry("of 1 byte", telem.Uint8T),
				Entry("of 2 bytes", telem.Int16T),
				Entry("of 4 bytes", telem.Float32T),
				Entry("of 8 bytes", telem.TimestampT),
			)

			DescribeTable("MaxPackedSize should be the limit that any samples fit",
				func(n int) {
					raw := make([]byte, n)
					for i := range raw {
						raw[i] = byte(rand.Uint32())
					}
					limit := segment.MaxPackedSize(int64(n))
					_, c, fits := packTo(makeFS(), telem.Int64T, raw, 4096, limit)
					Expect(fits).To(BeTrue())
					Expect(c.Length).To(Equal(limit))
				},
				Entry("of one sample", 8),
				Entry("of one block", segment.BlockSize),
				Entry("of some blocks and a part", 5*segment.BlockSize+16),
			)

			It("Should refuse part of a sample", func() {
				h := MustOpen(MustSucceed(segment.NewBudget(4, 4, goExec)).
					Create(makeFS(), "9.seg"))
				w := MustSucceed(segment.NewWriter(h, packedCfg(telem.Float64T)))
				p := MustSucceed(segment.NewPacker(w, math.MaxInt64))
				Expect(p.Add(make([]byte, 12))).To(Succeed())
				Expect(p.Close()).Error().To(MatchError(ContainSubstring(
					"12 bytes hold no whole number of samples of 8 bytes",
				)))
			})

			It("Should not fit when its last write fails", func() {
				h := MustOpen(MustSucceed(segment.NewBudget(4, 4, goExec)).
					Create(makeFS(), "9.seg"))
				cfg := packedCfg(telem.Float64T)
				cfg.MaxLength = segment.BlockSize - 1
				w := MustSucceed(segment.NewWriter(h, cfg))
				p := MustSucceed(segment.NewPacker(w, math.MaxInt64))
				Expect(p.Add(make([]byte, segment.BlockSize))).To(Succeed())
				Expect(p.Close()).Error().To(MatchError(validate.ErrValidation))
			})

			DescribeTable("Should find each stamp of a clock",
				func(stamps []int64, first, n int) {
					h, s := mustPack(makeFS(), telem.TimestampT, stampBytes(stamps))
					part := stamps[first : first+n]
					search := func(x int64) (lower, upper int64) {
						GinkgoHelper()
						return MustSucceed2(rd.Search(h, s, x, int64(first), int64(n)))
					}
					for _, checks := range []bool{true, false} {
						rd.UseChecks(checks)
						for i := 0; i < n; i += 1 + n/500 {
							lower, upper := search(part[i])
							Expect(lower).To(BeEquivalentTo(i))
							Expect(upper).To(BeEquivalentTo(i))
							if i > 0 && part[i-1] < part[i]-1 {
								lower, upper = search(part[i] - 1)
								Expect(lower).To(BeEquivalentTo(i - 1))
								Expect(upper).To(BeEquivalentTo(i))
							}
						}
						lower, upper := search(part[0] - 1)
						Expect(lower).To(BeEquivalentTo(-1))
						Expect(upper).To(BeZero())
						lower, upper = search(part[n-1] + 1)
						Expect(lower).To(BeEquivalentTo(n - 1))
						Expect(upper).To(BeEquivalentTo(n))
					}
					Expect(s.Stamp(rd, h, int64(8*first), 2)).To(Equal(part[2]))
				},
				Entry("with random gaps", irregular(60_000, 1), 0, 60_000),
				Entry("of part of it", irregular(60_000, 1), 9_000, 40_123),
				Entry("of part of one block", irregular(60_000, 1), 9_000, 300),
				Entry("with gaps too large to pack",
					func() []int64 {
						r := rand.New(rand.NewPCG(3, 3))
						x, all := int64(math.MinInt64)+9, make([]int64, 20_000)
						for i := range all {
							x += 2 + r.Int64N(math.MaxInt64/20_000)*2 - 1
							all[i] = x
						}
						return all
					}(), 0, 20_000),
				Entry("with one step", regular(100, 40_000, 20_000), 5, 19_000),
			)

			It("Should tell one segment from the next", func() {
				a, b := mixed(4, 3), mixed(8, 5)
				ha, sa := mustPack(makeFS(), telem.Float32T, a)
				hb, sb := mustPack(makeFS(), telem.Float64T, b)
				// Give the second segment another identity, as another file has.
				rd.UseChecks(false)
				sb.ID++
				got := make([]byte, 1_000)
				for range 2 {
					Expect(rd.Unpack(ha, sa, got, 800)).To(Succeed())
					Expect(got).To(Equal(a[800:1_800]))
					Expect(rd.Unpack(hb, sb, got, 800)).To(Succeed())
					Expect(got).To(Equal(b[800:1_800]))
				}
			})

			It("Should read each packed block once for reads that follow", func() {
				raw := fixed(8, segment.BlockSize/8, func(i int) uint64 {
					return uint64(i / 900)
				})
				h, s := mustPack(makeFS(), telem.Int64T, raw)
				rd.UseChecks(false)
				c := &countingReader{ReaderAt: h}
				got := make([]byte, 80)
				for off := int64(0); off < 8_000; off += 80 {
					Expect(rd.Unpack(c, s, got, off)).To(Succeed())
					Expect(got).To(Equal(raw[off : off+80]))
				}
				// One read of the table and one of the block.
				Expect(c.reads).To(Equal(2))
			})

			DescribeTable("Should allocate nothing to unpack a block that it holds",
				func(block int64) {
					h, s := mustPack(makeFS(), telem.Int64T, mixed(8, 9))
					// Go puts an integer below 256 in an interface with no allocation.
					s.Key = 1 << 20
					got, off := make([]byte, 80), block*segment.BlockSize
					Expect(rd.Unpack(h, s, got, off)).To(Succeed())
					var err error
					Expect(testing.AllocsPerRun(10, func() {
						err = errors.Join(err, rd.Unpack(h, s, got, off))
					})).To(BeZero())
					Expect(err).ToNot(HaveOccurred())
				},
				Entry("of runs", int64(0)),
				Entry("of a list", int64(2)),
				Entry("of steps", int64(3)),
			)

			DescribeTable("Should refuse a stored byte that fails its check",
				func(at func(s segment.Committed) int64) {
					stamps := irregular(20_000, 6)
					h, s := mustPack(makeFS(), telem.TimestampT, stampBytes(stamps))
					f := &flipReader{ReaderAt: h, at: s.FileOffset(at(s)), left: -1}
					Expect(rd.Unpack(f, s, make([]byte, 8*20_000), 0)).
						To(MatchError(place.ErrCorrupt))
					Expect(rd.Search(f, s, stamps[3], 0, 20_000)).Error().
						To(MatchError(place.ErrCorrupt))
				},
				Entry("of a packed block", func(segment.Committed) int64 { return 40 }),
				Entry("of the table",
					func(s segment.Committed) int64 { return s.Length - 9 }),
				Entry("of the footer",
					func(s segment.Committed) int64 { return s.Length - 1 }),
			)

			It("Should check a block again after a read without checks", func() {
				h, s := mustPack(makeFS(), telem.Int64T, stampBytes(irregular(99, 6)))
				f := &flipReader{ReaderAt: h, at: s.FileOffset(40), left: -1}
				rd.UseChecks(false)
				got := make([]byte, 8*99)
				Expect(rd.Unpack(f, s, got, 0)).To(Succeed())
				rd.Reset()
				Expect(rd.Unpack(f, s, got, 0)).To(MatchError(place.ErrCorrupt))
			})

			It("Should check a block that it read without checks after a checked read "+
				"of another block", func() {
				h, s := mustPack(makeFS(), telem.Int64T, mixed(8, 9))
				f := &flipReader{ReaderAt: h, at: s.FileOffset(3), left: -1}
				got := make([]byte, 80)
				Expect(rd.Unpack(f, s, got, 8*segment.BlockSize)).To(Succeed())
				rd.UseChecks(false)
				Expect(rd.Unpack(f, s, got, 0)).To(Succeed())
				rd.UseChecks(true)
				Expect(rd.Unpack(f, s, got, 0)).To(MatchError(place.ErrCorrupt))
			})

			DescribeTable("Should refuse a table that does not make sense",
				func(edit func(b []byte), want string) {
					stamps := irregular(20_000, 6)
					h, s := mustPack(makeFS(), telem.TimestampT, stampBytes(stamps))
					b := make([]byte, s.Length)
					Expect(rd.Read(h, s, b, 0)).To(Succeed())
					edit(b)
					rd = segment.NewReader(nil)
					h, s = rewritten(makeFS(), s, b)
					refused := SatisfyAll(
						MatchError(place.ErrCorrupt),
						MatchError(ContainSubstring("segment 9 of key 3")),
						MatchError(MatchRegexp(want)),
					)
					Expect(rd.Unpack(h, s, make([]byte, 8*20_000), 0)).To(refused)
					Expect(rd.Search(h, s, stamps[3], 0, 20_000)).Error().To(refused)
				},
				Entry("a raw length of zero", func(b []byte) {
					binary.LittleEndian.PutUint64(b[len(b)-8:], 0)
				}, "raw length 0"),
				Entry("a raw length past 4 GiB", func(b []byte) {
					binary.LittleEndian.PutUint64(b[len(b)-8:], 1<<40)
				}, "raw length 1099511627776"),
				Entry("a raw length with part of a sample", func(b []byte) {
					binary.LittleEndian.PutUint64(b[len(b)-8:], 8*20_000+1)
				}, "raw length 160001"),
				Entry("a raw length with more entries than the file", func(b []byte) {
					binary.LittleEndian.PutUint64(b[len(b)-8:], 1<<31)
				}, "raw length 2147483648 does not fit"),
				Entry("a raw length that is too short", func(b []byte) {
					binary.LittleEndian.PutUint64(b[len(b)-8:], 8*19_999)
				}, "of (159992|19999): "),
				Entry("a block that ends before it starts", func(b []byte) {
					binary.LittleEndian.PutUint32(b[len(b)-8-3*8:], 0)
				}, "block 0 lies from 0 to 0"),
				Entry("a block that reads past the table", func(b []byte) {
					binary.LittleEndian.PutUint32(b[len(b)-8-3*8:], uint32(len(b)))
				}, "block 0 lies from 0 to 65536"),
				Entry("a raw block that is not as long as its samples", func(b []byte) {
					b[len(b)-8-4*8+4] = byte(pack.Raw)
				}, "raw block 0 of 8192 samples"),
				Entry("a method that does not exist", func(b []byte) {
					b[len(b)-8-4*8+4] = 200
				}, "method 200"),
			)

			It("Should refuse a clock block that holds no steps", func() {
				raw := fixed(8, 3*segment.BlockSize/8, func(i int) uint64 {
					return uint64(i / 100)
				})
				h, s := mustPack(makeFS(), telem.TimestampT, raw)
				Expect(rd.Search(h, s, 5, 0, int64(len(raw)/8))).Error().To(SatisfyAll(
					MatchError(place.ErrCorrupt),
					MatchError(ContainSubstring("block 1 of a clock has method 1")),
				))
				Expect(rd.Search(h, s, 5, 0, 100)).Error().
					To(MatchError(place.ErrCorrupt))
			})

			DescribeTable("Should refuse a segment that version 5 cannot be",
				func(edit func(s *segment.Committed), want string) {
					h, s := mustPack(
						makeFS(),
						telem.Int64T,
						stampBytes(irregular(9, 6)),
					)
					edit(&s)
					Expect(rd.Unpack(h, s, make([]byte, 8), 0)).To(SatisfyAll(
						MatchError(place.ErrCorrupt),
						MatchError(ContainSubstring(want)),
					))
				},
				Entry("no block", func(s *segment.Committed) { s.Length = 0 },
					"length 0 is no whole number of blocks"),
				Entry("part of a block", func(s *segment.Committed) { s.Length++ },
					"length 65537 is no whole number of blocks"),
				Entry("samples of 16 bytes", func(s *segment.Committed) {
					s.DataType = uint8(telem.CodeOf(telem.UUIDT))
				}, "it cannot hold data type"),
			)

			DescribeTable("Should refuse a read of other than whole samples",
				func(n int, off int64) {
					h, s := mustPack(
						makeFS(),
						telem.Int64T,
						stampBytes(irregular(9, 6)),
					)
					Expect(rd.Unpack(h, s, make([]byte, n), off)).
						To(MatchError(ContainSubstring("holds no whole samples")))
				},
				Entry("at its start", 8, int64(4)),
				Entry("at its end", 12, int64(0)),
				Entry("before the first", 8, int64(-8)),
			)

			DescribeTable("Should refuse a read or a search past the samples",
				func(n int, off int64) {
					h, s := mustPack(
						makeFS(), telem.TimestampT, stampBytes(irregular(9, 6)),
					)
					Expect(rd.Unpack(h, s, make([]byte, 8*n), off*8)).
						To(MatchError(place.ErrCorrupt))
					Expect(rd.Search(h, s, 5, off, int64(n))).Error().
						To(MatchError(place.ErrCorrupt))
				},
				Entry("by one", 2, int64(8)),
				Entry("by all", 1, int64(9)),
			)

			DescribeTable("Should name the segment of a file that is too short",
				func(keep int64) {
					raw := mixed(8, 4)
					h, s := mustPack(makeFS(), telem.Int64T, raw)
					short := io.NewSectionReader(h, 0, keep)
					for _, checks := range []bool{true, false} {
						rd.UseChecks(checks)
						Expect(rd.Unpack(short, s, make([]byte, len(raw)), 0)).
							To(SatisfyAll(
								MatchError(place.ErrCorrupt),
								MatchError(ContainSubstring("segment 9 of key 3")),
							))
					}
				},
				Entry("with no table", int64(segment.BlockSize)),
				Entry("with nothing", int64(0)),
			)
		})
	}
})
