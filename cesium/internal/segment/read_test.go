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
	"encoding/binary"
	"io"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/place"
	"github.com/synnaxlabs/cesium/internal/segment"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	fstestutil "github.com/synnaxlabs/x/io/fs/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

// countingReader counts the reads of a segment file.
type countingReader struct {
	io.ReaderAt
	reads int
}

func (r *countingReader) ReadAt(p []byte, off int64) (int, error) {
	r.reads++
	return r.ReaderAt.ReadAt(p, off)
}

// flipReader flips a bit at file offset at in the next left reads that cover it, or in
// every read when left is negative, and counts the reads that cover it.
type flipReader struct {
	io.ReaderAt
	at    int64
	left  int
	reads int
}

func (r *flipReader) ReadAt(p []byte, off int64) (int, error) {
	n, err := r.ReaderAt.ReadAt(p, off)
	if r.at >= off && r.at < off+int64(n) {
		r.reads++
		if r.left != 0 {
			p[r.at-off] ^= 1
			if r.left > 0 {
				r.left--
			}
		}
	}
	return n, err
}

// destReader records the address of the first byte of each read's destination.
type destReader struct {
	io.ReaderAt
	dests []*byte
}

func (r *destReader) ReadAt(p []byte, off int64) (int, error) {
	r.dests = append(r.dests, &p[0])
	return r.ReaderAt.ReadAt(p, off)
}

// lengthReader records the length of each read.
type lengthReader struct {
	io.ReaderAt
	lengths []int
}

func (r *lengthReader) ReadAt(p []byte, off int64) (int, error) {
	r.lengths = append(r.lengths, len(p))
	return r.ReaderAt.ReadAt(p, off)
}

// failReader fails every read with err.
type failReader struct{ err error }

func (r failReader) ReadAt([]byte, int64) (int, error) { return 0, r.err }

