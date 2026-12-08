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
	"io"
	"math/rand/v2"
	"os"
	"strconv"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/place"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// segmentFile returns the name in fs of the one segment file of key.
func segmentFile(fs xfs.FS, key cesium.ChannelKey) string {
	GinkgoHelper()
	dir := strconv.FormatUint(uint64(key), 10)
	var segs []string
	for _, e := range MustSucceed(fs.List(dir)) {
		if strings.HasSuffix(e.Name(), ".seg") {
			segs = append(segs, e.Name())
		}
	}
	Expect(segs).To(HaveLen(1))
	return dir + "/" + segs[0]
}

// openSegment opens the one segment file of key on fs for reads and writes.
func openSegment(fs xfs.FS, key cesium.ChannelKey) xfs.File {
	GinkgoHelper()
	return MustSucceed(fs.Open(segmentFile(fs, key), os.O_RDWR))
}

// flip flips the low bit of the byte at file offset off of the one segment of key.
func flip(fs xfs.FS, key cesium.ChannelKey, off int64) {
	GinkgoHelper()
	f := openSegment(fs, key)
	b := make([]byte, 1)
	MustSucceed(f.ReadAt(b, off))
	b[0] ^= 1
	MustSucceed(f.WriteAt(b, off))
	Expect(f.Close()).To(Succeed())
}

var _ = Describe("Checked reads on the pointer log", func() {
	It("Should refuse a read of a block whose bytes changed on disk, and name its key",
		func(ctx SpecContext) {
			fs := xfs.NewMem()
			db := MustOpen(cesium.Open(
				ctx,
				"",
				cesium.WithFS(fs),
				cesium.WithPointerLog(),
				cesium.WithReadsChecked(),
				cesium.WithRandom(rand.NewPCG(1, 2)),
				cesium.WithLogFileSize(telem.Size(log.MinFileSize)),
			))
			StartRun(db.Run)
			idx, data := GenerateChannelKey(), GenerateChannelKey()
			keys := []cesium.ChannelKey{idx, data}
			Expect(db.CreateChannel(
				ctx,
				cesium.Channel{
					Key: idx, IsIndex: true, DataType: telem.TimestampT,
				},
				cesium.Channel{
					Key:      data,
					Index:    idx,
					DataType: telem.Int64T,
				},
			)).To(Succeed())
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: keys,
				Clock:    idx,
				Start:    10 * telem.SecondTS,
			}))
			MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
				telem.NewSeriesSecondsTSV(10, 11, 12),
				telem.NewSeriesV[int64](1, 2, 3),
			}), nil))
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Close()).To(Succeed())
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

	It("Should check each block that the offset scan of a variable read reads, past "+
		"the samples of the read", func(ctx SpecContext) {
		fs := xfs.NewMem()
		open := func() (*cesium.DB, error) {
			return cesium.Open(
				ctx,
				"",
				cesium.WithFS(fs),
				cesium.WithPointerLog(),
				cesium.WithReadsChecked(),
			)
		}
		db := MustSucceed(open())
		stop := StartRun(db.Run)
		idx, data := GenerateChannelKey(), GenerateChannelKey()
		keys := []cesium.ChannelKey{idx, data}
		Expect(db.CreateChannel(
			ctx,
			cesium.Channel{Key: idx, IsIndex: true, DataType: telem.TimestampT},
			cesium.Channel{Key: data, Index: idx, DataType: telem.StringT},
		)).To(Succeed())
		// 3,000 samples of 100 bytes fill blocks 0 to 3 of the segment.
		const count = 3_000
		stamps := make([]telem.TimeStamp, count)
		values := make([]string, count)
		for i := range count {
			stamps[i] = telem.SecondTS + telem.TimeStamp(i)*telem.MillisecondTS
			values[i] = strings.Repeat("a", 99)
		}
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: keys,
			Clock:    idx,
			Start:    stamps[0],
		}))
		MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
			telem.NewSeries(stamps),
			telem.NewSeries(values),
		}), nil))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close()).To(Succeed())
		stop()
		Expect(db.Close()).To(Succeed())
		flip(fs, data, 2*65_536+100)
		// A new database has no offsets of the segment, so the read of the first sample
		// scans the whole pointer for them before it reads the sample.
		db = MustOpen(open())
		StartRun(db.Run)
		tr := telem.TimeRange{Start: stamps[0], End: stamps[0] + 1}
		Expect(db.Read(ctx, tr, data)).Error().To(MatchError(place.ErrCorrupt))
	})

	// The change is at stream offset 4 of the clock, in the first stamp, or of a key of
	// variable density, in the bytes of its first sample. Neither change makes an
	// unchecked cut fail.
	DescribeTable(
		"Should refuse a delete whose cut reads a block that changed on disk, "+
			"and delete nothing",
		func(ctx SpecContext, variable bool) {
			fs := xfs.NewMem()
			db := MustOpen(cesium.Open(
				ctx,
				"",
				cesium.WithFS(fs),
				cesium.WithPointerLog(),
				cesium.WithReadsChecked(),
				cesium.WithRandom(rand.NewPCG(1, 2)),
				cesium.WithLogFileSize(telem.Size(log.MinFileSize)),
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
			Expect(db.CreateChannel(
				ctx,
				cesium.Channel{Key: idx, IsIndex: true, DataType: telem.TimestampT},
				cesium.Channel{Key: data, Index: idx, DataType: dt},
			)).To(Succeed())
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: keys,
				Clock:    idx,
				Start:    10 * telem.SecondTS,
			}))
			MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
				telem.NewSeriesSecondsTSV(10, 11, 12, 13),
				series,
			}), nil))
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Close()).To(Succeed())
			flip(fs, changed, 4)
			Expect(db.DeleteTimeRange(
				ctx,
				[]cesium.ChannelKey{data},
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

	It("Should refuse read checks without the pointer log", func(ctx SpecContext) {
		fs := xfs.NewMem()
		Expect(cesium.Open(
			ctx,
			"",
			cesium.WithFS(fs),
			cesium.WithReadsChecked(),
		)).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("read checks need the pointer log layout")),
		))
		Expect(fs.List("")).To(BeEmpty())
	})
})

