// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package iterator_test

import (
	"context"
	"io"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/iterator"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/storage"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Iterator", func() {
	Describe("Happy Path", Ordered, func() {
		var s scenario
		Describe("Iteration", func() {
			BeforeAll(func(ctx SpecContext) {
				ShouldNotLeakGoroutines()
				s = DeferClose(openScenario(ctx))
				writer := MustSucceed(s.dist.Framer.OpenWriter(ctx, writer.Config{
					Keys:           s.keys,
					Start:          10 * telem.SecondTS,
					Sync:           new(true),
					ControlSubject: testSubject,
				}))
				writeBatch := func(ts ...telem.TimeStamp) {
					GinkgoHelper()
					series := make([]telem.Series, len(s.keys))
					for i := range s.keys {
						cp := make([]telem.TimeStamp, len(ts))
						copy(cp, ts)
						series[i] = telem.NewSeriesSecondsTSV(cp...)
					}
					Expect(writer.Write(frame.NewMulti(s.keys, series))).
						To(BeTrue())
				}
				writeBatch(10, 11, 12)
				writeBatch(13, 14, 15, 16, 17)
				writeBatch(18, 19, 20, 21, 22)
				Expect(
					MustCommit(writer),
				).To(BeNumerically("==", telem.SecondTS*22+1))
				Expect(writer.Close()).To(Succeed())
			})
			It(
				"Should iterate over the written telemetry",
				func(ctx SpecContext) {
					iter := MustSucceed(
						s.dist.Framer.OpenIterator(ctx, iterator.Config{
							Keys:   s.keys,
							Bounds: telem.TimeRangeMax,
						}),
					)
					Expect(iter.SeekFirst()).To(BeTrue())
					Expect(iter.Next(4 * telem.Second)).To(BeTrue())
					Expect(
						SeriesAt(iter.Value(), 0),
					).To(MatchWrittenSeries(telem.NewSeriesSecondsTSV(10, 11, 12, 13)))
					Expect(iter.SeekLast()).To(BeTrue())
					Expect(iter.Prev(6 * telem.Second)).To(BeTrue())
					Expect(
						SeriesAt(iter.Value(), 0),
					).To(MatchWrittenSeries(telem.NewSeriesSecondsTSV(17, 18, 19, 20, 21, 22)))

					Expect(iter.SeekGE(100 * telem.SecondTS)).To(BeFalse())
					Expect(iter.Valid()).To(BeFalse())
					Expect(iter.SeekLE(22*telem.SecondTS + 1)).To(BeTrue())
					Expect(iter.Prev(2 * telem.Second)).To(BeTrue())
					Expect(
						SeriesAt(iter.Value(), 0),
					).To(MatchWrittenSeries(telem.NewSeriesSecondsTSV(21, 22)))

					Expect(iter.SeekLE(0 * telem.SecondTS)).To(BeFalse())
					Expect(iter.Valid()).To(BeFalse())
					Expect(iter.SeekGE(13 * telem.SecondTS)).To(BeTrue())
					Expect(iter.Next(20 * telem.Second)).To(BeTrue())
					Expect(
						SeriesAt(iter.Value(), 0),
					).To(MatchWrittenSeries(telem.NewSeriesSecondsTSV(13, 14, 15, 16, 17, 18, 19, 20, 21, 22)))

					Expect(iter.Close()).To(Succeed())
				},
			)

			Specify("Aggregation", func(ctx SpecContext) {
				iter := MustSucceed(s.dist.Framer.OpenIterator(ctx, iterator.Config{
					Keys:   s.keys,
					Bounds: telem.TimeRangeMax,
					Reduction: telem.Reduction{Variant: telem.LimitReduction{
						Aggregation: telem.AggregationMinMax,
						PointLimit:  4,
					}},
				}))
				Expect(iter.SeekFirst()).To(BeTrue())
				Expect(iter.Next(telem.TimeSpanMax)).To(BeTrue())
				for _, series := range iter.Value().SeriesI() {
					Expect(series).To(MatchSeriesData(
						telem.NewSeriesSecondsTSV(10, 17, 18, 22),
					))
					Expect(series.AlignmentMultiple).To(Equal(uint32(4)))
				}
				Expect(iter.Value().Count()).To(Equal(len(s.keys)))
				Expect(iter.Close()).To(Succeed())
			})

			Specify("Auto chunk", func(ctx SpecContext) {
				iter := MustSucceed(s.dist.Framer.OpenIterator(ctx, iterator.Config{
					Keys:      s.keys,
					Bounds:    telem.TimeRangeMax,
					ChunkSize: 3,
				}))
				Expect(iter.SeekFirst()).To(BeTrue())
				Expect(iter.Next(iterator.AutoSpan)).To(BeTrue())
				Expect(
					SeriesAt(iter.Value(), 0),
				).To(MatchWrittenSeries(telem.NewSeriesSecondsTSV(10, 11, 12)))
				Expect(iter.Next(iterator.AutoSpan)).To(BeTrue())
				Expect(
					SeriesAt(iter.Value(), 0),
				).To(MatchWrittenSeries(telem.NewSeriesSecondsTSV(13, 14, 15)))
				Expect(iter.Next(iterator.AutoSpan)).To(BeTrue())
				Expect(
					SeriesAt(iter.Value(), 0),
				).To(MatchWrittenSeries(telem.NewSeriesSecondsTSV(16, 17, 18)))

				Expect(iter.Close()).To(Succeed())
			})

			Specify("Reverse Auto Chunk", func(ctx SpecContext) {
				iter := MustSucceed(s.dist.Framer.OpenIterator(ctx, iterator.Config{
					Keys:      s.keys,
					Bounds:    telem.TimeRangeMax,
					ChunkSize: 3,
				}))
				Expect(iter.SeekLast()).To(BeTrue())
				Expect(iter.Prev(iterator.AutoSpan)).To(BeTrue())
				Expect(
					SeriesAt(iter.Value(), 0),
				).To(MatchWrittenSeries(telem.NewSeriesSecondsTSV(20, 21, 22)))
				Expect(iter.Prev(iterator.AutoSpan)).To(BeTrue())
				Expect(
					SeriesAt(iter.Value(), 0),
				).To(MatchWrittenSeries(telem.NewSeriesSecondsTSV(17, 18, 19)))
				Expect(iter.Prev(iterator.AutoSpan)).To(BeTrue())
				Expect(
					SeriesAt(iter.Value(), 0),
				).To(MatchWrittenSeries(telem.NewSeriesSecondsTSV(14, 15, 16)))
				Expect(iter.Prev(iterator.AutoSpan)).To(BeTrue())
				Expect(
					SeriesAt(iter.Value(), 0),
				).To(MatchWrittenSeries(telem.NewSeriesSecondsTSV(11, 12, 13)))
				Expect(iter.Prev(iterator.AutoSpan)).To(BeTrue())
				Expect(
					SeriesAt(iter.Value(), 0),
				).To(MatchWrittenSeries(telem.NewSeriesSecondsTSV(10)))
				Expect(iter.Prev(iterator.AutoSpan)).To(BeFalse())
				Expect(iter.Close()).To(Succeed())
			})

			Specify("Downsample", func(ctx SpecContext) {
				iter := MustSucceed(s.dist.Framer.OpenIterator(ctx, iterator.Config{
					Keys:   s.keys,
					Bounds: telem.TimeRangeMax,
					Reduction: telem.Reduction{
						Variant: telem.StrideReduction{Factor: 3},
					},
				}))
				Expect(iter.SeekFirst()).To(BeTrue())
				Expect(iter.Next(20 * telem.Second)).To(BeTrue())
				Expect(
					SeriesAt(iter.Value(), 0),
				).To(MatchSeriesData(telem.NewSeriesSecondsTSV(10, 13, 16, 19, 22)))
				Expect(
					SeriesAt(iter.Value(), 0).AlignmentMultiple,
				).To(Equal(uint32(3)))
				Expect(iter.Close()).To(Succeed())
			})
		})
	})
})

