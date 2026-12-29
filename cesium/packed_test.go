// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package cesium_test

import (
	"context"
	"maps"
	"math/rand/v2"
	"os"
	"path"
	"slices"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	handles "github.com/synnaxlabs/cesium/internal/files"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/names"
	"github.com/synnaxlabs/cesium/internal/place"
	"github.com/synnaxlabs/cesium/internal/recovery"
	"github.com/synnaxlabs/cesium/internal/segment"
	"github.com/synnaxlabs/cesium/internal/state"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/cesium/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	xtime "github.com/synnaxlabs/x/time"
)

// packSegments seals each segment in the closed root fs, and replaces each raw one of
// keys by a packed copy, with the records that a release which packs segments logs. It
// returns the identity of each copy by that of its raw segment, whose file it leaves.
func packSegments(fs xfs.FS, keys ...cesium.ChannelKey) map[uint64]uint64 {
	GinkgoHelper()
	id, _ := MustSucceed2(cesium.RootIdentity(fs))
	cfg := recovery.RootConfig{
		FS:               fs,
		Identity:         id,
		Clock:            xtime.Real,
		LogFileSize:      minLogFileSize,
		LogDeleteReserve: log.DeleteReserve,
	}
	r, _ := MustSucceed2(recovery.Open(&cfg))
	head := MustSucceed(r.PickHead())
	stateCfg := recovery.StateConfig(&cfg)
	stateCfg.Append = func(*log.Entry) {}
	stateCfg.OnHead = func(uint64, *state.Snapshot) {}
	stateCfg.OnDead = func([]state.Dead) {}
	stateCfg.Generation, stateCfg.Parts = r.Head.Generation, r.Parts.Parts()
	s := MustSucceed(state.Open(stateCfg, head))
	Expect(r.Replay(s.Replay)).To(Succeed())
	Expect(r.Rewrite()).To(Succeed())
	seal := &log.Restart{}
	Expect(s.Replay(r.Pos.Sequence, []log.Record{seal})).To(Succeed())
	limits := s.ReplaySnapshot().Limits
	next, copies := limits.Segments, make(map[uint64]uint64)
	var copied []log.Record
	for _, key := range keys {
		for _, seg := range s.ReplaySegments(key) {
			if seg.Version != segment.RawVersion || seg.Pointers.Len() == 0 {
				continue
			}
			copied = append(copied, &log.Create{
				Segment: next, Key: key, Clock: seg.Clock,
				Version: segment.PackedVersion, DataType: seg.DataType,
			}, packSegment(fs, id, key, seg, next))
			copies[seg.ID] = next
			next++
		}
	}
	records := append([]log.Record{
		&log.Reserve{Segments: next, Alignments: limits.Alignments}, seal,
	}, copied...)
	Expect(r.Restart(records)).To(Succeed())
	return copies
}

// packSegment writes the live samples of seg, a segment of key in database db, to the
// packed segment id, and returns the Replace of seg by it.
func packSegment(
	fs xfs.FS,
	db uint64,
	key cesium.ChannelKey,
	seg state.Segment,
	id uint64,
) *log.Replace {
	GinkgoHelper()
	com := handles.CommittedOf(db, key, seg)
	src := MustSucceed(fs.Open(names.Data(key, seg.ID, 0), os.O_RDONLY))
	defer func() { Expect(src.Close()).To(Succeed()) }()
	budget := MustSucceed(segment.NewBudget(1, 1, func(f func()) { f() }))
	dst := MustSucceed(budget.Create(fs, names.Data(key, id, 0)))
	cfg := com.Config
	cfg.ID, cfg.Version = id, segment.PackedVersion
	w := MustSucceed(segment.NewWriter(dst, cfg))
	p := MustSucceed(segment.NewPacker(w, 1<<30))
	rd := segment.NewReader(nil)
	r := &log.Replace{Old: seg.ID, New: id}
	var raw uint32
	for _, ptr := range seg.Pointers.All() {
		b := make([]byte, ptr.Length)
		Expect(rd.Read(src, com, b, int64(ptr.Offset))).To(Succeed())
		Expect(p.Add(b)).To(Succeed())
		r.Pointers = append(r.Pointers, log.Pointer{
			First:     int64(ptr.First),
			Last:      int64(ptr.Last),
			Alignment: uint64(ptr.Alignment),
			Offset:    raw,
			Length:    ptr.Length,
			Samples:   ptr.Samples,
		})
		raw += ptr.Length
	}
	Expect(p.Close()).To(BeTrue())
	r.Length, r.TailCRC = w.Commit()
	Expect(budget.Sync([]*segment.Handle{dst})).To(Succeed())
	Expect(dst.Close()).To(Succeed())
	Expect(fs.SyncDir(names.Dir(key))).To(Succeed())
	return r
}