var _ = Describe("Reads on the pointer log of a segment whose file is missing", func() {
	It("Should refuse the read as corrupt, name the file, and read other keys on",
		func(ctx SpecContext) {
			fs := xfs.NewMem()
			db := MustOpen(cesium.Open(
				ctx,
				"",
				cesium.WithFS(fs),
				cesium.WithPointerLog(),
				cesium.WithRandom(rand.NewPCG(1, 2)),
				cesium.WithLogFileSize(telem.Size(log.MinFileSize)),
			))
			StartRun(db.Run)
			idx, data := GenerateChannelKey(), GenerateChannelKey()
			keys := []cesium.ChannelKey{idx, data}
			Expect(db.CreateChannel(
				ctx,
				cesium.Channel{
					Key: idx, IsIndex: true, DataType: telem.TimestampT,
				},
				cesium.Channel{Key: data, Index: idx, DataType: telem.Int64T},
			)).To(Succeed())
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: keys,
				Clock:    idx,
				Start:    10 * telem.SecondTS,
			}))
			MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
				telem.NewSeriesSecondsTSV(10, 11, 12),
				telem.NewSeriesV[int64](1, 2, 3),
			}), nil))
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Close()).To(Succeed())
			name := segmentFile(fs, data)
			Expect(fs.Remove(name)).To(Succeed())
			Expect(db.Read(ctx, telem.TimeRangeMax, data)).Error().To(SatisfyAll(
				beMarked(place.ErrCorrupt),
				MatchError(os.ErrNotExist),
				MatchError(ContainSubstring("segment file "+name+" is missing")),
			))
			Expect(MustSucceed(db.Read(ctx, telem.TimeRangeMax, idx)).Get(idx).Series).
				To(HaveLen(1), "another key reads on")
		})
})

var _ = Describe("Reads on the pointer log with read checks off", func() {
	It("Should look a stamp up in its clock with 8-byte reads", func(ctx SpecContext) {
		rec := NewRecorder(xfs.NewMem())
		db := mustOpenDBOnFS(ctx, rec, cesium.WithPointerLog())
		idx, data := GenerateChannelKey(), GenerateChannelKey()
		Expect(db.CreateChannel(
			ctx,
			cesium.Channel{
				Key:      idx,
				IsIndex:  true,
				DataType: telem.TimestampT,
			},
			cesium.Channel{
				Key:      data,
				Index:    idx,
				DataType: telem.Float32T,
			},
		)).To(Succeed())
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
		))).To(Succeed())
		dir := strconv.FormatUint(uint64(idx), 10) + "/"
		onClock := func(e Event) bool { return strings.HasPrefix(e.Name, dir) }
		rec.Reset()
		s := stamps[n/3]
		fr := MustSucceed(db.Read(ctx, s.Range(s+1), data))
		Expect(fr.Get(data).Len()).To(BeEquivalentTo(1))
		reads := rec.Count(MatchOp(OpReadAt), onClock)
		Expect(reads).To(BeNumerically(">", 0))
		Expect(rec.Count(MatchOp(OpReadAt), onClock, MatchLength(8))).To(Equal(reads))
	})

	It("Should refuse a segment file shorter than its pointer as corrupt, not as the "+
		"end of the range", func(ctx SpecContext) {
		fs := xfs.NewMem()
		db := mustOpenDBOnFS(ctx, fs, cesium.WithPointerLog())
		idx, data := GenerateChannelKey(), GenerateChannelKey()
		Expect(db.CreateChannel(
			ctx,
			cesium.Channel{Key: idx, IsIndex: true, DataType: telem.TimestampT},
			cesium.Channel{Key: data, Index: idx, DataType: telem.Int64T},
		)).To(Succeed())
		Expect(write(ctx, db, 10*telem.SecondTS, telem.MultiFrame(
			[]cesium.ChannelKey{idx, data},
			[]telem.Series{
				telem.NewSeriesSecondsTSV(10, 11, 12),
				telem.NewSeriesV[int64](1, 2, 3),
			},
		))).To(Succeed())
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