var _ = Describe("Close", func() {
	It("Should reject every call after Close", func(ctx SpecContext) {
		s := DeferClose(openScenario(ctx))
		iter := MustSucceed(s.dist.Framer.OpenIterator(ctx, iterator.Config{
			Keys:   s.keys,
			Bounds: telem.TimeRangeMax,
		}))
		Expect(iter.Close()).To(Succeed())
		Expect(iter.SeekFirst()).To(BeFalse())
		Expect(iter.Next(iterator.AutoSpan)).To(BeFalse())
		Expect(iter.Valid()).To(BeFalse())
		Expect(iter.Error()).To(MatchError(iterator.ErrClosed))
		Expect(iter.Close()).To(Succeed())
	})
})

var _ = Describe("Context", func() {
	It("Should stop the iterator when the open context ends", func(ctx SpecContext) {
		s := DeferClose(openScenario(ctx))
		openCtx, cancel := context.WithCancel(ctx)
		iter := MustSucceed(s.dist.Framer.OpenIterator(openCtx, iterator.Config{
			Keys:   s.keys,
			Bounds: telem.TimeRangeMax,
		}))
		cancel()
		Eventually(iter.Error).Should(MatchError(context.Canceled))
		Expect(iter.SeekFirst()).To(BeFalse())
		Expect(iter.Close()).To(MatchError(context.Canceled))
		Expect(iter.Close()).To(Succeed())
	})
})

