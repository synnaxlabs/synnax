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
	"encoding/binary"
	"io"
	"math/rand/v2"
	"os"
	"path"
	"strconv"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/place"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/cesium/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	fstestutil "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Checked reads on the pointer log", func() {
	It("Should refuse a read of a block whose bytes changed on disk, and name its key",
		func(ctx SpecContext) {
			fs := xfs.NewMem()
			db := MustOpenContext(cesium.Open(
				ctx,
				"",
				cesium.WithFS(fs), heldIdentity(fs),
				cesium.WithReadsChecked(),
				cesium.WithRandom(rand.NewPCG(1, 2)),
				cesium.WithLogFileSize(minLogFileSize),
			))
			StartRun(db.Run)
			idx, data := GenerateChannelKey(), GenerateChannelKey()
			keys := []cesium.ChannelKey{idx, data}
			chs := withIndex(idx, data, telem.Int64T)
			Expect(commitOn(
				ctx, db, idx, 10*telem.SecondTS, testutil.Types(chs...),
				telem.MultiFrame(keys, []telem.Series{
					telem.NewSeriesSecondsTSV(10, 11, 12),
					telem.NewSeriesV[int64](1, 2, 3),
				}),
			)).To(Succeed())
			Expect(
				MustSucceed(db.Read(ctx, telem.TimeRangeMax, data)).Get(data).Series,
			).
				To(HaveLen(1))
			flip(fs, data, 8)
			dir := strconv.FormatUint(uint64(data), 10)
			Expect(db.Read(ctx, telem.TimeRangeMax, data)).Error().To(SatisfyAll(
				MatchError(place.ErrCorrupt),
				MatchError(ContainSubstring("of key "+dir+" fails two reads")),
			))
			Expect(MustSucceed(db.Read(ctx, telem.TimeRangeMax, idx)).Get(idx).Series).
				To(HaveLen(1), "another key reads on")
		})

	It("Should read the samples of a variable type around a damaged block, and fail "+
		"a read of a sample in it", func(ctx SpecContext) {
		fs := xfs.NewMem()
		open := func() (*cesium.DB, error) {
			return cesium.Open(
				ctx,
				"",
				cesium.WithFS(fs), heldIdentity(fs),
				cesium.WithLogFileSize(minLogFileSize),
				cesium.WithReadsChecked(),
				cesium.WithLogFileSize(minLogFileSize),
			)
		}
		db := MustSucceed(open())
		stop := StartRun(db.Run)
		idx, data := GenerateChannelKey(), GenerateChannelKey()
		keys := []cesium.ChannelKey{idx, data}
		chs := withIndex(idx, data, telem.StringT)
		// 3,000 samples of 100 bytes fill blocks 0 to 3 of the segment.
		const count = 3_000
		stamps := make([]telem.TimeStamp, count)
		values := make([]string, count)
		for i := range count {
			stamps[i] = telem.SecondTS + telem.TimeStamp(i)*telem.MillisecondTS
			values[i] = strings.Repeat("a", 99)
		}
		Expect(commitOn(
			ctx, db, idx, stamps[0], testutil.Types(chs...),
			telem.MultiFrame(keys, []telem.Series{
				telem.NewSeries(stamps),
				telem.NewSeries(values),
			}),
		)).To(Succeed())
		stop()
		Expect(db.Close(ctx)).To(Succeed())
		flip(fs, data, 2*65_536+100)
		db = MustOpenContext(open())
		StartRun(db.Run)
		read := func(i int) (cesium.Frame, error) {
			return db.Read(ctx, stamps[i].SpanRange(1), data)
		}
		for _, i := range []int{0, count - 1} {
			Expect(MustSucceed(read(i)).Get(data).Series).
				To(HaveExactElements(MatchSeriesDataV(values[i])))
		}
		Expect(read(count / 2)).Error().To(MatchError(place.ErrCorrupt))
	})

	// The change is at stream offset 4 of the clock, in the first stamp, or of a key of
	// variable density, in the bytes of its first sample. Neither change makes an
	// unchecked cut fail.
	DescribeTable(
		"Should refuse a delete whose cut reads a block that changed on disk, "+
			"and delete nothing",
		func(ctx SpecContext, variable bool) {
			fs := xfs.NewMem()
			db := MustOpenContext(cesium.Open(
				ctx,
				"",
				cesium.WithFS(fs), heldIdentity(fs),
				cesium.WithReadsChecked(),
				cesium.WithRandom(rand.NewPCG(1, 2)),
				cesium.WithLogFileSize(minLogFileSize),
			))
			StartRun(db.Run)
			idx, data := GenerateChannelKey(), GenerateChannelKey()
			keys := []cesium.ChannelKey{idx, data}
			dt, series := telem.Int64T, telem.NewSeriesV[int64](1, 2, 3, 4)
			changed := idx
			if variable {
				dt, series = telem.StringT, telem.NewSeriesV("a", "bb", "ccc", "dddd")
				changed = data
			}
			chs := withIndex(idx, data, dt)
			Expect(commitOn(
				ctx, db, idx, 10*telem.SecondTS, testutil.Types(chs...),
				telem.MultiFrame(keys, []telem.Series{
					telem.NewSeriesSecondsTSV(10, 11, 12, 13),
					series,
				}),
			)).To(Succeed())
			flip(fs, changed, 4)
			Expect(db.DeleteTimeRange(
				ctx,
				[]cesium.ChannelKey{data},
				nil,
				(11 * telem.SecondTS).Range(13*telem.SecondTS),
			)).To(SatisfyAll(
				MatchError(place.ErrCorrupt),
				MatchError(ContainSubstring("fails two reads")),
			))
			flip(fs, changed, 4)
			Expect(MustSucceed(db.Read(ctx, telem.TimeRangeMax, data)).Get(data).Len()).
				To(Equal(int64(4)))
		},
		Entry("in a stamp of its clock", false),
		Entry("in a sample of a key of variable density", true),
	)
})