var _ = Describe("Reader", func() {
	for fsName, makeFS := range fstestutil.FileSystems {
		Context(fsName, func() {
			var (
				budget *segment.Budget
				h      *segment.Handle
				rd     *segment.Reader
			)
			BeforeEach(func() {
				budget = MustSucceed(segment.NewBudget(4, 4, goExec))
				rd = segment.NewReader(nil)
			})

			// write writes stream to a new segment of c and returns its committed part.
			write := func(c segment.Config, stream []byte) segment.Committed {
				GinkgoHelper()
				h = MustSucceed(budget.Create(makeFS(), "3.seg"))
				DeferCleanup(func() { Expect(h.Close()).To(Succeed()) })
				w := MustSucceed(segment.NewWriter(h, c))
				Expect(w.Write(stream)).To(Succeed())
				length, tail := w.Commit()
				return segment.Committed{
					Config:  c,
					Key:     6,
					Length:  int64(length),
					TailCRC: tail,
				}
			}

			DescribeTable(
				"Should read every range of a segment and check each block",
				func(c segment.Config, stream []byte, ranges [][2]int) {
					com := write(c, stream)
					for _, r := range ranges {
						p := make([]byte, r[1]-r[0])
						Expect(rd.Read(h, com, p, int64(r[0]))).To(Succeed())
						Expect(p).To(Equal(stream[r[0]:r[1]]), "range %v", r)
					}
				},
				Entry("fixed, inside the tail", cfg, pattern(1000),
					[][2]int{{0, 1000}, {10, 20}}),
				Entry(
					"fixed, over blocks",
					cfg,
					pattern(3*segment.BlockSize+77),
					[][2]int{
						{0, 3*segment.BlockSize + 77},
						{segment.BlockSize, 2 * segment.BlockSize},
						{100, 2*segment.BlockSize + 50},
						{3 * segment.BlockSize, 3*segment.BlockSize + 77},
						{segment.BlockSize - 1, segment.BlockSize + 1},
					},
				),
				Entry("fixed, ending at a block end", cfg, pattern(2*segment.BlockSize),
					[][2]int{
						{0, 2 * segment.BlockSize},
						{segment.BlockSize + 5, 2 * segment.BlockSize},
					}),
				Entry("variable, over blocks", varCfg, first(samples(70_000, 61_000)),
					[][2]int{
						{0, 131_008},
						{segment.BlockSize - 3, 131_008},
					}),
			)

			It("Should read a held block once for reads inside it, and again after a "+
				"reset or for another block or segment", func() {
				stream := pattern(2*segment.BlockSize + 10)
				com := write(cfg, stream)
				r := &countingReader{ReaderAt: h}
				p := make([]byte, 8)
				for _, off := range []int64{100, 5000, 100} {
					Expect(rd.Read(r, com, p, off)).To(Succeed())
					Expect(p).To(Equal(stream[off : off+8]))
				}
				Expect(r.reads).To(Equal(1))
				Expect(rd.Read(r, com, p, segment.BlockSize+8)).To(Succeed())
				Expect(r.reads).To(Equal(2))
				rd.Reset()
				Expect(rd.Read(r, com, p, segment.BlockSize+8)).To(Succeed())
				Expect(r.reads).To(Equal(3), "a reset drops the block")
				other := com
				other.ID++
				Expect(rd.Read(r, other, p, segment.BlockSize+8)).
					To(MatchError(place.ErrCorrupt), "another segment has another place")
				Expect(r.reads).To(Equal(5))
			})

			It("Should hold no block after a read that fails its check", func() {
				stream := pattern(segment.BlockSize + 10)
				com := write(cfg, stream)
				p := make([]byte, 8)
				Expect(rd.Read(h, com, p, 100)).To(Succeed())
				other := com
				other.ID++
				bad := &flipReader{ReaderAt: h, at: 50, left: -1}
				Expect(rd.Read(bad, other, p, 100)).To(MatchError(place.ErrCorrupt))
				r := &countingReader{ReaderAt: h}
				Expect(rd.Read(r, com, p, 100)).To(Succeed())
				Expect(p).To(Equal(stream[100:108]))
				Expect(r.reads).To(Equal(1))
			})

			DescribeTable(
				"Should read only the bytes of each range as stored, with one read "+
					"for each block that the range crosses",
				func(c segment.Config, stream []byte, ranges [][2]int) {
					com := write(c, stream)
					for _, r := range ranges {
						lr := &lengthReader{ReaderAt: h}
						p := make([]byte, r[1]-r[0])
						Expect(
							segment.NewReader(nil).ReadStored(lr, com, p, int64(r[0])),
						).To(Succeed())
						Expect(p).To(Equal(stream[r[0]:r[1]]), "%v", r)
						n := 0
						for _, l := range lr.lengths {
							n += l
						}
						Expect(n).To(Equal(r[1]-r[0]), "%v", r)
						first := r[0] / segment.BlockSize
						last := (r[1] - 1) / segment.BlockSize
						Expect(lr.lengths).To(HaveLen(last-first+1), "%v", r)
					}
				},
				Entry("fixed, one stamp", cfg, pattern(3*segment.BlockSize+77),
					[][2]int{{segment.BlockSize + 8, segment.BlockSize + 16}}),
				Entry("fixed, over blocks", cfg, pattern(3*segment.BlockSize+77),
					[][2]int{
						{0, 3*segment.BlockSize + 77},
						{segment.BlockSize - 1, segment.BlockSize + 1},
					}),
				Entry("variable, over blocks", varCfg, first(samples(70_000, 61_000)),
					[][2]int{{segment.BlockSize - 3, 131_008}}),
			)

			It("Should return a changed byte with no error as stored, and refuse it "+
				"when checked", func() {
				stream := pattern(2 * segment.BlockSize)
				com := write(cfg, stream)
				bad := &flipReader{ReaderAt: h, at: 50, left: -1}
				p := make([]byte, 8)
				Expect(segment.NewReader(nil).ReadStored(bad, com, p, 48)).To(Succeed())
				want := append([]byte{}, stream[48:56]...)
				want[2] ^= 1
				Expect(p).To(Equal(want))
				Expect(rd.Read(bad, com, p, 48)).To(MatchError(place.ErrCorrupt))
			})

			It("Should read each block once, into place when it fits", func() {
				com := write(cfg, pattern(4*segment.BlockSize+10))
				r := &countingReader{ReaderAt: h}
				p := make([]byte, 4*segment.BlockSize+10)
				Expect(rd.Read(r, com, p, 0)).To(Succeed())
				Expect(r.reads).To(Equal(5))
			})

			It("Should read a whole block into the caller's bytes, and a part through "+
				"scratch space", func() {
				com := write(cfg, pattern(3*segment.BlockSize+10))
				r := &destReader{ReaderAt: h}
				p := make([]byte, 2*segment.BlockSize+10)
				Expect(rd.Read(r, com, p, segment.BlockSize)).To(Succeed())
				Expect(r.dests).To(HaveLen(3))
				Expect(r.dests[0]).To(BeIdenticalTo(&p[0]))
				Expect(r.dests[1]).To(BeIdenticalTo(&p[segment.BlockSize]))
				Expect(r.dests[2]).ToNot(BeIdenticalTo(&p[2*segment.BlockSize]))
			})

			It(
				"Should pass a block that fails its check on the first read only",
				func() {
					stream := pattern(2*segment.BlockSize + 10)
					com := write(cfg, stream)
					r := &flipReader{
						ReaderAt: h,
						at:       segment.BlockSize + 4 + 100,
						left:     1,
					}
					p := make([]byte, len(stream))
					Expect(rd.Read(r, com, p, 0)).To(Succeed())
					Expect(p).To(Equal(stream))
					Expect(r.reads).To(Equal(2))
				},
			)

			DescribeTable(
				"Should refuse a block that fails its check on two reads",
				func(at func(com segment.Committed) int64, msg string) {
					com := write(cfg, pattern(2*segment.BlockSize+10))
					r := &flipReader{ReaderAt: h, at: at(com), left: -1}
					p := make([]byte, com.Length)
					Expect(rd.Read(r, com, p, 0)).To(SatisfyAll(
						MatchError(place.ErrCorrupt),
						MatchError(ContainSubstring(msg)),
					))
					Expect(r.reads).To(Equal(2))
				},
				Entry("a full block", func(segment.Committed) int64 { return 5 },
					"block at stream offset 0 of segment 3 of key 6 fails two reads"),
				Entry("its trailer", func(segment.Committed) int64 {
					return segment.BlockSize + 1
				}, "block at stream offset 0 of segment 3"),
				Entry("the unfinished last block", func(segment.Committed) int64 {
					return 2*segment.BlockSize + 8 + 3
				}, "block at stream offset 131072 of segment 3"),
			)

			It("Should refuse a tail whose checksum is not the committed one", func() {
				com := write(cfg, pattern(100))
				com.TailCRC++
				Expect(rd.Read(h, com, make([]byte, 100), 0)).To(SatisfyAll(
					MatchError(place.ErrCorrupt),
					MatchError(Equal("block at stream offset 0 of segment 3 of key 6 "+
						"fails two reads: block at file offset 0 fails its check: corrupt")),
				))
			})

			It(
				"Should refuse a file shorter than the committed length as corrupt, not "+
					"as the end of the range",
				func() {
					com := write(cfg, pattern(100))
					com.Length = 200
					short := SatisfyAll(
						MatchError(place.ErrCorrupt),
						Not(MatchError(io.EOF)),
					)
					Expect(rd.Read(h, com, make([]byte, 150), 0)).To(SatisfyAll(
						short,
						MatchError(ContainSubstring("fails two reads")),
					))
					Expect(
						segment.NewReader(nil).ReadStored(h, com, make([]byte, 150), 0),
					).To(short)
					Expect(com.ReadError(io.EOF, 100)).To(short)
					Expect(com.ReadError(io.ErrUnexpectedEOF, 100)).To(short)
				},
			)

			DescribeTable("Should read a stamp as Read reads it",
				func(checked bool) {
					var stream []byte
					for i := range 2 * segment.BlockSize / 8 {
						stream = binary.LittleEndian.AppendUint64(stream, uint64(i)*10)
					}
					com := write(cfg, stream)
					if !checked {
						rd = nil
					}
					// The first and last stamps of each block.
					n := int64(segment.BlockSize / 8)
					for _, i := range []int64{0, n - 1, n, 2*n - 1} {
						Expect(com.Stamp(rd, h, 0, int(i))).
							To(Equal(i*10), "stamp %d", i)
					}
					// The stamps on each side of the edge of the first block.
					got := make([]byte, 4*8)
					Expect(com.Stamps(rd, h, got, 8, int(n-3))).To(Succeed())
					Expect(got).To(Equal(stream[8*(n-2) : 8*(n+2)]))
					bad := &flipReader{ReaderAt: h, at: 80, left: -1}
					if checked {
						Expect(com.Stamp(rd, bad, 0, 10)).Error().
							To(MatchError(place.ErrCorrupt))
					} else {
						Expect(com.Stamp(rd, bad, 0, 10)).To(Equal(int64(101)))
					}
				},
				Entry("checked", true),
				Entry("as stored with a nil reader", false),
			)

			It("Should return a read error that is not corruption as it is", func() {
				fault := errors.New("device fault")
				com := segment.Committed{Config: cfg, Key: 6, Length: 10}
				asIs := SatisfyAll(MatchError(fault), Not(MatchError(place.ErrCorrupt)))
				Expect(
					rd.Read(failReader{err: fault}, com, make([]byte, 10), 0),
				).To(asIs)
				Expect(
					segment.NewReader(nil).
						ReadStored(failReader{err: fault}, com, make([]byte, 10), 0),
				).
					To(asIs)
				Expect(com.ReadError(fault, 4)).To(SatisfyAll(
					asIs,
					MatchError(Equal("read at stream offset 4 of segment 3 of key 6: "+
						"device fault")),
				))
			})
		})
	}

	// The file is in memory, so the count leaves out OS file reads. On Windows, each
	// one takes a struct from a sync.Pool, which the race detector empties at random.
	It("Should read with no allocation", func() {
		budget := MustSucceed(segment.NewBudget(1, 1, goExec))
		h := MustSucceed(budget.Create(xfs.NewMem(), "3.seg"))
		DeferCleanup(func() { Expect(h.Close()).To(Succeed()) })
		w := MustSucceed(segment.NewWriter(h, cfg))
		Expect(w.Write(pattern(3*segment.BlockSize + 5))).To(Succeed())
		length, tail := w.Commit()
		com := segment.Committed{
			Config:  cfg,
			Key:     6,
			Length:  int64(length),
			TailCRC: tail,
		}
		rd := segment.NewReader(nil)
		p := make([]byte, 2*segment.BlockSize)
		var err error
		Expect(testing.AllocsPerRun(10, func() {
			err = errors.Join(err, rd.Read(h, com, p[:10], 100))
			err = errors.Join(err, rd.Read(h, com, p, segment.BlockSize))
		})).To(BeZero())
		Expect(err).ToNot(HaveOccurred())
	})
})