var _ = Describe("SeekKeyframe", func() {
	// record stores ten frames, one at each second from 1 to 10, with a keyframe at 1
	// and 6 seconds. It returns the key of the index and the key of the video.
	record := func(ctx context.Context, dist testutil.Node) (index, video channel.Key) {
		GinkgoHelper()
		channels := MustSucceed(dist.CreateChannels(ctx, []channel.Channel{
			{Name: "camera_time", IsIndex: true, DataType: telem.TimestampT},
		}))
		index = channels[0].Key()
		video = MustSucceed(dist.CreateChannels(ctx, []channel.Channel{
			{Name: "camera", LocalIndex: index.LocalKey(), DataType: telem.VideoT},
		}))[0].Key()
		keys := channel.Keys{index, video}
		w := MustSucceed(dist.Framer.OpenWriter(ctx, writer.Config{
			Keys:           keys,
			Start:          telem.SecondTS,
			Sync:           new(true),
			ControlSubject: testSubject,
		}))
		frames := make([][]byte, 10)
		for i := range frames {
			frames[i] = telem.EncodeVideoSample(telem.VideoSample{
				Codec:    telem.VideoCodecH264,
				Keyframe: i%5 == 0,
				Data:     []byte{byte(i)},
			})
		}
		series := telem.NewSeries(frames)
		series.DataType = telem.VideoT
		Expect(w.Write(frame.NewMulti(keys, []telem.Series{
			telem.NewSeriesSecondsTSV(1, 2, 3, 4, 5, 6, 7, 8, 9, 10), series,
		}))).To(BeTrue())
		MustCommit(w)
		Expect(w.Close()).To(Succeed())
		return index, video
	}

	It("Should read from the last keyframe at or before a time", func(
		ctx SpecContext,
	) {
		dist := testutil.NewNode(ctx)
		_, video := record(ctx, dist)
		iter := MustSucceed(dist.Framer.OpenIterator(ctx, iterator.Config{
			Keys: channel.Keys{video}, Bounds: telem.TimeRangeMax,
		}))
		Expect(iter.SeekKeyframe(9 * telem.SecondTS)).To(BeTrue())
		Expect(iter.Next(4 * telem.Second)).To(BeTrue())
		Expect(iter.Value().TimeOf(video).Series[0]).To(MatchWrittenSeries(
			telem.NewSeriesSecondsTSV(6, 7, 8, 9),
		))
		Expect(iter.SeekKeyframe(telem.SecondTS - 1)).To(BeFalse())
		Expect(iter.Close()).To(Succeed())
	})

	It("Should fail on a channel that is not video, until the next seek", func(
		ctx SpecContext,
	) {
		dist := testutil.NewNode(ctx)
		index, _ := record(ctx, dist)
		iter := MustSucceed(dist.Framer.OpenIterator(ctx, iterator.Config{
			Keys: channel.Keys{index}, Bounds: telem.TimeRangeMax,
		}))
		Expect(iter.SeekKeyframe(9 * telem.SecondTS)).To(BeFalse())
		Expect(iter.Error()).To(MatchError(validate.ErrValidation))
		Expect(iter.SeekFirst()).To(BeTrue())
		Expect(iter.Close()).To(Succeed())
	})
})