var _ = Describe("Reads on the pointer log with read checks off", func() {
	It("Should look a stamp up in its clock with 8-byte reads", func(ctx SpecContext) {
		rec := fstestutil.NewRecorder(xfs.NewMem())
		db := mustOpenDBOnFS(ctx, rec)
		idx, data := GenerateChannelKey(), GenerateChannelKey()
		chs := withIndex(idx, data, telem.Float32T)
		// 100,000 stamps take 13 blocks, so a whole-block read differs from a stamp.
		const n = 100_000
		stamps := make([]telem.TimeStamp, n)
		for i := range stamps {
			stamps[i] = telem.TimeStamp(i+1) * telem.MillisecondTS
		}
		Expect(write(ctx, db, stamps[0], telem.MultiFrame(
			[]cesium.ChannelKey{idx, data},
			[]telem.Series{
				telem.NewSeries(stamps),
				telem.NewSeries(make([]float32, n)),
			},
		), chs...)).To(Succeed())
		dir := strconv.FormatUint(uint64(idx), 10) + "/"
		onClock := func(e fstestutil.Event) bool { return strings.HasPrefix(e.Name, dir) }
		rec.Reset()
		s := stamps[n/3]
		fr := MustSucceed(db.Read(ctx, s.Range(s+1), data))
		Expect(fr.Get(data).Len()).To(BeEquivalentTo(1))
		reads := rec.Count(fstestutil.MatchOp(fstestutil.OpReadAt), onClock)
		Expect(reads).To(BeNumerically(">", 0))
		Expect(rec.Count(
			fstestutil.MatchOp(fstestutil.OpReadAt), onClock, fstestutil.MatchLength(8),
		)).To(Equal(reads))
	})

	It("Should refuse a segment file shorter than its pointer as corrupt, not as the "+
		"end of the range", func(ctx SpecContext) {
		fs := xfs.NewMem()
		db := mustOpenDBOnFS(ctx, fs)
		idx, data := GenerateChannelKey(), GenerateChannelKey()
		chs := withIndex(idx, data, telem.Int64T)
		Expect(write(ctx, db, 10*telem.SecondTS, telem.MultiFrame(
			[]cesium.ChannelKey{idx, data},
			[]telem.Series{
				telem.NewSeriesSecondsTSV(10, 11, 12),
				telem.NewSeriesV[int64](1, 2, 3),
			},
		), chs...)).To(Succeed())
		dir := strconv.FormatUint(uint64(data), 10)
		f := openSegment(fs, data)
		Expect(f.Truncate(4)).To(Succeed())
		Expect(f.Close()).To(Succeed())
		Expect(db.Read(ctx, telem.TimeRangeMax, data)).Error().To(SatisfyAll(
			MatchError(place.ErrCorrupt),
			Not(MatchError(io.EOF)),
			MatchError(ContainSubstring("of key "+dir+": EOF")),
		))
	})
})