// flipByteAt changes the byte at off of the file name of fs, or at off from its end
// when off is negative.
func flipByteAt(fs xfs.FS, name string, off int64) {
	GinkgoHelper()
	f := MustSucceed(fs.Open(name, os.O_RDWR))
	defer func() { Expect(f.Close()).To(Succeed()) }()
	if off < 0 {
		off += MustSucceed(f.Stat()).Size()
	}
	b := make([]byte, 1)
	MustSucceed(f.ReadAt(b, off))
	flipByte(b)
	MustSucceed(f.WriteAt(b, off))
}

// breakFrameWith damages the first frame of log 1 in fs with a record that match
// accepts, so that no record of the frame decodes.
func breakFrameWith(fs xfs.FS, match func(log.Record) bool) {
	GinkgoHelper()
	b := MustSucceed(xfs.ReadFile(fs, log.Name(1)))
	db := MustBeOK(log.HeaderDB(b))
	var d log.Decoder
	for off := int64(log.FramesStart); off+log.FrameHeaderSize <= int64(len(b)); off += 8 {
		if _, ok := log.FrameSize(b[off:]); !ok {
			continue
		}
		fr := MustSucceed(log.DecodeFrame(b[off:], db, 1, uint64(off)))
		for rest := fr.Entries; len(rest) > 0; {
			n := MustSucceed(d.Reset(rest))
			for {
				rec, more := MustSucceed2(d.Next())
				if !more {
					break
				}
				if match(rec) {
					flipByteAt(fs, log.Name(1), off+log.FrameHeaderSize+4)
					return
				}
			}
			rest = rest[n:]
		}
		off += int64(fr.Size()) - 8
	}
	Fail("log 1 holds no such record")
}

// jitterStamps returns n stamps about 1 ms apart, whose steps differ.
func jitterStamps(n int) []telem.TimeStamp {
	r := rand.New(rand.NewPCG(5, 6))
	out := make([]telem.TimeStamp, n)
	at := telem.SecondTS
	for i := range out {
		at += telem.MillisecondTS/2 + telem.TimeStamp(r.Int64N(1_000_000))
		out[i] = at
	}
	return out
}

// packedSamples returns n samples of T, each the result of f for its position.
func packedSamples[T telem.Sample](n int, f func(i int) T) telem.Series {
	out := make([]T, n)
	for i := range out {
		out[i] = f(i)
	}
	return telem.NewSeries(out)
}