var _ = Describe("Read failure", func() {
	It("Should return the read error from Close", func(ctx SpecContext) {
		faulty := WrapFaultyFS(xfs.NewMem())
		kv := DeferClose(memkv.New())
		store := &storage.Layer{
			KV:   kv,
			Gorp: gorp.Wrap(kv),
			TS: DeferCloseContext(
				MustSucceed(cesium.Open(ctx, "", cesium.WithFS(faulty))),
			),
		}
		StartRun(store.Run)
		host := testutil.NewNode(ctx, distribution.LayerConfig{Storage: store})
		channels := MustSucceed(host.CreateChannels(ctx, []channel.Channel{{
			Name:     "failure",
			IsIndex:  true,
			DataType: telem.TimestampT,
		}}))
		keys := channel.KeysFromChannels(channels)
		w := MustSucceed(host.Framer.OpenWriter(ctx, writer.Config{
			Keys:           keys,
			Start:          10 * telem.SecondTS,
			Sync:           new(true),
			ControlSubject: testSubject,
		}))
		series := make([]telem.Series, len(keys))
		for i := range keys {
			series[i] = telem.NewSeriesSecondsTSV(10, 11, 12)
		}
		Expect(w.Write(frame.NewMulti(keys, series))).To(BeTrue())
		MustCommit(w)
		Expect(w.Close()).To(Succeed())

		iter := MustSucceed(host.Framer.OpenIterator(ctx, iterator.Config{
			Keys:   keys,
			Bounds: telem.TimeRangeMax,
		}))
		Expect(iter.SeekFirst()).To(BeTrue())
		faulty.SetOptions(WithFailReadAt())
		for iter.Next(iterator.AutoSpan) {
		}
		Expect(iter.Close()).To(MatchError(ContainSubstring(ErrFault.Error())))
		Expect(iter.Close()).To(Succeed())
	})
})

