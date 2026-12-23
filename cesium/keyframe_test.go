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
	"encoding/binary"
	"slices"
	"strconv"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("SeekKeyframe", func() {
	var (
		fs         xfs.FS
		db         *cesium.DB
		idx, video cesium.ChannelKey
	)
	BeforeEach(func() {
		fs, idx, video = xfs.NewMem(), GenerateChannelKey(), GenerateChannelKey()
	})
	stamp := func(i int) telem.TimeStamp { return telem.TimeStamp(i+1) * telem.SecondTS }
	// record writes n frames of size bytes from frame first on, in commits of batch
	// frames, of which each frame at a multiple of gop is a keyframe.
	record := func(ctx context.Context, first, n, batch, gop, size int) {
		GinkgoHelper()
		keys := []cesium.ChannelKey{idx, video}
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: keys,
			Types: map[cesium.ChannelKey]telem.DataType{
				idx: telem.TimestampT, video: telem.VideoT,
			},
			Clock: idx,
			Start: stamp(first),
		}))
		for from := first; from < first+n; from += batch {
			var (
				stamps []telem.TimeStamp
				data   []byte
			)
			for i := from; i < min(from+batch, first+n); i++ {
				stamps = append(stamps, stamp(i))
				sample := telem.EncodeVideoSample(telem.VideoSample{
					Codec:    telem.VideoCodecH264,
					Keyframe: i%gop == 0,
					Data:     slices.Repeat([]byte{byte(i)}, size),
				})
				data = binary.LittleEndian.AppendUint32(data, uint32(len(sample)))
				data = append(data, sample...)
			}
			MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
				telem.NewSeries(stamps), {DataType: telem.VideoT, Data: data},
			}), nil))
			MustSucceed2(w.Commit(ctx, nil))
		}
		Expect(w.Close(ctx)).To(Succeed())
	}
	files := func() (n int) {
		GinkgoHelper()
		for _, e := range MustSucceed(fs.List(strconv.FormatUint(uint64(video), 10))) {
			if strings.HasSuffix(e.Name(), ".seg") {
				n++
			}
		}
		return n
	}
	remove := func(ctx context.Context, start, end int, keys ...cesium.ChannelKey) {
		GinkgoHelper()
		tr := stamp(start).Range(stamp(end))
		Expect(db.DeleteTimeRange(ctx, append(keys, video), nil, tr)).To(Succeed())
	}
	open := func(bounds telem.TimeRange) *cesium.Iterator {
		GinkgoHelper()
		return MustOpen(db.OpenIterator(cesium.IteratorConfig{
			Bounds: bounds, Channels: []cesium.ChannelKey{video},
		}))
	}
	// expectKeyframe expects a seek to frame at, and to half a second after it, to find
	// the keyframe want, from which a Next reads each frame up to at.
	expectKeyframe := func(ctx context.Context, iter *cesium.Iterator, at, want int) {
		GinkgoHelper()
		for _, late := range []telem.TimeSpan{0, 500 * telem.Millisecond} {
			ts := stamp(at).Add(late)
			Expect(iter.SeekKeyframe(ctx, ts)).To(BeTrue(), "frame %d", at)
			Expect(iter.Next(ctx, stamp(want).Span(ts+1))).To(BeTrue(), "frame %d", at)
			var frames []int
			for _, s := range iter.Value().Get(video).Series {
				for b := range s.Samples() {
					v := MustSucceed(telem.DecodeVideoSample(b))
					Expect(v.Keyframe).To(Equal(len(frames) == 0), "frame %d", at)
					frames = append(frames, int(v.Data[0]))
				}
			}
			Expect(frames).To(HaveLen(at-want+1), "frame %d", at)
			Expect(frames[0]).To(Equal(want%256), "frame %d", at)
		}
	}
	expectNone := func(ctx context.Context, iter *cesium.Iterator, ats ...int) {
		GinkgoHelper()
		for _, at := range ats {
			Expect(iter.SeekKeyframe(ctx, stamp(at))).To(BeFalse(), "frame %d", at)
			Expect(iter.Error()).To(Succeed())
		}
	}

	DescribeTable("Should move to the last keyframe at or before each frame",
		func(ctx SpecContext, batch, gop, size int, opts ...cesium.Option) {
			db = mustOpenDBOnFS(ctx, fs, opts...)
			const n = 100
			record(ctx, 0, n, batch, gop, size)
			iter := open(telem.TimeRangeMax)
			for at := range n {
				expectKeyframe(ctx, iter, at, at/gop*gop)
			}
		},
		Entry("in one block", 100, 10, 40),
		Entry("over blocks", 7, 30, 20_000),
		Entry("with frames longer than a block", 7, 30, 100_000),
		Entry("with every read checked", 7, 30, 20_000, cesium.WithReadsChecked()),
		Entry("over many files", 3, 30, 20_000,
			cesium.WithFileSizeCap(100*telem.Kilobyte)),
	)

	It("Should find a keyframe in a file before that of the frame", func(
		ctx SpecContext,
	) {
		db = mustOpenDBOnFS(ctx, fs, cesium.WithFileSizeCap(100*telem.Kilobyte))
		record(ctx, 0, 60, 1, 50, 20_000)
		Expect(files()).To(BeNumerically(">", 8))
		expectKeyframe(ctx, open(telem.TimeRangeMax), 49, 0)
	})

	It("Should find a keyframe of the session before, when the next goes on with it",
		func(ctx SpecContext) {
			db = mustOpenDBOnFS(ctx, fs)
			record(ctx, 0, 20, 20, 50, 20_000)
			record(ctx, 20, 20, 3, 50, 20_000)
			expectKeyframe(ctx, open(telem.TimeRangeMax), 39, 0)
		},
	)

	It("Should find each keyframe after the DB opens again, and none for the frames "+
		"before the first of them", func(ctx SpecContext) {
		db = openDBOnFS(ctx, fs)
		stop := StartRun(db.Run)
		record(ctx, 0, 20, 20, 15, 20_000)
		stop()
		Expect(db.Close(ctx)).To(Succeed())
		db = mustOpenDBOnFS(ctx, fs)
		record(ctx, 20, 20, 3, 15, 20_000)
		Expect(files()).To(Equal(1), "both sessions share a file")
		iter := open(telem.TimeRangeMax)
		expectKeyframe(ctx, iter, 19, 15)
		expectNone(ctx, iter, 20, 29)
		expectKeyframe(ctx, iter, 39, 30)
	})

	It("Should find none where a delete took the keyframe or a frame after it", func(
		ctx SpecContext,
	) {
		db = mustOpenDBOnFS(ctx, fs)
		record(ctx, 0, 40, 40, 10, 9_000)
		remove(ctx, 10, 11)
		remove(ctx, 25, 27)
		iter := open(telem.TimeRangeMax)
		expectKeyframe(ctx, iter, 9, 0)
		expectNone(ctx, iter, 11, 19)
		expectKeyframe(ctx, iter, 24, 20)
		expectNone(ctx, iter, 27, 29)
		expectKeyframe(ctx, iter, 39, 30)
	})

	It("Should find none before a stretch of its own", func(ctx SpecContext) {
		db = mustOpenDBOnFS(ctx, fs)
		record(ctx, 0, 5, 5, 100, 40)
		record(ctx, 50, 5, 5, 100, 40)
		iter := open(telem.TimeRangeMax)
		expectKeyframe(ctx, iter, 4, 0)
		expectNone(ctx, iter, 50, 54)
	})

	It("Should find none in a stretch that another stretch splits from its keyframe",
		func(ctx SpecContext) {
			db = mustOpenDBOnFS(ctx, fs)
			record(ctx, 0, 40, 40, 30, 9_000)
			remove(ctx, 10, 20, idx)
			// The backfill lies between two parts of one file, in a file of its own.
			record(ctx, 12, 4, 4, 12, 9_000)
			iter := open(telem.TimeRangeMax)
			expectKeyframe(ctx, iter, 9, 0)
			expectKeyframe(ctx, iter, 15, 12)
			expectNone(ctx, iter, 20, 29)
			expectKeyframe(ctx, iter, 39, 30)
		},
	)

	It("Should find the same keyframes after a rewrite of the file", func(
		ctx SpecContext,
	) {
		db = mustOpenDBOnFS(ctx, fs, cesium.WithFileSizeCap(telem.Megabyte))
		record(ctx, 0, 60, 60, 7, 20_000)
		record(ctx, 60, 1, 1, 7, 40)
		size := func() telem.Size { return db.Metrics().DiskSize }
		before := size()
		remove(ctx, 1, 40)
		Eventually(size).WithTimeout(10 * time.Second).
			Should(BeNumerically("<", before-telem.Size(39*20_000*9/10)))
		iter := open(telem.TimeRangeMax)
		expectKeyframe(ctx, iter, 0, 0)
		expectNone(ctx, iter, 40, 41)
		for at := 42; at < 60; at++ {
			expectKeyframe(ctx, iter, at, at/7*7)
		}
	})

	It("Should keep to the bounds", func(ctx SpecContext) {
		db = mustOpenDBOnFS(ctx, fs)
		record(ctx, 0, 30, 30, 10, 40)
		iter := open(stamp(5).Range(stamp(25)))
		expectNone(ctx, iter, 0, 5, 9)
		expectKeyframe(ctx, iter, 19, 10)
		Expect(iter.SeekKeyframe(ctx, stamp(29))).To(BeTrue())
		Expect(iter.Next(ctx, telem.TimeSpanMax)).To(BeTrue())
		Expect(iter.Value().Get(video).Len()).To(Equal(int64(5)))
	})

	It("Should leave the view at the time when it finds none", func(ctx SpecContext) {
		db = mustOpenDBOnFS(ctx, fs)
		record(ctx, 1, 20, 20, 10, 40)
		iter := open(telem.TimeRangeMax)
		expectNone(ctx, iter, 0, 5)
		Expect(iter.Next(ctx, 3*telem.Second)).To(BeTrue())
		Expect(iter.Value().Get(video).Len()).To(Equal(int64(3)))
	})

	It("Should fail on a channel that is not video", func(ctx SpecContext) {
		db = mustOpenDBOnFS(ctx, fs)
		Expect(write(ctx, db, stamp(0), telem.MultiFrame(
			[]cesium.ChannelKey{idx, video},
			[]telem.Series{
				telem.NewSeriesV(stamp(0)), telem.NewSeries([]string{"a"}),
			},
		), withIndex(idx, video, telem.StringT)...)).To(Succeed())
		iter := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
			Bounds: telem.TimeRangeMax, Channels: []cesium.ChannelKey{video},
		}))
		Expect(iter.SeekKeyframe(ctx, stamp(0))).To(BeFalse())
		Expect(iter.Error()).To(MatchError(validate.ErrValidation))
		Expect(iter.SeekLE(ctx, stamp(0))).To(BeTrue(), "another seek clears it")
		Expect(iter.Close()).To(Succeed())
	})

	It("Should find none over a change of the type", func(ctx SpecContext) {
		db = mustOpenDBOnFS(ctx, fs)
		Expect(write(ctx, db, stamp(0), telem.MultiFrame(
			[]cesium.ChannelKey{idx, video},
			[]telem.Series{
				telem.NewSeriesV(stamp(0)), telem.NewSeries([]string{"a"}),
			},
		), withIndex(idx, video, telem.StringT)...)).To(Succeed())
		record(ctx, 1, 5, 5, 3, 40)
		iter := open(telem.TimeRangeMax)
		expectNone(ctx, iter, 0, 1, 2)
		expectKeyframe(ctx, iter, 5, 3)
	})
})