var _ = Describe("Packed segments", func() {
	const n = 100_000
	var (
		fs        xfs.FS
		db        *cesium.DB
		stop      func()
		errs      *errorLog
		idx, data cesium.ChannelKey
		opts      []cesium.Option
	)
	BeforeEach(func() {
		fs, errs, opts = xfs.NewMem(), &errorLog{}, nil
		idx, data = GenerateChannelKey(), GenerateChannelKey()
	})
	open := func(ctx context.Context) {
		GinkgoHelper()
		db = MustOpenContext(cesium.Open(ctx, "", append([]cesium.Option{
			cesium.WithFS(fs), heldIdentity(fs), errs.handler(),
			cesium.WithLogFileSize(minLogFileSize),
		}, opts...)...))
		stop = StartRun(db.Run)
	}
	closeDB := func(ctx context.Context) {
		GinkgoHelper()
		stop()
		Expect(db.Close(ctx)).To(Succeed())
	}
	// write writes the samples of values at stamps, each 10,000 of them with a writer
	// of their own, so that no two of their commits share a log entry.
	write := func(ctx context.Context, stamps []telem.TimeStamp, values telem.Series) {
		GinkgoHelper()
		keys := []cesium.ChannelKey{idx, data}
		size := int(values.DataType.Density())
		for i := 0; i < len(stamps); i += 10_000 {
			end := min(i+10_000, len(stamps))
			Expect(commitOn(
				ctx, db, idx, stamps[i],
				testutil.Types(withIndex(idx, data, values.DataType)...),
				telem.MultiFrame(keys, []telem.Series{
					telem.NewSeries(stamps[i:end]),
					{DataType: values.DataType, Data: values.Data[i*size : end*size]},
				}),
			)).To(Succeed())
		}
	}
	// read returns the sample bytes of the clock and of data in tr.
	read := func(ctx context.Context, tr telem.TimeRange) (clock, values []byte) {
		GinkgoHelper()
		fr := MustSucceed(db.Read(ctx, tr, idx, data))
		for _, s := range fr.Get(idx).Series {
			clock = append(clock, s.Data...)
		}
		for _, s := range fr.Get(data).Series {
			values = append(values, s.Data...)
		}
		return clock, values
	}

	// slow returns the n samples of a sensor that changes every 40 samples.
	slow := func() telem.Series {
		return packedSamples(n, func(i int) float32 { return float32(i / 40 % 700) })
	}
	// writePacked writes values at the stamps that it returns, packs the segments of
	// the clock and of data, and leaves the database closed. It returns the identity of
	// each packed copy by that of its raw segment.
	writePacked := func(
		ctx context.Context,
		values telem.Series,
	) ([]telem.TimeStamp, map[uint64]uint64) {
		GinkgoHelper()
		stamps := jitterStamps(n)
		open(ctx)
		write(ctx, stamps, values)
		closeDB(ctx)
		copies := packSegments(fs, idx, data)
		Expect(copies).To(HaveLen(2))
		return stamps, copies
	}
	// expectRead expects the samples at positions from up to to, less those from cut[0]
	// up to cut[1], from a read of their time range.
	expectRead := func(
		ctx context.Context,
		stamps []telem.TimeStamp,
		values telem.Series,
		from, to int,
		cut ...int,
	) {
		GinkgoHelper()
		clock, got := read(ctx, stamps[from].Range(stamps[to-1]+1))
		wantClock := telem.NewSeries(stamps).Data
		parts := [][2]int{{from, to}}
		if len(cut) == 2 {
			parts = [][2]int{{from, max(from, cut[0])}, {min(to, cut[1]), to}}
		}
		var wantStamps, want []byte
		size := int(values.DataType.Density())
		for _, p := range parts {
			wantStamps = append(wantStamps, wantClock[p[0]*8:p[1]*8]...)
			want = append(want, values.Data[p[0]*size:p[1]*size]...)
		}
		Expect(slices.Equal(clock, wantStamps)).
			To(BeTrue(), "stamps %d to %d differ", from, to)
		Expect(
			slices.Equal(got, want),
		).To(BeTrue(), "samples %d to %d differ", from, to)
	}
	// fileOf returns the name and the size of the one segment file of key, once the raw
	// file of a packed segment is gone.
	fileOf := func(key cesium.ChannelKey) (name string, size int64) {
		GinkgoHelper()
		Eventually(func() int { return len(segmentFiles(fs, key)) }).Should(Equal(1))
		for name, size = range segmentFiles(fs, key) {
			name = path.Join(names.Dir(key), name)
		}
		return name, size
	}

	DescribeTable("Should read each sample back, whole and in time ranges",
		func(ctx SpecContext, checked bool, values telem.Series) {
			if checked {
				opts = append(opts, cesium.WithReadsChecked())
			}
			stamps, _ := writePacked(ctx, values)
			open(ctx)
			_, size := fileOf(data)
			Expect(size).To(BeNumerically("<", len(values.Data)))
			expectRead(ctx, stamps, values, 0, n)
			r := rand.New(rand.NewPCG(7, 8))
			for range 100 {
				from := r.IntN(n)
				expectRead(
					ctx,
					stamps,
					values,
					from,
					min(n, from+1+r.IntN(1<<r.IntN(17))),
				)
			}
			Expect(errs.sent()).To(BeEmpty())
		},
		Entry("of a slow sensor", false, slow()),
		Entry("of a slow sensor, checked", true, slow()),
		Entry("of a valve", false, packedSamples(n, func(i int) uint8 {
			return uint8(i / 5_000 % 2)
		})),
		Entry("of a counter, checked", true, packedSamples(n, func(i int) int64 {
			return int64(i)*7 + int64(i*i%13)
		})),
		Entry("of a 16-bit state", false, packedSamples(n, func(i int) uint16 {
			return uint16(i * i % 5)
		})),
	)

	It(
		"Should cut a packed clock and data segment inside a block, and unlink both once "+
			"nothing of them is live",
		func(ctx SpecContext) {
			values := slow()
			stamps, _ := writePacked(ctx, values)
			open(ctx)
			keys := []cesium.ChannelKey{data, idx}
			Expect(
				db.DeleteTimeRange(
					ctx,
					keys,
					nil,
					stamps[20_010].Range(stamps[20_050]),
				),
			).
				To(Succeed())
			expectRead(ctx, stamps, values, 20_000, 20_100, 20_010, 20_050)
			expectRead(ctx, stamps, values, 0, n, 20_010, 20_050)
			closeDB(ctx)
			open(ctx)
			expectRead(ctx, stamps, values, 20_000, 20_100, 20_010, 20_050)
			Expect(db.DeleteTimeRange(ctx, keys, nil, telem.TimeRangeMax)).To(Succeed())
			for _, key := range keys {
				Eventually(func() map[string]int64 { return segmentFiles(fs, key) }).
					Should(BeEmpty())
			}
			Expect(errs.sent()).To(BeEmpty())
		},
	)

	It("Should count the file of a packed segment, and split it by its live samples",
		func(ctx SpecContext) {
			stamps, _ := writePacked(ctx, slow())
			open(ctx)
			_, size := fileOf(data)
			whole := MustSucceed(db.DiskUsage(ctx, []cesium.ChannelKey{data}))
			Expect(whole.Channels[data].Size).To(Equal(telem.Size(size)))
			Expect(whole.Channels[data].Deleted).To(BeZero())
			Expect(db.DeleteTimeRange(
				ctx, []cesium.ChannelKey{data}, nil, stamps[0].Range(stamps[n/4]),
			)).To(Succeed())
			left := MustSucceed(db.DiskUsage(ctx, []cesium.ChannelKey{data}))
			Expect(left.Channels[data].Size).
				To(BeNumerically("~", telem.Size(size*3/4), 1))
			Expect(left.Channels[data].Deleted).
				To(BeNumerically("~", telem.Size(size/4), 1))
			// No record holds the raw length, so a deleted end counts as live.
			Expect(db.DeleteTimeRange(
				ctx, []cesium.ChannelKey{data}, nil, stamps[n/2].Range(stamps[n-1]+1),
			)).To(Succeed())
			left = MustSucceed(db.DiskUsage(ctx, []cesium.ChannelKey{data}))
			Expect(left.Channels[data].Size).
				To(BeNumerically("~", telem.Size(size/2), 1))
			Expect(left.Channels[data].Deleted).
				To(BeNumerically("~", telem.Size(size/2), 1))
		})

	It("Should preview a delete of a packed segment from the size of its file",
		func(ctx SpecContext) {
			stamps, _ := writePacked(ctx, slow())
			open(ctx)
			_, size := fileOf(data)
			preview := func(end telem.TimeStamp) cesium.DeletePreview {
				GinkgoHelper()
				return MustSucceed(db.PreviewDelete(
					ctx, []cesium.ChannelKey{data}, nil,
					[]telem.TimeRange{stamps[0].Range(end)}, nil,
				))
			}
			quarter, whole := preview(stamps[n/4]), preview(stamps[n-1]+1)
			// The preview takes the stamps for evenly spaced, and their steps differ.
			Expect(quarter.Size).
				To(BeNumerically("~", telem.Size(size/4), telem.Size(size/200)))
			Expect(quarter.Freed).To(BeZero())
			Expect(whole.Size).To(Equal(telem.Size(size)))
			Expect(whole.Freed).To(Equal(telem.Size(size)))
		})

	DescribeTable("Should return an error, and no wrong sample, for a damaged file",
		func(ctx SpecContext, checked bool, off int64) {
			if checked {
				opts = append(opts, cesium.WithReadsChecked())
			}
			writePacked(ctx, slow())
			open(ctx)
			name, _ := fileOf(data)
			flipByteAt(fs, name, off)
			Expect(db.Read(ctx, telem.TimeRangeMax, data)).Error().
				To(MatchError(place.ErrCorrupt))
		},
		// The last 12 bytes of the file are the raw length and the trailer of the
		// block.
		Entry("with a bad raw length", false, int64(-12)),
		Entry("with a bad raw length, checked", true, int64(-12)),
		Entry("with a bad sample, checked", true, int64(100)),
	)

	Describe("Repair", func() {
		repair := func(ctx context.Context) cesium.Report {
			GinkgoHelper()
			return MustSucceed(cesium.Repair(
				ctx,
				"",
				func(cesium.Report) bool { return true },
				cesium.WithFS(
					fs,
				),
				heldIdentity(fs),
				cesium.WithLogFileSize(minLogFileSize),
			))
		}

		// rawFiles returns the names of the files of the raw segments of copies.
		rawFiles := func(copies map[uint64]uint64) []string {
			GinkgoHelper()
			var out []string
			for id := range copies {
				for _, key := range []cesium.ChannelKey{idx, data} {
					if name := names.Data(key, id, 0); MustSucceed(fs.Exists(name)) {
						out = append(out, name)
					}
				}
			}
			Expect(out).To(HaveLen(len(copies)))
			return out
		}

		DescribeTable("Should bring back the samples of a lost commit",
			func(ctx SpecContext, raw bool, lost int) {
				values := slow()
				stamps, copies := writePacked(ctx, values)
				if !raw {
					for _, name := range rawFiles(copies) {
						Expect(fs.Remove(name)).To(Succeed())
					}
				}
				breakFrameWith(fs, func(r log.Record) bool {
					c, ok := r.(*log.Commit)
					return ok && c.First == int64(stamps[lost])
				})
				rep := repair(ctx)
				Expect(rep.BadFrames).To(HaveLen(1))
				Expect(rep.Unplaced).To(BeEmpty(), "report: %+v", rep)
				Expect(rep.Untimed).To(BeEmpty(), "report: %+v", rep)
				open(ctx)
				expectRead(ctx, stamps, values, 0, n)
			},
			Entry("from the packed files", false, 50_000),
			Entry("from the packed files, with the records that made the raw files",
				false, 0),
			Entry("from the raw files, with the records that made them", true, 0),
		)

		It(
			"Should set aside the packed files, and open, when the raw files are still there "+
				"and a lost commit leaves them other samples",
			func(ctx SpecContext) {
				values := slow()
				stamps, copies := writePacked(ctx, values)
				breakFrameWith(fs, func(r log.Record) bool {
					c, ok := r.(*log.Commit)
					return ok && c.First == int64(stamps[50_000])
				})
				rep := repair(ctx)
				aside := make([]uint64, len(rep.Unrecovered))
				for i, f := range rep.Unrecovered {
					aside[i] = f.Segment
				}
				Expect(aside).To(ConsistOf(slices.Collect(maps.Values(copies))))
				// No later commit shows that the lost bytes of data are the samples of
				// those stamps, so the repair lists them.
				Expect(rep.Unplaced).To(HaveExactElements(SatisfyAll(
					HaveField("Key", data), HaveField("Samples", int64(10_000)),
				)))
				open(ctx)
				clock, got := read(ctx, telem.TimeRangeMax)
				Expect(slices.Equal(clock, telem.NewSeries(stamps).Data)).To(BeTrue())
				Expect(slices.Equal(got, slices.Concat(
					values.Data[:4*50_000], values.Data[4*60_000:],
				))).To(BeTrue())
			},
		)

		It(
			"Should set aside a clock of progressions, and open, when its raw file is still "+
				"there and a lost commit leaves it other samples",
			func(ctx SpecContext) {
				values := slow()
				stamps := benchStamps(n, telem.SecondTS, telem.MillisecondTS)
				opts = []cesium.Option{atRate(heldRate)}
				open(ctx)
				write(ctx, stamps, values)
				closeDB(ctx)
				raw, _ := fileOf(idx)
				kept := MustSucceed(xfs.ReadFile(fs, raw))
				opts = []cesium.Option{atRate(fastRate)}
				open(ctx)
				write(ctx, []telem.TimeStamp{stamps[n-1] + sealGap}, telem.Series{
					DataType: values.DataType, Data: values.Data[:4],
				})
				Eventually(
					func() bool { return MustSucceed(fs.Exists(raw)) },
				).Should(BeFalse())
				closeDB(ctx)
				Expect(xfs.WriteFile(fs, raw, kept)).To(Succeed())
				breakFrameWith(fs, func(r log.Record) bool {
					c, ok := r.(*log.Commit)
					return ok && c.First == int64(stamps[50_000])
				})
				Expect(repair(ctx).BadFrames).To(HaveLen(1))
				opts = nil
				open(ctx)
				clock, _ := read(ctx, stamps[0].Range(stamps[n-1]+1))
				Expect(slices.Equal(clock, telem.NewSeries(stamps).Data)).To(BeTrue())
			},
		)

		DescribeTable("Should set aside a packed file whose records are lost",
			func(ctx SpecContext, raw bool) {
				values := slow()
				stamps, copies := writePacked(ctx, values)
				kept := make(map[string][]byte)
				for _, name := range rawFiles(copies) {
					kept[name] = MustSucceed(xfs.ReadFile(fs, name))
				}
				open(ctx)
				packed, _ := fileOf(data)
				closeDB(ctx)
				if raw {
					for name, b := range kept {
						Expect(xfs.WriteFile(fs, name, b)).To(Succeed())
					}
				}
				breakFrameWith(fs, func(r log.Record) bool {
					c, ok := r.(*log.Create)
					return ok && c.Version == segment.PackedVersion
				})
				rep := repair(ctx)
				Expect(rep.BadFrames).To(HaveLen(1))
				aside := make([]string, len(rep.Unrecovered))
				for i, f := range rep.Unrecovered {
					aside[i] = f.Filename()
				}
				Expect(aside).To(ContainElement(HavePrefix(packed)))
				Expect(fs.Exists(packed)).To(BeFalse())
				open(ctx)
				if raw {
					expectRead(ctx, stamps, values, 0, n)
				} else {
					clock, got := read(ctx, telem.TimeRangeMax)
					Expect(clock).To(BeEmpty())
					Expect(got).To(BeEmpty())
				}
			},
			Entry("and keep the raw samples when their files are there", true),
			Entry("and drop the samples when no raw file is left", false),
		)
	})
})