var _ = Describe("Time", func() {
	var (
		dist        testutil.Node
		index, data channel.Channel
	)
	BeforeEach(func(ctx SpecContext) {
		dist = testutil.NewNode(ctx)
		index = MustSucceed(dist.CreateChannels(ctx, []channel.Channel{{
			Name:     "clock",
			IsIndex:  true,
			DataType: telem.TimestampT,
		}}))[0]
		data = MustSucceed(dist.CreateChannels(ctx, []channel.Channel{{
			Name:       "clocked",
			DataType:   telem.Float32T,
			LocalIndex: index.LocalKey,
		}}))[0]
		keys := channel.Keys{index.Key(), data.Key()}
		w := MustSucceed(dist.Framer.OpenWriter(ctx, writer.Config{
			Keys:           keys,
			Start:          10 * telem.SecondTS,
			Sync:           new(true),
			ControlSubject: testSubject,
		}))
		Expect(w.Write(frame.NewMulti(keys, []telem.Series{
			telem.NewSeriesSecondsTSV(10, 11, 12),
			telem.NewSeriesV[float32](1, 2, 3),
		}))).To(BeTrue())
		MustCommit(w)
		Expect(w.Close()).To(Succeed())
	})
	// read returns the frame of the first auto span of a read of cfg.
	read := func(ctx SpecContext, cfg iterator.Config) frame.Frame {
		GinkgoHelper()
		cfg.Bounds = telem.TimeRangeMax
		iter := MustSucceed(dist.Framer.OpenIterator(ctx, cfg))
		Expect(iter.SeekFirst()).To(BeTrue())
		Expect(iter.Next(iterator.AutoSpan)).To(BeTrue())
		fr := iter.Value()
		Expect(iter.Close()).To(Succeed())
		return fr
	}

	It("Should send the stamps of a data channel's index with its series", func(
		ctx SpecContext,
	) {
		fr := read(ctx, iterator.Config{Keys: channel.Keys{data.Key()}})
		values := fr.Get(data.Key()).Series
		Expect(values).To(HaveLen(1))
		stamps := fr.Get(index.Key()).Series
		Expect(stamps).To(HaveLen(1))
		Expect(stamps[0].AlignmentBounds()).To(Equal(values[0].AlignmentBounds()))
		Expect(stamps[0]).To(MatchSeriesData(telem.NewSeriesSecondsTSV(10, 11, 12)))
	})

	It("Should send no time for an untimed key", func(ctx SpecContext) {
		fr := read(ctx, iterator.Config{
			Keys:        channel.Keys{data.Key()},
			UntimedKeys: channel.Keys{data.Key()},
		})
		Expect(fr.KeysSlice()).To(Equal([]channel.Key{data.Key()}))
	})

	It("Should send an index read alone with no other time", func(ctx SpecContext) {
		fr := read(ctx, iterator.Config{Keys: channel.Keys{index.Key()}})
		Expect(fr.KeysSlice()).To(Equal([]channel.Key{index.Key()}))
		Expect(fr.Get(index.Key()).Series).To(HaveLen(1))
	})

	It("Should send the stamps of a requested index once beside a data channel", func(
		ctx SpecContext,
	) {
		fr := read(ctx, iterator.Config{Keys: channel.Keys{data.Key(), index.Key()}})
		Expect(fr.Get(data.Key()).Series).To(HaveLen(1))
		Expect(fr.Get(index.Key()).Series).To(HaveLen(1))
	})

	It("Should time a key beside an untimed key of the same index", func(
		ctx SpecContext,
	) {
		other := MustSucceed(dist.CreateChannels(ctx, []channel.Channel{{
			Name:       "clocked_other",
			DataType:   telem.Float32T,
			LocalIndex: index.LocalKey,
		}}))[0]
		w := MustSucceed(dist.Framer.OpenWriter(ctx, writer.Config{
			Keys:           channel.Keys{other.Key()},
			Start:          10 * telem.SecondTS,
			Sync:           new(true),
			ControlSubject: testSubject,
		}))
		Expect(w.Write(frame.NewUnary(
			other.Key(),
			telem.NewSeriesV[float32](4, 5, 6),
		))).To(BeTrue())
		MustCommit(w)
		Expect(w.Close()).To(Succeed())
		fr := read(ctx, iterator.Config{
			Keys:        channel.Keys{data.Key(), other.Key()},
			UntimedKeys: channel.Keys{data.Key()},
		})
		Expect(fr.Get(index.Key()).Series).To(HaveLen(1))
		Expect(fr.Get(index.Key()).Series[0]).To(
			MatchSeriesData(telem.NewSeriesSecondsTSV(10, 11, 12)),
		)
	})

	It("Should send a requested index at the alignments of each series that it times "+
		"in a read of a fixed span", func(ctx SpecContext) {
		iter := MustSucceed(dist.Framer.OpenIterator(ctx, iterator.Config{
			Keys:   channel.Keys{index.Key(), data.Key()},
			Bounds: telem.TimeRangeMax,
		}))
		Expect(iter.SeekFirst()).To(BeTrue())
		var timed int
		for iter.Next(2 * telem.Second) {
			fr := iter.Value()
			for _, s := range fr.Get(data.Key()).Series {
				Expect(fr.Get(index.Key()).Series).To(ContainElement(WithTransform(
					telem.Series.AlignmentBounds,
					Equal(s.AlignmentBounds()),
				)))
				timed++
			}
		}
		Expect(iter.Close()).To(Succeed())
		Expect(timed).To(Equal(2))
	})

	It("Should send each sample of a requested index once beside a key it times", func(
		ctx SpecContext,
	) {
		w := MustSucceed(dist.Framer.OpenWriter(ctx, writer.Config{
			Keys:           channel.Keys{index.Key()},
			Start:          5 * telem.SecondTS,
			Sync:           new(true),
			ControlSubject: testSubject,
		}))
		Expect(w.Write(frame.NewUnary(
			index.Key(),
			telem.NewSeriesSecondsTSV(5, 6, 7),
		))).To(BeTrue())
		MustCommit(w)
		Expect(w.Close()).To(Succeed())
		iter := MustSucceed(dist.Framer.OpenIterator(ctx, iterator.Config{
			Keys:      channel.Keys{index.Key(), data.Key()},
			Bounds:    telem.TimeRangeMax,
			ChunkSize: 3,
		}))
		var fr frame.Frame
		Expect(iter.SeekFirst()).To(BeTrue())
		for iter.Next(iterator.AutoSpan) {
			fr = fr.Extend(iter.Value())
		}
		Expect(iter.Close()).To(Succeed())
		Expect(fr.Get(index.Key()).Data()).To(Equal(
			telem.NewSeriesSecondsTSV(5, 6, 7, 10, 11, 12).Data,
		))
		Expect(fr.Get(data.Key()).Data()).To(Equal(
			telem.NewSeriesV[float32](1, 2, 3).Data,
		))
	})
})

type scenario struct {
	dist     testutil.Node
	close    io.Closer
	keys     channel.Keys
	channels []channel.Channel
}

func (s scenario) Close() error { return s.close.Close() }

func newChannelSet() []channel.Channel {
	return []channel.Channel{
		{
			Name:     "test1",
			IsIndex:  true,
			DataType: telem.TimestampT,
		},
	}
}

func openScenario(ctx context.Context) scenario {
	GinkgoHelper()
	channels := newChannelSet()
	dist := testutil.OpenNode(GinkgoT().Context())
	channels = MustSucceed(dist.CreateChannels(ctx, channels))
	keys := channel.KeysFromChannels(channels)
	return scenario{
		keys:     keys,
		dist:     dist,
		close:    dist,
		channels: channels,
	}
}
