// Copyright 2027 Synnax Labs, Inc.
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
	"fmt"
	"io"
	"slices"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/iterator"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/storage"
	"github.com/synnaxlabs/x/address"
	"github.com/synnaxlabs/x/confluence"
	"github.com/synnaxlabs/x/confluence/plumber"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/signal"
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
				w := MustSucceed(s.dist.Framer.OpenWriter(ctx, writer.Config{
					Keys:           s.keys,
					Start:          10 * telem.SecondTS,
					Sync:           new(true),
					ControlSubject: testSubject,
				}))
				writeBatch := func(seconds ...int64) {
					GinkgoHelper()
					Expect(w.Write(frame.NewMulti(
						channel.Keys{w.Clocks()[s.keys[0]], s.keys[0]},
						[]telem.Series{
							secondStamps(seconds...),
							telem.NewSeries(seconds),
						},
					))).To(BeTrue())
				}
				writeBatch(10, 11, 12)
				writeBatch(13, 14, 15, 16, 17)
				writeBatch(18, 19, 20, 21, 22)
				Expect(MustCommit(w)).To(BeNumerically("==", telem.SecondTS*22+1))
				Expect(w.Close()).To(Succeed())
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
					expectSeconds(iter.Value(), s.keys[0], 10, 11, 12, 13)
					Expect(iter.SeekLast()).To(BeTrue())
					Expect(iter.Prev(6 * telem.Second)).To(BeTrue())
					expectSeconds(iter.Value(), s.keys[0], 17, 18, 19, 20, 21, 22)

					Expect(iter.SeekGE(100 * telem.SecondTS)).To(BeFalse())
					Expect(iter.Valid()).To(BeFalse())
					Expect(iter.SeekLE(22*telem.SecondTS + 1)).To(BeTrue())
					Expect(iter.Prev(2 * telem.Second)).To(BeTrue())
					expectSeconds(iter.Value(), s.keys[0], 21, 22)

					Expect(iter.SeekLE(0 * telem.SecondTS)).To(BeFalse())
					Expect(iter.Valid()).To(BeFalse())
					Expect(iter.SeekGE(13 * telem.SecondTS)).To(BeTrue())
					Expect(iter.Next(20 * telem.Second)).To(BeTrue())
					expectSeconds(
						iter.Value(),
						s.keys[0],
						13,
						14,
						15,
						16,
						17,
						18,
						19,
						20,
						21,
						22,
					)

					Expect(iter.Close()).To(Succeed())
				},
			)

			DescribeTable("Should hold no data after a seek", func(
				ctx SpecContext, seek func(*iterator.Iterator) bool,
			) {
				iter := MustSucceed(s.dist.Framer.OpenIterator(ctx, iterator.Config{
					Keys:   s.keys,
					Bounds: telem.TimeRangeMax,
				}))
				Expect(iter.SeekFirst()).To(BeTrue())
				Expect(iter.Next(4 * telem.Second)).To(BeTrue())
				Expect(iter.Value().Count()).To(Equal(2))
				Expect(seek(iter)).To(BeTrue())
				Expect(iter.Value().Count()).To(BeZero())
				Expect(iter.Close()).To(Succeed())
			},
				Entry("to the start", (*iterator.Iterator).SeekFirst),
				Entry("to the end", (*iterator.Iterator).SeekLast),
				Entry("forward to a stamp", func(i *iterator.Iterator) bool {
					return i.SeekGE(13 * telem.SecondTS)
				}),
				Entry("back to a stamp", func(i *iterator.Iterator) bool {
					return i.SeekLE(13 * telem.SecondTS)
				}),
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
				expectSeconds(iter.Value(), s.keys[0], 10, 17, 18, 22)
				for series := range iter.Value().Series() {
					Expect(series.AlignmentMultiple).To(Equal(uint32(4)))
				}
				Expect(iter.Value().Count()).To(Equal(2))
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
				expectSeconds(iter.Value(), s.keys[0], 10, 11, 12)
				Expect(iter.Next(iterator.AutoSpan)).To(BeTrue())
				expectSeconds(iter.Value(), s.keys[0], 13, 14, 15)
				Expect(iter.Next(iterator.AutoSpan)).To(BeTrue())
				expectSeconds(iter.Value(), s.keys[0], 16, 17, 18)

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
				expectSeconds(iter.Value(), s.keys[0], 20, 21, 22)
				Expect(iter.Prev(iterator.AutoSpan)).To(BeTrue())
				expectSeconds(iter.Value(), s.keys[0], 17, 18, 19)
				Expect(iter.Prev(iterator.AutoSpan)).To(BeTrue())
				expectSeconds(iter.Value(), s.keys[0], 14, 15, 16)
				Expect(iter.Prev(iterator.AutoSpan)).To(BeTrue())
				expectSeconds(iter.Value(), s.keys[0], 11, 12, 13)
				Expect(iter.Prev(iterator.AutoSpan)).To(BeTrue())
				expectSeconds(iter.Value(), s.keys[0], 10)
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
				expectSeconds(iter.Value(), s.keys[0], 10, 13, 16, 19, 22)
				Expect(
					iter.Value().Get(s.keys[0]).Series[0].AlignmentMultiple,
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

var _ = Describe("ClockGroups", func() {
	var (
		dist    testutil.Node
		a, b, c channel.Key
	)
	BeforeEach(func(ctx SpecContext) {
		dist = testutil.NewNode(ctx)
		chs := MustSucceed(dist.CreateChannels(ctx, []channel.Channel{
			{Name: "grouped_a", DataType: telem.Float32T},
			{Name: "grouped_b", DataType: telem.Float32T},
			{Name: "grouped_c", DataType: telem.Float32T},
		}))
		a, b, c = chs[0].Key(), chs[1].Key(), chs[2].Key()
	})
	// open opens a writer of keys at start, and writes one sample to each.
	open := func(
		ctx SpecContext,
		start telem.TimeStamp,
		keys ...channel.Key,
	) *writer.Writer {
		GinkgoHelper()
		w := MustSucceed(dist.Framer.OpenWriter(ctx, writer.Config{
			Keys:  keys,
			Start: start,
			Sync:  new(true),
			ControlSubject: control.Subject{
				Key:  keys[0].String(),
				Name: keys[0].String(),
			},
		}))
		fr := frame.NewUnary(w.Clocks()[keys[0]], telem.NewSeriesV(start))
		for _, key := range keys {
			fr = fr.Append(key, telem.NewSeriesV[float32](1))
		}
		Expect(w.Write(fr)).To(BeTrue())
		return w
	}

	It("Should put the keys that one writer timed together in one group", func(
		ctx SpecContext,
	) {
		w1 := open(ctx, 10*telem.SecondTS, a, c)
		w2 := open(ctx, 10*telem.SecondTS, b)
		Expect(w1.Close()).To(Succeed())
		Expect(w2.Close()).To(Succeed())
		Expect(dist.Framer.ClockGroups(ctx, channel.Keys{b, c, a}, telem.TimeRange{})).
			To(Equal([]channel.Keys{{b}, {c, a}}))
	})

	It("Should group by the samples in the time range alone", func(ctx SpecContext) {
		Expect(open(ctx, 10*telem.SecondTS, a, b).Close()).To(Succeed())
		w1, w2 := open(ctx, 20*telem.SecondTS, a), open(ctx, 20*telem.SecondTS, b)
		Expect(w1.Close()).To(Succeed())
		Expect(w2.Close()).To(Succeed())
		keys := channel.Keys{a, b}
		Expect(dist.Framer.ClockGroups(ctx, keys, telem.NewRangeSeconds(10, 11))).
			To(Equal([]channel.Keys{keys}))
		Expect(dist.Framer.ClockGroups(ctx, keys, telem.NewRangeSeconds(20, 21))).
			To(Equal([]channel.Keys{{a}, {b}}))
	})

	It("Should group by the newest sample of each key, with the keys that have none "+
		"last", func(ctx SpecContext) {
		Expect(open(ctx, 10*telem.SecondTS, a, b).Close()).To(Succeed())
		keys := channel.Keys{c, b, a}
		Expect(dist.Framer.LatestClockGroups(ctx, keys)).
			To(Equal([]channel.Keys{{b, a}, {c}}))
		w1, w2 := open(ctx, 20*telem.SecondTS, a), open(ctx, 20*telem.SecondTS, b)
		Expect(w1.Close()).To(Succeed())
		Expect(w2.Close()).To(Succeed())
		Expect(dist.Framer.LatestClockGroups(ctx, keys)).
			To(Equal([]channel.Keys{{b}, {a}, {c}}))
	})

	It("Should return the error of storage for the newest samples", func(
		ctx SpecContext,
	) {
		ended, cancel := context.WithCancel(ctx)
		cancel()
		Expect(dist.Framer.LatestClockGroups(ended, channel.Keys{a})).Error().
			To(MatchError(context.Canceled))
	})

	It("Should return the error of storage", func(ctx SpecContext) {
		tr := telem.TimeRange{Start: 2 * telem.SecondTS, End: telem.SecondTS}
		Expect(dist.Framer.ClockGroups(ctx, channel.Keys{a}, tr)).Error().
			To(MatchError(validate.ErrValidation))
	})
})

var _ = Describe("Read failure", func() {
	var (
		faulty *FaultyFS
		host   testutil.Node
		keys   channel.Keys
	)
	BeforeEach(func(ctx SpecContext) {
		faulty = WrapFaultyFS(xfs.NewMem())
		kv := DeferClose(memkv.New())
		store := &storage.Layer{
			KV:   kv,
			Gorp: gorp.Wrap(kv),
			TS: DeferCloseContext(
				MustSucceed(cesium.Open(
					ctx,
					"",
					cesium.WithFS(faulty),
					cesium.WithClockKeys(newClockKeys),
				)),
			),
		}
		store.TS.SetRecordedClocks(nil)
		StartRun(store.Run)
		host = testutil.NewNode(ctx, distribution.LayerConfig{Storage: store})
		channels := MustSucceed(host.CreateChannels(ctx, []channel.Channel{{
			Name:     "failure",
			DataType: telem.Int64T,
		}}))
		keys = testutil.ChannelKeys(channels)
		writeClocked(
			ctx,
			host,
			keys,
			telem.NewSeriesSecondsTSV(10, 11, 12),
			telem.NewSeriesV[int64](10, 11, 12),
		)
	})

	It("Should return the read error from Close", func(ctx SpecContext) {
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

	Describe("Panic", func() {
		cfg := func() iterator.Config {
			return iterator.Config{Keys: keys, Bounds: telem.TimeRangeMax, ChunkSize: 1}
		}
		// expectWhole reads every sample, and expects count of them.
		expectWhole := func(ctx context.Context, count int64) {
			GinkgoHelper()
			iter := MustSucceed(host.Framer.OpenIterator(ctx, cfg()))
			Expect(iter.SeekFirst()).To(BeTrue())
			Expect(iter.Next(telem.TimeSpanMax)).To(BeTrue())
			Expect(iter.Value().Get(keys[0]).Len()).To(Equal(count))
			Expect(iter.Close()).To(Succeed())
		}
		DescribeTable("Should leave no file open, and read and write on", func(
			ctx SpecContext, read func(context.Context),
		) {
			expectWhole(ctx, 3)
			open := faulty.OpenFiles()
			read(ctx)
			expectWhole(ctx, 3)
			Expect(faulty.OpenFiles()).To(Equal(open))
			writeClocked(
				ctx,
				host,
				keys,
				telem.NewSeriesSecondsTSV(20),
				telem.NewSeriesV[int64](20),
			)
			expectWhole(ctx, 4)
		},
			Entry("when storage panics", func(ctx context.Context) {
				iter := MustSucceed(host.Framer.OpenIterator(ctx, cfg()))
				Expect(iter.SeekFirst()).To(BeTrue())
				faulty.SetOptions(WithFailWhere(FaultOpReadAt, func(string) bool {
					panic("the disk broke")
				}))
				Expect(iter.Next(telem.TimeSpanMax)).To(BeFalse())
				faulty.SetOptions()
				broke := MatchError(ContainSubstring("the disk broke"))
				Expect(iter.Error()).To(broke)
				Expect(iter.Close()).To(broke)
			}),
			Entry("when emit panics between two chunks", func(ctx context.Context) {
				stream := MustSucceed(host.Framer.NewStreamIterator(ctx, cfg()))
				sCtx, cancel := signal.WithCancel(ctx)
				req := confluence.NewStream[iterator.Request]()
				res := confluence.NewStream[iterator.Response]()
				stream.InFrom(req)
				stream.OutTo(res)
				stream.Flow(sCtx, confluence.CloseOutputInletsOnExit())
				p := &iterator.Pipeline{
					Requests:  req,
					Responses: res,
					Shutdown:  cancel,
					WaitGroup: sCtx,
				}
				Expect(p.Exec(
					iterator.Request{Command: iterator.CommandSeekFirst}, discard,
				).Ack).To(BeTrue())
				Expect(func() {
					p.Exec(iterator.Request{
						Command: iterator.CommandNext, Span: telem.TimeSpanMax,
					}, func(iterator.Response) error { panic("emit broke") })
				}).To(PanicWith("emit broke"))
				Expect(p.Close()).To(Succeed())
			}),
		)

		It("Should close the storage iterator, whose errors follow the panic", func(
			ctx SpecContext,
		) {
			second := testutil.ChannelKeys(MustSucceed(host.CreateChannels(
				ctx,
				[]channel.Channel{{Name: "failure_second", DataType: telem.Int64T}},
			)))
			writeClocked(
				ctx,
				host,
				second,
				telem.NewSeriesSecondsTSV(10, 11, 12),
				telem.NewSeriesV[int64](10, 11, 12),
			)
			iter := MustSucceed(host.Framer.OpenIterator(ctx, iterator.Config{
				Keys:   append(slices.Clone(keys), second...),
				Bounds: telem.TimeRangeMax,
			}))
			Expect(iter.SeekFirst()).To(BeTrue())
			// The read of the first channel fails, and that of the second panics.
			var first string
			faulty.SetOptions(WithFailWhere(FaultOpReadAt, func(name string) bool {
				if first == "" {
					first = name
				}
				if name != first {
					panic("the disk broke")
				}
				return true
			}))
			Expect(iter.Next(iterator.AutoSpan)).To(BeFalse())
			err := iter.Close()
			Expect(err).To(MatchError(ContainSubstring("the disk broke")))
			// Combine keeps a second error as a detail.
			Expect(fmt.Sprintf("%+v", err)).To(ContainSubstring(ErrFault.Error()))
		})
	})
})

var _ = Describe("Time", func() {
	var (
		dist        testutil.Node
		data, other channel.Key
		clock       channel.Key
	)
	BeforeEach(func(ctx SpecContext) {
		dist = testutil.NewNode(ctx)
		chs := MustSucceed(dist.CreateChannels(ctx, []channel.Channel{
			{Name: "clocked", DataType: telem.Float32T},
			{Name: "clocked_other", DataType: telem.Float32T},
		}))
		data, other = chs[0].Key(), chs[1].Key()
		clock = writeClocked(
			ctx,
			dist,
			channel.Keys{data, other},
			telem.NewSeriesSecondsTSV(10, 11, 12),
			telem.NewSeriesV[float32](1, 2, 3),
			telem.NewSeriesV[float32](4, 5, 6),
		)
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

	It("Should send the stamps of a channel's clock with its series", func(
		ctx SpecContext,
	) {
		fr := read(ctx, iterator.Config{Keys: channel.Keys{data}})
		values := fr.Get(data).Series
		Expect(values).To(HaveLen(1))
		Expect(values[0]).To(MatchSeriesData(telem.NewSeriesV[float32](1, 2, 3)))
		Expect(values[0].Clock).To(Equal(uint32(clock)))
		stamps := fr.Get(clock).Series
		Expect(stamps).To(HaveLen(1))
		Expect(stamps[0].AlignmentBounds()).To(Equal(values[0].AlignmentBounds()))
		Expect(stamps[0]).To(MatchSeriesData(telem.NewSeriesSecondsTSV(10, 11, 12)))
	})

	It("Should send no time for an untimed key", func(ctx SpecContext) {
		fr := read(ctx, iterator.Config{
			Keys:        channel.Keys{data},
			UntimedKeys: channel.Keys{data},
		})
		Expect(fr.KeysSlice()).To(Equal([]channel.Key{data}))
	})

	It("Should send the stamps of a clock once beside two channels that it times", func(
		ctx SpecContext,
	) {
		fr := read(ctx, iterator.Config{Keys: channel.Keys{data, other}})
		Expect(fr.Get(data).Series).To(HaveLen(1))
		Expect(fr.Get(other).Series).To(HaveLen(1))
		Expect(fr.Get(clock).Series).To(HaveLen(1))
	})

	It("Should time a key beside an untimed key of the same clock", func(
		ctx SpecContext,
	) {
		fr := read(ctx, iterator.Config{
			Keys:        channel.Keys{data, other},
			UntimedKeys: channel.Keys{data},
		})
		Expect(fr.Get(clock).Series).To(HaveLen(1))
		Expect(fr.Get(clock).Series[0]).To(
			MatchSeriesData(telem.NewSeriesSecondsTSV(10, 11, 12)),
		)
	})

	It("Should send the stamps of each series in a read of a fixed span", func(
		ctx SpecContext,
	) {
		iter := MustSucceed(dist.Framer.OpenIterator(ctx, iterator.Config{
			Keys:   channel.Keys{data},
			Bounds: telem.TimeRangeMax,
		}))
		Expect(iter.SeekFirst()).To(BeTrue())
		var stamps []telem.Series
		for iter.Next(2 * telem.Second) {
			for _, s := range iter.Value().Get(data).Series {
				stamps = append(stamps, timeOf(iter.Value(), s))
			}
		}
		Expect(iter.Close()).To(Succeed())
		Expect(stamps).To(HaveExactElements(
			MatchSeriesData(telem.NewSeriesSecondsTSV(10, 11)),
			MatchSeriesData(telem.NewSeriesSecondsTSV(12)),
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
			DataType: telem.Int64T,
		},
	}
}

func openScenario(ctx context.Context) scenario {
	GinkgoHelper()
	channels := newChannelSet()
	dist := testutil.OpenNode(GinkgoT().Context())
	channels = MustSucceed(dist.CreateChannels(ctx, channels))
	keys := testutil.ChannelKeys(channels)
	return scenario{
		keys:     keys,
		dist:     dist,
		close:    dist,
		channels: channels,
	}
}

// endlessReader answers a request with data until its context ends.
type endlessReader struct {
	confluence.AbstractUnarySink[iterator.Request]
	confluence.AbstractUnarySource[iterator.Response]
}

func (r *endlessReader) Flow(sCtx signal.Context, opts ...confluence.Option) {
	o := confluence.NewOptions(opts)
	o.AttachClosables(r.Out)
	send := func(ctx context.Context, _ iterator.Request) error {
		for {
			if err := signal.SendUnderContext(
				ctx,
				r.Out.Inlet(),
				iterator.Response{Variant: iterator.ResponseVariantData},
			); err != nil {
				return err
			}
		}
	}
	signal.GoRange(sCtx, r.In.Outlet(), send, o.Signal...)
}

var _ = Describe("NewService", func() {
	It("Should refuse a config with no channel resolver", func(ctx SpecContext) {
		Expect(iterator.NewService(iterator.ServiceConfig{
			TS: testutil.NewNode(ctx).Storage.TS,
		})).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("resolver: must be non-nil")),
		))
	})
})

var _ = Describe("New", func() {
	// open returns an Iterator over a stream that answers each request with f.
	open := func(
		ctx context.Context,
		f func() iterator.Response,
	) *iterator.Iterator {
		stream := &confluence.LinearTransform[iterator.Request, iterator.Response]{}
		stream.Transform = func(
			context.Context,
			iterator.Request,
		) (iterator.Response, bool, error) {
			return f(), true, nil
		}
		return iterator.New(ctx, stream, alamos.Instrumentation{})
	}

	It("Should run commands on the stream until Close", func(ctx SpecContext) {
		iter := open(ctx, func() iterator.Response {
			return iterator.Response{Variant: iterator.ResponseVariantAck, Ack: true}
		})
		Expect(iter.Next(iterator.AutoSpan)).To(BeTrue())
		Expect(iter.Error()).To(Succeed())
		Expect(iter.Close()).To(Succeed())
		Expect(iter.Next(iterator.AutoSpan)).To(BeFalse())
		Expect(iter.Error()).To(MatchError(iterator.ErrClosed))
	})

	It("Should stop each part of a stream when one fails", func(ctx SpecContext) {
		errPart := errors.New("the part broke")
		failing := &confluence.LinearTransform[iterator.Response, iterator.Response]{}
		failing.Transform = func(
			context.Context,
			iterator.Response,
		) (iterator.Response, bool, error) {
			return iterator.Response{}, false, errPart
		}
		p := plumber.New()
		p.SetSegment("reader", &endlessReader{})
		p.SetSegment("failing", failing)
		p.MustConnect[iterator.Response]("reader", "failing", 1)
		iter := iterator.New(ctx, &plumber.Segment[iterator.Request, iterator.Response]{
			Pipeline:         p,
			RouteInletsTo:    []address.Address{"reader"},
			RouteOutletsFrom: []address.Address{"failing"},
		}, alamos.Instrumentation{})
		expectReturns(func() {
			Expect(iter.Next(iterator.AutoSpan)).To(BeFalse())
			Expect(iter.Error()).To(MatchError(errPart))
			Expect(iter.Close()).To(MatchError(errPart))
		})
	})

	It("Should turn a panic of the stream into its error", func(ctx SpecContext) {
		iter := open(ctx, func() iterator.Response { panic("the read broke") })
		Expect(iter.Next(iterator.AutoSpan)).To(BeFalse())
		Expect(iter.Error()).To(MatchError(ContainSubstring("the read broke")))
		Expect(iter.Close()).To(MatchError(ContainSubstring("the read broke")))
	})
})