var _ = Describe("Checked read check", func() {
	It("Should read every committed sample when the first read of each segment "+
		"block is bad", func(ctx SpecContext) {
		disk := fstestutil.Intercept(xfs.NewMem())
		db := MustOpenContext(cesium.Open(
			ctx,
			"",
			cesium.WithFS(disk),
			cesium.WithLogFileSize(minLogFileSize),
			cesium.WithRandom(rand.NewPCG(1, 2)),
			cesium.WithReadsChecked(),
		))
		StartRun(db.Run)
		idx, data := GenerateChannelKey(), GenerateChannelKey()
		keys := []cesium.ChannelKey{idx, data}
		types := testutil.Types(
			testutil.Channel{Key: idx, IsIndex: true, DataType: telem.TimestampT},
			testutil.Channel{Key: data, Index: idx, DataType: telem.Int64T},
		)
		// 40,000 samples of 8 bytes fill four full blocks and a tail of each segment.
		const count = 40_000
		stamps := make([]telem.TimeStamp, count)
		values := make([]int64, count)
		for i := range count {
			stamps[i] = 10*telem.SecondTS + telem.TimeStamp(i)*telem.MillisecondTS
			values[i] = int64(i) * 7
		}
		fr := telem.MultiFrame(keys, []telem.Series{
			telem.NewSeries(stamps),
			telem.NewSeries(values),
		})
		Expect(commitOn(ctx, db, idx, 10*telem.SecondTS, types, fr)).To(Succeed())
		// The second read of an offset is good.
		flipReads(disk, at(".seg", fstestutil.OpReadAt), 1)
		read := func(tr telem.TimeRange) []int64 {
			GinkgoHelper()
			fr := MustSucceed(db.Read(ctx, tr, data))
			var out []int64
			for _, s := range fr.Get(data).Series {
				for i := 0; i+8 <= len(s.Data); i += 8 {
					out = append(out, int64(binary.LittleEndian.Uint64(s.Data[i:])))
				}
			}
			return out
		}
		Expect(read(telem.TimeRangeMax)).To(Equal(values))
		// A bounded read looks up its stamps in the clock segment first. Its bounds lie
		// inside the full blocks 0 and 3, so it holds a full block with its trailer.
		Expect(read(telem.TimeRange{
			Start: stamps[5_000],
			End:   stamps[30_000],
		})).To(Equal(values[5_000:30_000]))
	})
})

var _ = Describe("Check: a channel whose segment file is missing", func() {
	DescribeTable("Should refuse a read of the channel as corrupt, read its index on, "+
		"and free the key for a new channel at a Delete", func(
		ctx SpecContext,
		reopen bool,
	) {
		fs := xfs.NewMem()
		db, closeDB := breakOpen(ctx, fs)
		types := testutil.Types(
			testutil.Channel{Key: breakIdx, IsIndex: true, DataType: telem.TimestampT},
			testutil.Channel{Key: breakData, Index: breakIdx, DataType: telem.Int64T},
		)
		breakWrite(ctx, db, 10, 11, 12)
		segs := breakSegments(fs)
		Expect(segs).To(HaveLen(1))
		Expect(fs.Remove(segs[0])).To(Succeed())
		if reopen {
			closeDB()
			db, closeDB = breakOpen(ctx, fs)
		}
		DeferCleanup(func() { closeDB() })
		Expect(breakRead(ctx, db)).Error().To(SatisfyAll(
			beMarked(place.ErrCorrupt),
			MatchError(os.ErrNotExist),
			MatchError(ContainSubstring("segment file "+segs[0]+" is missing")),
		))
		fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, breakIdx))
		Expect(fr.Get(breakIdx).Len()).To(BeEquivalentTo(3))
		Expect(db.Delete([]cesium.ChannelKey{breakData})).To(Succeed())
		Eventually(fs.Exists).WithArguments(path.Dir(segs[0])).Should(BeFalse())
		Eventually(func() error {
			w, err := db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: []cesium.ChannelKey{breakIdx, breakData},
				Clock:    breakIdx,
				Start:    13 * telem.SecondTS,
				Types:    types,
			})
			if err != nil {
				return err
			}
			return w.Close(ctx)
		}).Should(Succeed())
		Expect(breakValues(ctx, db)).To(BeEmpty())
	},
		Entry("while the database stays open", false),
		Entry("after a reopen", true),
	)
})
