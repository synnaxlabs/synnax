// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// cspell:ignore mertz

package iterator_test

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync/atomic"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution"
	distchannel "github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	calctestutil "github.com/synnaxlabs/synnax/pkg/service/calculation/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/framer/iterator"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/storage"
	"github.com/synnaxlabs/x/confluence"
	confluencetestutil "github.com/synnaxlabs/x/confluence/testutil"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/kv"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	"github.com/synnaxlabs/x/validate"
)

// openServices opens the iterator service and the services it depends on over node.
func openServices(
	ctx context.Context, node testutil.Node,
) (*iterator.Service, *channel.Service, *calculation.Service) {
	GinkgoHelper()
	MustOpen(label.OpenService(ctx, label.ServiceConfig{
		DB: node.DB,
	}))
	statusSvc := MustOpen(status.OpenService(ctx, status.ServiceConfig{
		DB: node.DB,
	}))
	groupSvc := channeltestutil.OpenGroups(ctx, node.DB)
	channelSvc := channeltestutil.OpenService(ctx, node, statusSvc, groupSvc)
	calcSvc := MustOpen(calculation.OpenService(ctx, calculation.ServiceConfig{
		DB:      node.DB,
		Channel: channelSvc,
	}))
	iteratorSvc := MustSucceed(iterator.NewService(iterator.ServiceConfig{
		DB:          node.DB,
		Framer:      node.Framer,
		Channel:     channelSvc,
		Calculation: calcSvc,
	}))
	return iteratorSvc, channelSvc, calcSvc
}

// stampsOf returns the series of fr under the clock of key: the time of each sample of
// key.
func stampsOf(fr frame.Frame, key channel.Key) telem.MultiSeries {
	GinkgoHelper()
	series := fr.Get(key).Series
	Expect(series).ToNot(BeEmpty())
	clock := channel.Key(series[0].Clock)
	Expect(clock).ToNot(BeZero())
	return fr.Get(clock)
}

// timeOf returns the series of out under the clock of key.
func timeOf(out map[channel.Key][]telem.Series, key channel.Key) []telem.Series {
	GinkgoHelper()
	Expect(out[key]).ToNot(BeEmpty())
	clock := channel.Key(out[key][0].Clock)
	Expect(clock).ToNot(BeZero())
	return out[clock]
}

// merged concatenates every series into one.
func merged(series []telem.Series) telem.Series {
	var dt telem.DataType
	if len(series) > 0 {
		dt = series[0].DataType
	}
	return telem.Series{DataType: dt, Data: DataOf(telem.MultiSeries{Series: series})}
}

// firstClock is the first key that newClockKeys gives, which no channel of a spec has.
var firstClock = distchannel.NewKey(7, 9)

// newClockKeys returns a source of clock keys for a storage layer that a spec opens.
func newClockKeys() func(context.Context, int) ([]cesium.ChannelKey, error) {
	var picked atomic.Uint32
	return func(_ context.Context, n int) ([]cesium.ChannelKey, error) {
		keys := make([]cesium.ChannelKey, n)
		for i := range keys {
			keys[i] = uint32(firstClock) + picked.Add(1) - 1
		}
		return keys, nil
	}
}

// writeWith writes one frame through a writer of cfg that starts at the first of
// stamps: samples holds a series for each of cfg.Keys. It returns the clock that
// storage picks for them.
func writeWith(
	ctx context.Context,
	node testutil.Node,
	cfg framer.WriterConfig,
	stamps telem.Series,
	samples ...telem.Series,
) channel.Key {
	GinkgoHelper()
	cfg.Start = stamps.ValueAt[telem.TimeStamp](0)
	cfg.ControlSubject = testSubject
	w := MustSucceed(node.Framer.OpenWriter(ctx, cfg))
	clock := w.Clocks()[cfg.Keys[0]]
	Expect(w.Write(frame.NewMulti(
		append(channel.Keys{clock}, cfg.Keys...),
		append([]telem.Series{stamps}, samples...),
	))).To(BeTrue())
	Expect(w.Close()).To(Succeed())
	return clock
}

// writeSamples writes samples, a series for each of keys, at stamps in one session. It
// returns the clock that storage picks for them.
func writeSamples(
	ctx context.Context,
	node testutil.Node,
	keys channel.Keys,
	stamps telem.Series,
	samples ...telem.Series,
) channel.Key {
	GinkgoHelper()
	return writeWith(ctx, node, framer.WriterConfig{Keys: keys}, stamps, samples...)
}

// writeTimedBy writes samples to key at stamps, the times of samples of source.
func writeTimedBy(
	ctx context.Context,
	node testutil.Node,
	source, key channel.Key,
	stamps, samples telem.Series,
) {
	GinkgoHelper()
	w := MustSucceed(node.Framer.OpenWriter(ctx, framer.WriterConfig{
		Start:          stamps.ValueAt[telem.TimeStamp](0),
		Keys:           channel.Keys{key},
		TimeOf:         source,
		ControlSubject: testSubject,
	}))
	Expect(w.Write(frame.NewMulti(
		channel.Keys{w.Clocks()[key], key},
		[]telem.Series{stamps, samples},
	))).To(BeTrue())
	Expect(w.Close()).To(Succeed())
}

// storeOnIndex stores a frame that holds a series for each of chs on the clock of
// index, as v0.62 stored the samples of a channel with an index. A frame with no series
// for index takes the stored stamps of index from start on.
func storeOnIndex(
	ctx context.Context,
	node testutil.Node,
	index channel.Channel,
	start telem.TimeStamp,
	chs []channel.Channel,
	samples ...telem.Series,
) {
	GinkgoHelper()
	keys := make([]cesium.ChannelKey, len(chs))
	types := map[cesium.ChannelKey]telem.DataType{
		uint32(index.Key()): telem.TimestampT,
	}
	for i, ch := range chs {
		keys[i] = uint32(ch.Key())
		types[keys[i]] = ch.DataType
	}
	w := MustSucceed(node.Storage.TS.OpenWriter(ctx, cesium.WriterConfig{
		Channels: keys,
		Clock:    uint32(index.Key()),
		Start:    start,
		Types:    types,
	}))
	MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, samples), nil))
	MustSucceed2(w.Commit(ctx, nil))
	Expect(w.Close(ctx)).To(Succeed())
}

// createIndexedPair creates an index channel name_time and a float32 channel name on
// it, as a v0.62 store holds them.
func createIndexedPair(
	ctx context.Context,
	node testutil.Node,
	svc *channel.Service,
	name string,
) (index, data channel.Channel) {
	GinkgoHelper()
	index = channel.Channel{
		Handle: name + "_time", DataType: telem.TimestampT,
	}
	channeltestutil.Create(ctx, node.DB, svc, &index)
	data = channel.Channel{
		Handle: name, DataType: telem.Float32T,
	}
	channeltestutil.Create(ctx, node.DB, svc, &data)
	return index, data
}

var _ = Describe("StreamIterator", Ordered, func() {
	var (
		node        testutil.Node
		iteratorSvc *iterator.Service
		channelSvc  *channel.Service
		creator     calctestutil.Creator
	)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		node = testutil.NewNode(ctx)
		var calcSvc *calculation.Service
		iteratorSvc, channelSvc, calcSvc = openServices(ctx, node)
		creator = calctestutil.Creator{
			DB:          node.DB,
			Channel:     channelSvc,
			Calculation: calcSvc,
		}
	})
	Describe("Basic Iteration", func() {
		It("Should set the clock of each series to the clock of its samples", func(
			ctx SpecContext,
		) {
			data := &channel.Channel{
				Handle:   "clock_data",
				DataType: telem.Float32T,
			}
			channeltestutil.Create(ctx, node.DB, channelSvc, data)
			keys := channel.Keys{data.Key()}
			clock := writeSamples(
				ctx,
				node,
				keys,
				telem.NewSeriesSecondsTSV(1, 2),
				telem.NewSeriesV[float32](1, 2),
			)
			iter := MustSucceed(iteratorSvc.Open(ctx, iterator.Config{
				Keys:   keys,
				Bounds: telem.TimeRangeMax,
			}))
			Expect(iter.SeekFirst()).To(BeTrue())
			Expect(iter.Next(iterator.AutoSpan)).To(BeTrue())
			for _, key := range []channel.Key{clock, data.Key()} {
				Expect(iter.Value().Frame.Get(key).Series[0].Clock).
					To(Equal(uint32(clock)))
			}
			Expect(iter.Close()).To(Succeed())
		})

		Describe("Time", func() {
			var (
				clock channel.Key
				data  *channel.Channel
			)
			BeforeAll(func(ctx SpecContext) {
				ShouldNotLeakGoroutines()
				data = &channel.Channel{
					Handle:   "time_data",
					DataType: telem.Float32T,
				}
				channeltestutil.Create(ctx, node.DB, channelSvc, data)
				keys := channel.Keys{data.Key()}
				clock = writeSamples(
					ctx,
					node,
					keys,
					telem.NewSeriesSecondsTSV(1, 2, 3),
					telem.NewSeriesV[float32](1, 2, 3),
				)
			})

			// read reads cfg in one Next and returns the frame.
			read := func(ctx SpecContext, cfg iterator.Config) framer.Frame {
				GinkgoHelper()
				cfg.Bounds = telem.TimeRangeMax
				iter := MustSucceed(iteratorSvc.Open(ctx, cfg))
				Expect(iter.SeekFirst()).To(BeTrue())
				Expect(iter.Next(iterator.AutoSpan)).To(BeTrue())
				fr := iter.Value()
				Expect(iter.Close()).To(Succeed())
				return fr
			}

			It(
				"Should read the time of a data channel that the read requests alone",
				func(
					ctx SpecContext,
				) {
					fr := read(ctx, iterator.Config{Keys: channel.Keys{data.Key()}})
					Expect(fr.KeysSlice()).To(ConsistOf(clock, data.Key()))
					stamps := fr.Get(clock).Series[0]
					values := fr.Get(data.Key()).Series[0]
					Expect(stamps).To(MatchSeriesDataV[telem.TimeStamp](
						telem.SecondTS, 2*telem.SecondTS, 3*telem.SecondTS,
					))
					Expect(stamps.Clock).To(Equal(uint32(clock)))
					Expect(stamps.AlignmentBounds()).To(Equal(values.AlignmentBounds()))
				},
			)

			It("Should read no time for an untimed channel", func(ctx SpecContext) {
				fr := read(ctx, iterator.Config{
					Keys:        channel.Keys{data.Key()},
					UntimedKeys: channel.Keys{data.Key()},
				})
				Expect(fr.KeysSlice()).To(Equal([]channel.Key{data.Key()}))
			})

			It("Should read the time once when the read also requests the index of "+
				"samples that v0.62 stored", func(ctx SpecContext) {
				index, old := createIndexedPair(ctx, node, channelSvc, "time_old")
				storeOnIndex(
					ctx,
					node,
					index,
					telem.SecondTS,
					[]channel.Channel{index, old},
					telem.NewSeriesSecondsTSV(1, 2, 3),
					telem.NewSeriesV[float32](1, 2, 3),
				)
				fr := read(ctx, iterator.Config{
					Keys:        channel.Keys{old.Key(), index.Key()},
					UntimedKeys: channel.Keys{old.Key()},
				})
				Expect(fr.KeysSlice()).To(ConsistOf(index.Key(), old.Key()))
				Expect(read(ctx, iterator.Config{
					Keys: channel.Keys{old.Key(), index.Key()},
				}).Count()).To(Equal(2))
			})

			It("Should refuse an untimed key that the read does not request", func(
				ctx SpecContext,
			) {
				other := data.Key() + 1
				Expect(iteratorSvc.Open(ctx, iterator.Config{
					Keys:        channel.Keys{data.Key()},
					Bounds:      telem.TimeRangeMax,
					UntimedKeys: channel.Keys{other},
				})).Error().To(MatchError(fmt.Sprintf(
					"untimed_keys: channel %d is not requested",
					other,
				)))
			})
		})

		It("Should read written frames correctly", func(ctx SpecContext) {
			ch := &channel.Channel{Handle: "Matt", DataType: telem.Float32T}
			channeltestutil.Create(ctx, node.DB, channelSvc, ch)
			stamps := telem.NewSeriesSecondsTSV(1, 2, 3)
			samples := telem.NewSeriesV[float32](1, 2, 3)
			clock := writeSamples(
				ctx,
				node,
				channel.Keys{ch.Key()},
				stamps,
				samples,
			)
			fr := frame.NewMulti(
				channel.Keys{clock, ch.Key()},
				[]telem.Series{stamps, samples},
			)

			iter := MustSucceed(iteratorSvc.Open(ctx, iterator.Config{
				Keys:   []channel.Key{ch.Key()},
				Bounds: telem.TimeRangeMax,
			}))
			Expect(iter.SeekFirst()).To(BeTrue())
			Expect(iter.Next(iterator.AutoSpan)).To(BeTrue())
			Expect(iter.Value().Frame).To(MatchWrittenFrame(fr.Frame))
			Expect(iter.Next(iterator.AutoSpan)).To(BeFalse())
			Expect(iter.Close()).To(Succeed())
		})

		It(
			"Should stop the iterator when the open context ends",
			func(ctx SpecContext) {
				ch := &channel.Channel{Handle: "canceled", DataType: telem.Float32T}
				channeltestutil.Create(ctx, node.DB, channelSvc, ch)
				openCtx, cancel := context.WithCancel(ctx)
				iter := MustSucceed(iteratorSvc.Open(openCtx, iterator.Config{
					Keys:   []channel.Key{ch.Key()},
					Bounds: telem.TimeRangeMax,
				}))
				cancel()
				Eventually(iter.Error).Should(MatchError(context.Canceled))
				Expect(iter.SeekFirst()).To(BeFalse())
				Expect(iter.Close()).To(MatchError(context.Canceled))
				Expect(iter.Close()).To(Succeed())
			},
		)

		Describe("Calculations", func() {
			var (
				// clock is the clock of dataCh1 and dataCh2, and stampData holds
				// their stamps in each session.
				clock     channel.Key
				stampData telem.MultiSeries
				dataCh1   *channel.Channel
				dataCh2   *channel.Channel
				// stretches holds the alignment of each stretch of dataCh1.
				stretches []telem.Alignment
			)
			createSensor := func(ctx SpecContext, name string) channel.Keys {
				GinkgoHelper()
				data := &channel.Channel{Handle: name, DataType: telem.Float32T}
				channeltestutil.Create(ctx, node.DB, channelSvc, data)
				return channel.Keys{data.Key()}
			}
			// readStretches reads the channel key and returns the alignment of each of
			// its stretches. Each stretch starts at sample index 0, and its
			// domain number is above the one of the stretch before it.
			readStretches := func(
				ctx SpecContext,
				key channel.Key,
				count int,
			) []telem.Alignment {
				GinkgoHelper()
				iter := MustSucceed(iteratorSvc.Open(ctx, iterator.Config{
					Keys:   []channel.Key{key},
					Bounds: telem.TimeRangeMax,
				}))
				Expect(iter.SeekFirst()).To(BeTrue())
				Expect(iter.Next(iterator.AutoSpan)).To(BeTrue())
				series := iter.Value().Get(key).Series
				Expect(series).To(HaveLen(count))
				alignments := make([]telem.Alignment, count)
				for i, s := range series {
					Expect(s.Alignment.SampleIndex()).To(BeZero())
					if i > 0 {
						Expect(s.Alignment.DomainIndex()).To(
							BeNumerically(">", alignments[i-1].DomainIndex()),
						)
					}
					alignments[i] = s.Alignment
				}
				Expect(iter.Next(iterator.AutoSpan)).To(BeFalse())
				Expect(iter.Close()).To(Succeed())
				return alignments
			}
			BeforeAll(func(ctx SpecContext) {
				ShouldNotLeakGoroutines()
				dataCh1 = &channel.Channel{
					Handle:   "sensor_1",
					DataType: telem.Float32T,
				}
				channeltestutil.Create(ctx, node.DB, channelSvc, dataCh1)
				dataCh2 = &channel.Channel{
					Handle:   "sensor_2",
					DataType: telem.Float32T,
				}
				channeltestutil.Create(ctx, node.DB, channelSvc, dataCh2)
				keys := []channel.Key{dataCh1.Key(), dataCh2.Key()}
				stampData = telem.MultiSeries{Series: []telem.Series{
					telem.NewSeriesSecondsTSV(1, 2, 3, 4, 5),
					telem.NewSeriesSecondsTSV(8, 9, 10, 11, 12),
				}}
				clock = writeSamples(
					ctx,
					node,
					keys,
					stampData.Series[0],
					telem.NewSeriesV[float32](1, 2, 3, 4, 5),
					telem.NewSeriesV[float32](-2, -3, -4, -5, -6),
				)
				Expect(
					writeSamples(
						ctx,
						node,
						keys,
						stampData.Series[1],
						telem.NewSeriesV[float32](6, 7, 8, 9, 10),
						telem.NewSeriesV[float32](-3, -4, -5, -6, -7),
					),
				).To(Equal(clock))
				stretches = readStretches(ctx, dataCh1.Key(), 2)
			})

			It("Should correctly calculate output values", func(ctx SpecContext) {
				keys := createSensor(ctx, "continued_sensor")
				writeSamples(
					ctx,
					node,
					keys,
					telem.NewSeriesSecondsTSV(1, 2, 3, 4, 5),
					telem.NewSeriesV[float32](1, 2, 3, 4, 5),
				)
				writeSamples(
					ctx,
					node,
					keys,
					telem.NewSeriesSecondsTSV(6, 7, 8, 9, 10),
					telem.NewSeriesV[float32](6, 7, 8, 9, 10),
				)
				calculation := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Handle:     "output",
					DataType:   telem.Float32T,
					Expression: "return continued_sensor",
				}))
				iter := MustSucceed(iteratorSvc.Open(ctx, iterator.Config{
					Keys:   []channel.Key{calculation.Key()},
					Bounds: telem.TimeRangeMax,
				}))
				Expect(iter.SeekFirst()).To(BeTrue())
				Expect(iter.Next(iterator.AutoSpan)).To(BeTrue())
				v := iter.Value().Get(calculation.Key())
				Expect(v.Series).To(HaveLen(1))
				Expect(v.Series[0]).
					To(MatchSeriesDataV[float32](1, 2, 3, 4, 5, 6, 7, 8, 9, 10))
				Expect(v.Series[0].Alignment.SampleIndex()).To(BeZero())
				stamps := stampsOf(iter.Value(), calculation.Key())
				Expect(stamps.Series).To(HaveLen(1))
				Expect(stamps.Series[0]).To(MatchSeriesData(
					telem.NewSeriesSecondsTSV(1, 2, 3, 4, 5, 6, 7, 8, 9, 10),
				))
				Expect(stamps.Series[0].Alignment).To(Equal(v.Series[0].Alignment))
				Expect(iter.Next(iterator.AutoSpan)).To(BeFalse())
				Expect(iter.Close()).To(Succeed())
			})

			It(
				"Should calculate a series for each session when the second session starts "+
					"1.5 steps or more after the first ends",
				func(ctx SpecContext) {
					keys := createSensor(ctx, "gap_sensor")
					writeSamples(
						ctx,
						node,
						keys,
						telem.NewSeriesSecondsTSV(1, 2, 3, 4, 5),
						telem.NewSeriesV[float32](1, 2, 3, 4, 5),
					)
					writeSamples(
						ctx,
						node,
						keys,
						telem.NewSeriesV(
							telem.SecondTS*15/2,
							telem.SecondTS*17/2,
							telem.SecondTS*19/2,
						),
						telem.NewSeriesV[float32](6, 7, 8),
					)
					calculation := MustSucceed(
						creator.Create(ctx, calctestutil.Calculation{
							Handle:     "gap_output",
							DataType:   telem.Float32T,
							Expression: "return gap_sensor",
						}),
					)
					iter := MustSucceed(iteratorSvc.Open(ctx, iterator.Config{
						Keys:   []channel.Key{calculation.Key()},
						Bounds: telem.TimeRangeMax,
					}))
					Expect(iter.SeekFirst()).To(BeTrue())
					Expect(iter.Next(iterator.AutoSpan)).To(BeTrue())
					v := iter.Value().Get(calculation.Key())
					Expect(v.Series).To(HaveLen(2))
					Expect(v.Series[0]).To(MatchSeriesDataV[float32](1, 2, 3, 4, 5))
					Expect(v.Series[1]).To(MatchSeriesDataV[float32](6, 7, 8))
					Expect(v.Series[1].Alignment.DomainIndex()).
						To(BeNumerically(">", v.Series[0].Alignment.DomainIndex()))
					Expect(iter.Next(iterator.AutoSpan)).To(BeFalse())
					Expect(iter.Close()).To(Succeed())
				},
			)

			DescribeTable(
				"Should read nothing between a change of bounds and a seek",
				func(ctx SpecContext, span telem.TimeSpan) {
					keys := make([]channel.Key, 2)
					for i := range keys {
						keys[i] = MustSucceed(
							creator.Create(ctx, calctestutil.Calculation{
								Handle: fmt.Sprintf(
									"unsought_output_%d_%d",
									max(span, 0),
									i,
								),
								DataType:   telem.Float32T,
								Expression: "return sensor_1",
							}),
						).Key()
					}
					iter := MustSucceed(iteratorSvc.Open(ctx, iterator.Config{
						Keys:      keys,
						Bounds:    telem.TimeRangeMax,
						ChunkSize: 1,
					}))
					Expect(iter.SeekLast()).To(BeTrue())
					Expect(iter.SetBounds(telem.TimeRangeMax)).To(BeTrue())
					Expect(iter.Prev(span)).To(BeFalse())
					Expect(iter.SeekFirst()).To(BeTrue())
					Expect(iter.SetBounds(telem.TimeRangeMax)).To(BeTrue())
					Expect(iter.Next(span)).To(BeFalse())
					Expect(iter.SeekFirst()).To(BeTrue())
					Expect(iter.Next(span)).To(BeTrue())
					Expect(iter.Close()).To(Succeed())
				},
				Entry("auto span", iterator.AutoSpan),
				Entry("fixed span", 30*telem.Second),
			)

			DescribeTable(
				"Should read from the start of the bounds after a Prev reaches it",
				func(ctx SpecContext, back, forward telem.TimeSpan) {
					calculation := MustSucceed(
						creator.Create(ctx, calctestutil.Calculation{
							Handle: fmt.Sprintf(
								"rewound_output_%d_%d", max(back, 0), max(forward, 0),
							),
							DataType:   telem.Float32T,
							Expression: "return sensor_1",
						}),
					)
					iter := MustSucceed(iteratorSvc.Open(ctx, iterator.Config{
						Keys:   []channel.Key{dataCh1.Key(), calculation.Key()},
						Bounds: telem.TimeRange{End: 20 * telem.SecondTS},
					}))
					Expect(iter.SeekLast()).To(BeTrue())
					Expect(iter.Prev(back)).To(BeTrue())
					Expect(iter.Prev(back)).To(BeFalse())
					Expect(iter.Next(forward)).To(BeTrue())
					stored := iter.Value().Get(dataCh1.Key())
					Expect(stored.Series).ToNot(BeEmpty())
					calculated := iter.Value().Get(calculation.Key())
					Expect(merged(calculated.Series)).
						To(MatchSeriesData(merged(stored.Series)))
					Expect(iter.Close()).To(Succeed())
				},
				Entry("auto span", iterator.AutoSpan, iterator.AutoSpan),
				Entry("fixed span", 30*telem.Second, 2*telem.Second),
				Entry("auto Prev and fixed Next", iterator.AutoSpan, 2*telem.Second),
			)

			DescribeTable(
				"Should read the first span again after a Next and a Prev from the start",
				func(
					ctx SpecContext,
					start telem.TimeStamp,
					forward, back, again telem.TimeSpan,
				) {
					calculation := MustSucceed(
						creator.Create(ctx, calctestutil.Calculation{
							Handle: fmt.Sprintf(
								"reread_output_%d_%d_%d_%d",
								start, max(forward, 0), max(back, 0), max(again, 0),
							),
							DataType:   telem.Float32T,
							Expression: "return sensor_1",
						}),
					)
					iter := MustSucceed(iteratorSvc.Open(ctx, iterator.Config{
						Keys: []channel.Key{dataCh1.Key(), calculation.Key()},
						Bounds: telem.TimeRange{
							Start: start,
							End:   20 * telem.SecondTS,
						},
					}))
					Expect(iter.SeekFirst()).To(BeTrue())
					Expect(iter.Next(forward)).To(BeTrue())
					Expect(iter.Prev(back)).To(BeFalse())
					Expect(iter.Next(again)).To(BeTrue())
					stored := iter.Value().Get(dataCh1.Key())
					Expect(stored.Series).ToNot(BeEmpty())
					Expect(stored.Series[0].ValueAt[float32](0)).To(Equal(float32(1)))
					calculated := iter.Value().Get(calculation.Key())
					Expect(merged(calculated.Series)).
						To(MatchSeriesData(merged(stored.Series)))
					Expect(iter.Close()).To(Succeed())
				},
				Entry(
					"auto span",
					telem.SecondTS, iterator.AutoSpan, iterator.AutoSpan,
					iterator.AutoSpan,
				),
				Entry(
					"fixed span",
					telem.SecondTS, 2*telem.Second, 2*telem.Second, 2*telem.Second,
				),
				Entry(
					"auto span with no sample at the start",
					telem.TimeStamp(0), iterator.AutoSpan, iterator.AutoSpan,
					iterator.AutoSpan,
				),
				Entry(
					"fixed Next and auto Prev with no sample at the start",
					telem.TimeStamp(0), 2*telem.Second, iterator.AutoSpan,
					2*telem.Second,
				),
				Entry(
					"auto Next and fixed Next with no sample at the start",
					telem.TimeStamp(0), iterator.AutoSpan, iterator.AutoSpan,
					2*telem.Second,
				),
			)

			DescribeTable(
				"Should exit on cancel when nothing reads its responses",
				func(
					ctx SpecContext,
					name string,
					reduction telem.Reduction,
				) {
					calculation := MustSucceed(
						creator.Create(ctx, calctestutil.Calculation{
							Handle:     name,
							DataType:   telem.Float32T,
							Expression: "return sensor_1",
						}),
					)
					stream := MustSucceed(iteratorSvc.NewStream(ctx, iterator.Config{
						Keys:      []channel.Key{calculation.Key()},
						Bounds:    telem.TimeRangeMax,
						Reduction: reduction,
					}))
					sCtx, cancel := signal.WithCancel(ctx)
					defer cancel()
					requests, _ := confluencetestutil.Attach(stream)
					stream.Flow(sCtx, confluence.CloseOutputInletsOnExit())
					requests.Inlet() <- iterator.Request{Command: iterator.CommandSeekFirst}
					Consistently(sCtx.Stopped()).ShouldNot(BeClosed())
					cancel()
					Eventually(sCtx.Stopped()).Should(BeClosed())
					Expect(sCtx.Wait()).To(MatchError(context.Canceled))
				},
				Entry("no reduction", "unread_output", telem.Reduction{}),
				Entry("point limit", "unread_limited_output", telem.Reduction{
					Variant: telem.LimitReduction{
						Aggregation: telem.AggregationMinMax,
						PointLimit:  2,
					},
				}),
			)

			It("Should read the value of a constant that a stored channel resets", func(
				ctx SpecContext,
			) {
				reset := &channel.Channel{
					Handle:   "constant_reset",
					DataType: telem.BooleanT,
				}
				channeltestutil.Create(ctx, node.DB, channelSvc, reset)
				writeSamples(
					ctx,
					node,
					channel.Keys{reset.Key()},
					telem.NewSeriesSecondsTSV(1, 2, 3),
					telem.NewSeriesV(false, true, false),
				)
				window := calculation.Window{Reset: new(reset.Key())}
				constant := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Handle:     "constant",
					Expression: "return 5.0",
					Operations: []calculation.Operation{
						{Variant: calculation.MaxOperation{Window: window}},
					},
				}))
				doubled := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Handle:     "constant_doubled",
					Expression: "return constant * 2",
				}))
				expectRead := func(key channel.Key, value float64) {
					GinkgoHelper()
					iter := MustSucceed(iteratorSvc.Open(ctx, iterator.Config{
						Keys:   []channel.Key{key},
						Bounds: telem.TimeRangeMax,
					}))
					Expect(iter.SeekFirst()).To(BeTrue())
					Expect(iter.Next(iterator.AutoSpan)).To(BeTrue())
					Expect(merged(iter.Value().Get(key).Series)).
						To(MatchSeriesDataV(value))
					Expect(iter.Next(iterator.AutoSpan)).To(BeFalse())
					Expect(iter.SeekLast()).To(BeTrue())
					Expect(iter.Prev(iterator.AutoSpan)).To(BeTrue())
					Expect(merged(iter.Value().Get(key).Series)).
						To(MatchSeriesDataV(value))
					Expect(iter.Close()).To(Succeed())
				}
				MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Handle:     "constant_plain",
					Expression: "return 5.0",
				}))
				tripled := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Handle:     "constant_plain_tripled",
					Expression: "return constant_plain * 3",
					Operations: []calculation.Operation{
						{Variant: calculation.MaxOperation{Window: window}},
					},
				}))
				expectRead(constant.Key(), 5)
				expectRead(doubled.Key(), 10)
				expectRead(tripled.Key(), 15)

				sensor := &channel.Channel{
					Handle:   "constant_neighbor_sensor",
					DataType: telem.Float32T,
				}
				channeltestutil.Create(ctx, node.DB, channelSvc, sensor)
				writeSamples(
					ctx,
					node,
					channel.Keys{sensor.Key()},
					telem.NewSeriesSecondsTSV(2, 4, 5, 12, 13),
					telem.NewSeriesV[float32](1, 2, 3, 4, 5),
				)
				neighbor := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Handle:     "constant_neighbor",
					DataType:   telem.Float32T,
					Expression: "return constant_neighbor_sensor * 2",
				}))
				iter := MustSucceed(iteratorSvc.Open(ctx, iterator.Config{
					Keys:      []channel.Key{neighbor.Key(), tripled.Key()},
					Bounds:    telem.TimeRangeMax,
					ChunkSize: 1,
				}))
				Expect(iter.SeekFirst()).To(BeTrue())
				values := make([]float32, 0, 5)
				for range 7 {
					// A span with no sample returns false, and the next one goes on.
					iter.Next(2 * telem.Second)
					for _, s := range iter.Value().Get(neighbor.Key()).Series {
						values = append(values, s.Unmarshal[float32]()...)
					}
				}
				Expect(values).To(Equal([]float32{2, 4, 6, 8, 10}))
				Expect(iter.Close()).To(Succeed())
			})

			It("Should carry calculation state across domains", func(
				ctx SpecContext,
			) {
				total := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Handle:     "running_total",
					DataType:   telem.Float32T,
					Expression: "total f32 $= 0\ntotal = total + sensor_1\nreturn total",
				}))
				iter := MustSucceed(iteratorSvc.Open(ctx, iterator.Config{
					Keys:   []channel.Key{total.Key()},
					Bounds: telem.TimeRangeMax,
				}))
				Expect(iter.SeekFirst()).To(BeTrue())
				var got []float32
				for iter.Next(iterator.AutoSpan) {
					for _, ser := range iter.Value().Get(total.Key()).Series {
						got = append(got, ser.Unmarshal[float32]()...)
					}
				}
				Expect(got).To(Equal([]float32{1, 3, 6, 10, 15, 21, 28, 36, 45, 55}))
				Expect(iter.Close()).To(Succeed())
			})

			Describe("Nested Calculations", func() {
				It(
					"Should correctly handle 2-level nesting (C → B → A)",
					func(ctx SpecContext) {
						// Create B: calculated channel that depends on concrete channel
						// A (sensor_1)
						MustSucceed(creator.Create(ctx, calctestutil.Calculation{
							Handle:     "calc_b",
							DataType:   telem.Float32T,
							Expression: "return sensor_1 * 2",
						}))

						// Create C: calculated channel that depends on calculated
						// channel B
						calcC := MustSucceed(
							creator.Create(ctx, calctestutil.Calculation{
								Handle:     "calc_c",
								DataType:   telem.Float32T,
								Expression: "return calc_b + 10",
							}),
						)

						// Open iterator requesting only the top-level calculated
						// channel C
						iter := MustSucceed(iteratorSvc.Open(ctx, iterator.Config{
							Keys:   []channel.Key{calcC.Key()},
							Bounds: telem.TimeRangeMax,
						}))

						Expect(iter.SeekFirst()).To(BeTrue())
						Expect(iter.Next(iterator.AutoSpan)).To(BeTrue())

						// Verify the calculated result:
						//
						// sensor_1 = [[1, 2, 3, 4, 5], [6, 7, 8, 9, 10]]
						//
						// calc_b = sensor_1 * 2
						//        = [[2, 4, 6, 8, 10], [12, 14, 16, 18, 20]]
						//
						// calc_c = calc_b + 10
						//        = [[12, 14, 16, 18, 20], [22, 24, 26, 28, 30]]
						v := iter.Value().Get(calcC.Key())
						Expect(v.Series).To(HaveLen(2))
						Expect(
							v.Series[0],
						).To(MatchSeriesDataV[float32](12, 14, 16, 18, 20))
						Expect(
							v.Series[0].Alignment,
						).To(Equal(stretches[0]))
						Expect(
							v.Series[1],
						).To(MatchSeriesDataV[float32](22, 24, 26, 28, 30))
						Expect(
							v.Series[1].Alignment,
						).To(Equal(stretches[1]))

						v = stampsOf(iter.Value(), calcC.Key())
						Expect(v.Series).To(HaveLen(2))
						Expect(v.Series[0]).To(MatchSeriesData(stampData.Series[0]))
						Expect(
							v.Series[0].Alignment,
						).To(Equal(stretches[0]))
						Expect(v.Series[1]).To(MatchSeriesData(stampData.Series[1]))
						Expect(
							v.Series[1].Alignment,
						).To(Equal(stretches[1]))

						Expect(iter.Next(iterator.AutoSpan)).To(BeFalse())
						Expect(iter.Close()).To(Succeed())
					},
				)

				It(
					"Should correctly handle 3-level nesting (D → C → B → A)",
					func(ctx SpecContext) {
						// Create B: depends on sensor_1 (concrete)
						MustSucceed(creator.Create(ctx, calctestutil.Calculation{
							Handle:     "calc_b_3level",
							DataType:   telem.Float32T,
							Expression: "return sensor_1 * 2",
						}))

						// Create C: depends on B (calculated)
						MustSucceed(creator.Create(ctx, calctestutil.Calculation{
							Handle:     "calc_c_3level",
							DataType:   telem.Float32T,
							Expression: "return calc_b_3level + 5",
						}))

						// Create D: depends on C (calculated)
						calcD := MustSucceed(
							creator.Create(ctx, calctestutil.Calculation{
								Handle:     "calc_d_3level",
								DataType:   telem.Float32T,
								Expression: "return calc_c_3level * 3",
							}),
						)

						// Open iterator requesting only the top-level calculated
						// channel D
						iter := MustSucceed(iteratorSvc.Open(ctx, iterator.Config{
							Keys:   []channel.Key{calcD.Key()},
							Bounds: telem.TimeRangeMax,
						}))

						Expect(iter.SeekFirst()).To(BeTrue())
						Expect(iter.Next(iterator.AutoSpan)).To(BeTrue())

						// Verify the calculated result
						// sensor_1 has values [1, 2, 3, 4, 5] and [6, 7, 8, 9, 10]
						// calc_b = sensor_1 * 2 = [2, 4, 6, 8, 10]
						//   and [12, 14, 16, 18, 20]
						// calc_c = calc_b + 5 = [7, 9, 11, 13, 15]
						//   and [17, 19, 21, 23, 25]
						// calc_d = calc_c * 3 = [21, 27, 33, 39, 45]
						//   and [51, 57, 63, 69, 75]
						v := iter.Value().Get(calcD.Key())
						Expect(v.Series).To(HaveLen(2))
						Expect(
							v.Series[0],
						).To(MatchSeriesDataV[float32](21, 27, 33, 39, 45))
						Expect(
							v.Series[0].Alignment,
						).To(Equal(stretches[0]))
						Expect(
							v.Series[1],
						).To(MatchSeriesDataV[float32](51, 57, 63, 69, 75))
						Expect(
							v.Series[1].Alignment,
						).To(Equal(stretches[1]))

						v = stampsOf(iter.Value(), calcD.Key())
						Expect(v.Series).To(HaveLen(2))
						Expect(v.Series[0]).To(MatchSeriesData(stampData.Series[0]))
						Expect(
							v.Series[0].Alignment,
						).To(Equal(stretches[0]))
						Expect(v.Series[1]).To(MatchSeriesData(stampData.Series[1]))
						Expect(
							v.Series[1].Alignment,
						).To(Equal(stretches[1]))

						Expect(iter.Next(iterator.AutoSpan)).To(BeFalse())
						Expect(iter.Close()).To(Succeed())
					},
				)

				It(
					"Should correctly handle multiple branches (diamond dependency)",
					func(ctx SpecContext) {
						// Create a diamond pattern:
						// E depends on C and D
						// C depends on sensor_1 (A)
						// D depends on sensor_1 (A)
						// Tests that shared dependencies work correctly

						// Create C: depends on sensor_1 (concrete)
						calcC := MustSucceed(
							creator.Create(ctx, calctestutil.Calculation{
								Handle:     "calc_c_diamond",
								DataType:   telem.Float32T,
								Expression: "return sensor_1 + 10",
							}),
						)

						// Create D: also depends on sensor_1 (concrete)
						MustSucceed(creator.Create(ctx, calctestutil.Calculation{
							Handle:     "calc_d_diamond",
							DataType:   telem.Float32T,
							Expression: "return sensor_1 * 5",
						}))

						// Create E: depends on both C and D (calculated)
						calcE := MustSucceed(
							creator.Create(ctx, calctestutil.Calculation{
								Handle:     "calc_e_diamond",
								DataType:   telem.Float32T,
								Expression: "return calc_c_diamond + calc_d_diamond",
								Primary:    new(calcC.Key()),
							}),
						)

						// Open iterator requesting only the top-level calculated
						// channel E
						iter := MustSucceed(iteratorSvc.Open(ctx, iterator.Config{
							Keys:   []channel.Key{calcE.Key()},
							Bounds: telem.TimeRangeMax,
						}))

						Expect(iter.SeekFirst()).To(BeTrue())
						Expect(iter.Next(iterator.AutoSpan)).To(BeTrue())

						// Verify the calculated result
						// sensor_1 has values [1, 2, 3, 4, 5] and [6, 7, 8, 9, 10]
						// calc_c = sensor_1 + 10 = [11, 12, 13, 14, 15]
						//   and [16, 17, 18, 19, 20]
						// calc_d = sensor_1 * 5 = [5, 10, 15, 20, 25]
						//   and [30, 35, 40, 45, 50]
						// calc_e = calc_c + calc_d = [16, 22, 28, 34, 40]
						//   and [46, 52, 58, 64, 70]
						v := iter.Value().Get(calcE.Key())
						Expect(v.Series).To(HaveLen(2))
						Expect(
							v.Series[0],
						).To(MatchSeriesDataV[float32](16, 22, 28, 34, 40))
						Expect(
							v.Series[0].Alignment,
						).To(Equal(stretches[0]))
						Expect(
							v.Series[1],
						).To(MatchSeriesDataV[float32](46, 52, 58, 64, 70))
						// E takes the alignment of its primary input.
						Expect(
							v.Series[1].Alignment,
						).To(Equal(stretches[1]))

						v = stampsOf(iter.Value(), calcE.Key())
						Expect(v.Series).To(HaveLen(2))
						Expect(v.Series[0]).To(MatchSeriesData(stampData.Series[0]))
						Expect(
							v.Series[0].Alignment,
						).To(Equal(stretches[0]))
						Expect(v.Series[1]).To(MatchSeriesData(stampData.Series[1]))
						Expect(
							v.Series[1].Alignment,
						).To(Equal(stretches[1]))

						Expect(iter.Next(iterator.AutoSpan)).To(BeFalse())
						Expect(iter.Close()).To(Succeed())
					},
				)

				It("Should detect circular dependencies", func(ctx SpecContext) {
					// Create a simple 2-node cycle: A -> B -> A. A save refuses a
					// cycle, so renames close it.
					base := channel.Channel{
						Handle:   "calc_circ_base",
						DataType: telem.Float32T,
						Virtual:  true,
					}
					channeltestutil.Create(ctx, node.DB, channelSvc, &base)
					calcA := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
						Handle:     "calc_circ_a",
						DataType:   telem.Float32T,
						Expression: "return calc_circ_base + 1",
					}))
					calcB := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
						Handle:     "calc_circ_b",
						DataType:   telem.Float32T,
						Expression: "return calc_circ_a + 1",
					}))
					Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
						w := channelSvc.NewWriter(tx)
						if err := w.ChangeHandle(
							ctx,
							base.Key(),
							"calc_circ_old",
							false,
						); err != nil {
							return err
						}
						return w.ChangeHandle(ctx, calcB.Key(), "calc_circ_base", false)
					})).To(Succeed())

					// Opening an iterator over the now-cyclic channel should fail.
					Expect(iteratorSvc.Open(ctx, iterator.Config{
						Keys:   []channel.Key{calcA.Key()},
						Bounds: telem.TimeRangeMax,
					})).Error().To(MatchError(ContainSubstring("circular dependency")))
				})

				It(
					"Should handle mixed calculated and concrete channels",
					func(ctx SpecContext) {
						// This test verifies that requesting both calculated and
						// concrete channels in the same iterator works correctly

						// Create a nested calculated channel
						MustSucceed(creator.Create(ctx, calctestutil.Calculation{
							Handle:     "calc_mixed",
							DataType:   telem.Float32T,
							Expression: "return sensor_1 + sensor_2",
						}))

						// Create another calculated that depends on the first
						calcMixedNested := MustSucceed(
							creator.Create(ctx, calctestutil.Calculation{
								Handle:     "calc_mixed_nested",
								DataType:   telem.Float32T,
								Expression: "return calc_mixed * 2",
							}),
						)

						// Request both concrete channels (sensor_1, sensor_2) and
						// calculated channels
						iter := MustSucceed(iteratorSvc.Open(ctx, iterator.Config{
							Keys: []channel.Key{
								dataCh1.Key(),         // concrete: sensor_1
								dataCh2.Key(),         // concrete: sensor_2
								calcMixedNested.Key(), // calculated (nested)
							},
							Bounds: telem.TimeRangeMax,
						}))

						Expect(iter.SeekFirst()).To(BeTrue())
						Expect(iter.Next(iterator.AutoSpan)).To(BeTrue())

						// Verify concrete channel sensor_1 has original values
						v := iter.Value().Get(dataCh1.Key())
						Expect(v.Series).To(HaveLen(2))
						Expect(
							v.Series[0],
						).To(MatchSeriesDataV[float32](1, 2, 3, 4, 5))
						Expect(
							v.Series[1],
						).To(MatchSeriesDataV[float32](6, 7, 8, 9, 10))

						// Verify concrete channel sensor_2 has original values
						v = iter.Value().Get(dataCh2.Key())
						Expect(v.Series).To(HaveLen(2))
						Expect(
							v.Series[0],
						).To(MatchSeriesDataV[float32](-2, -3, -4, -5, -6))
						Expect(
							v.Series[1],
						).To(MatchSeriesDataV[float32](-3, -4, -5, -6, -7))

						// Verify calculated channel has correct values
						// sensor_1 = [1, 2, 3, 4, 5] and [6, 7, 8, 9, 10]
						// sensor_2 = [-2, -3, -4, -5, -6] and [-3, -4, -5, -6, -7]
						// calc_mixed = sensor_1 + sensor_2 = [-1, -1, -1, -1, -1]
						//   and [3, 3, 3, 3, 3]
						// calc_mixed_nested = calc_mixed * 2 = [-2, -2, -2, -2, -2]
						//   and [6, 6, 6, 6, 6]
						v = iter.Value().Get(calcMixedNested.Key())
						Expect(v.Series).To(HaveLen(2))
						Expect(
							v.Series[0],
						).To(MatchSeriesDataV[float32](-2, -2, -2, -2, -2))
						Expect(
							v.Series[1],
						).To(MatchSeriesDataV[float32](6, 6, 6, 6, 6))

						Expect(iter.Next(iterator.AutoSpan)).To(BeFalse())
						Expect(iter.Close()).To(Succeed())
					},
				)
			})

			Describe("Three Domain Calculations", func() {
				var (
					threeDomainDataCh *channel.Channel
					threeDomainStamps telem.MultiSeries
					// threeDomainStretches holds the alignment of each stretch of
					// threeDomainDataCh.
					threeDomainStretches []telem.Alignment
				)
				BeforeAll(func(ctx SpecContext) {
					ShouldNotLeakGoroutines()
					threeDomainDataCh = &channel.Channel{
						Handle:   "three_domain_sensor",
						DataType: telem.Float32T,
					}
					channeltestutil.Create(ctx, node.DB, channelSvc, threeDomainDataCh)
					keys := []channel.Key{threeDomainDataCh.Key()}

					threeDomainStamps = telem.MultiSeries{Series: []telem.Series{
						telem.NewSeriesSecondsTSV(1, 2),
						telem.NewSeriesSecondsTSV(5, 6),
						telem.NewSeriesSecondsTSV(10, 11),
					}}

					// First domain
					writeSamples(
						ctx,
						node,
						keys,
						threeDomainStamps.Series[0],
						telem.NewSeriesV[float32](1, 2),
					)

					// Second domain
					writeSamples(
						ctx,
						node,
						keys,
						threeDomainStamps.Series[1],
						telem.NewSeriesV[float32](5, 6),
					)

					// Third domain
					writeSamples(
						ctx,
						node,
						keys,
						threeDomainStamps.Series[2],
						telem.NewSeriesV[float32](10, 11),
					)
					threeDomainStretches = readStretches(
						ctx,
						threeDomainDataCh.Key(),
						3,
					)
				})

				It(
					"Should correctly calculate values across three domains with proper alignment",
					func(ctx SpecContext) {
						calc := MustSucceed(
							creator.Create(ctx, calctestutil.Calculation{
								Handle:     "three_domain_calc",
								DataType:   telem.Float32T,
								Expression: "return three_domain_sensor * 2",
							}),
						)

						iter := MustSucceed(iteratorSvc.Open(ctx, iterator.Config{
							Keys:   []channel.Key{calc.Key()},
							Bounds: telem.TimeRangeMax,
						}))

						Expect(iter.SeekFirst()).To(BeTrue())
						Expect(iter.Next(iterator.AutoSpan)).To(BeTrue())

						// Verify calculated values and alignments for all three domains
						v := iter.Value().Get(calc.Key())
						Expect(v.Series).To(HaveLen(3))

						// Domain 0: sensor = [1, 2], calc = [2, 4]
						Expect(v.Series[0]).To(MatchSeriesDataV[float32](2, 4))
						Expect(
							v.Series[0].Alignment,
						).To(Equal(threeDomainStretches[0]))

						// Domain 1: sensor = [5, 6], calc = [10, 12]
						Expect(v.Series[1]).To(MatchSeriesDataV[float32](10, 12))
						Expect(
							v.Series[1].Alignment,
						).To(Equal(threeDomainStretches[1]))

						// Domain 2: sensor = [10, 11], calc = [20, 22]
						Expect(v.Series[2]).To(MatchSeriesDataV[float32](20, 22))
						Expect(
							v.Series[2].Alignment,
						).To(Equal(threeDomainStretches[2]))

						// Verify the alignments of the stamps match
						stampV := stampsOf(iter.Value(), calc.Key())
						Expect(stampV.Series).To(HaveLen(3))
						Expect(
							stampV.Series[0].Alignment,
						).To(Equal(threeDomainStretches[0]))
						Expect(
							stampV.Series[1].Alignment,
						).To(Equal(threeDomainStretches[1]))
						Expect(
							stampV.Series[2].Alignment,
						).To(Equal(threeDomainStretches[2]))

						Expect(iter.Next(iterator.AutoSpan)).To(BeFalse())
						Expect(iter.Close()).To(Succeed())
					},
				)

				It(
					"Should correctly handle nested calculations across three domains",
					func(ctx SpecContext) {
						// B depends on three_domain_sensor (concrete)
						MustSucceed(creator.Create(ctx, calctestutil.Calculation{
							Handle:     "three_domain_calc_b",
							DataType:   telem.Float32T,
							Expression: "return three_domain_sensor * 2",
						}))

						// C depends on B (calculated)
						calcC := MustSucceed(
							creator.Create(ctx, calctestutil.Calculation{
								Handle:     "three_domain_calc_c",
								DataType:   telem.Float32T,
								Expression: "return three_domain_calc_b + 10",
							}),
						)

						iter := MustSucceed(iteratorSvc.Open(ctx, iterator.Config{
							Keys:   []channel.Key{calcC.Key()},
							Bounds: telem.TimeRangeMax,
						}))

						Expect(iter.SeekFirst()).To(BeTrue())
						Expect(iter.Next(iterator.AutoSpan)).To(BeTrue())

						// Verify calculated values and alignments
						// sensor = [1,2], [5,6], [10,11]
						// calc_b = sensor * 2 = [2,4], [10,12], [20,22]
						// calc_c = calc_b + 10 = [12,14], [20,22], [30,32]
						v := iter.Value().Get(calcC.Key())
						Expect(v.Series).To(HaveLen(3))

						Expect(v.Series[0]).To(MatchSeriesDataV[float32](12, 14))
						Expect(
							v.Series[0].Alignment,
						).To(Equal(threeDomainStretches[0]))

						Expect(v.Series[1]).To(MatchSeriesDataV[float32](20, 22))
						Expect(
							v.Series[1].Alignment,
						).To(Equal(threeDomainStretches[1]))

						Expect(v.Series[2]).To(MatchSeriesDataV[float32](30, 32))
						Expect(
							v.Series[2].Alignment,
						).To(Equal(threeDomainStretches[2]))

						// Verify the alignments of the stamps match
						stampV := stampsOf(iter.Value(), calcC.Key())
						Expect(stampV.Series).To(HaveLen(3))
						Expect(
							stampV.Series[0].Alignment,
						).To(Equal(threeDomainStretches[0]))
						Expect(
							stampV.Series[1].Alignment,
						).To(Equal(threeDomainStretches[1]))
						Expect(
							stampV.Series[2].Alignment,
						).To(Equal(threeDomainStretches[2]))

						Expect(iter.Next(iterator.AutoSpan)).To(BeFalse())
						Expect(iter.Close()).To(Succeed())
					},
				)

				It(
					"Should correctly handle diamond dependency across three domains",
					func(ctx SpecContext) {
						// C depends on three_domain_sensor
						calcC := MustSucceed(
							creator.Create(ctx, calctestutil.Calculation{
								Handle:     "three_domain_diamond_c",
								DataType:   telem.Float32T,
								Expression: "return three_domain_sensor + 10",
							}),
						)

						// D also depends on three_domain_sensor
						MustSucceed(creator.Create(ctx, calctestutil.Calculation{
							Handle:     "three_domain_diamond_d",
							DataType:   telem.Float32T,
							Expression: "return three_domain_sensor * 5",
						}))

						// E depends on both C and D
						calcE := MustSucceed(
							creator.Create(ctx, calctestutil.Calculation{
								Handle:   "three_domain_diamond_e",
								DataType: telem.Float32T,
								Expression: "return three_domain_diamond_c + " +
									"three_domain_diamond_d",
								Primary: new(calcC.Key()),
							}),
						)

						iter := MustSucceed(iteratorSvc.Open(ctx, iterator.Config{
							Keys:   []channel.Key{calcE.Key()},
							Bounds: telem.TimeRangeMax,
						}))

						Expect(iter.SeekFirst()).To(BeTrue())
						Expect(iter.Next(iterator.AutoSpan)).To(BeTrue())

						// Verify calculated values
						// sensor = [1,2], [5,6], [10,11]
						// calc_c = sensor + 10 = [11,12], [15,16], [20,21]
						// calc_d = sensor * 5 = [5,10], [25,30], [50,55]
						// calc_e = calc_c + calc_d = [16,22], [40,46], [70,76]
						v := iter.Value().Get(calcE.Key())
						Expect(v.Series).To(HaveLen(3))

						Expect(v.Series[0]).To(MatchSeriesDataV[float32](16, 22))
						Expect(
							v.Series[0].Alignment,
						).To(Equal(threeDomainStretches[0]))

						Expect(v.Series[1]).To(MatchSeriesDataV[float32](40, 46))
						// Note: Diamond pattern may cause alignment increment
						Expect(v.Series[1].Alignment.SampleIndex()).To(Equal(uint32(0)))

						Expect(v.Series[2]).To(MatchSeriesDataV[float32](70, 76))
						Expect(v.Series[2].Alignment.SampleIndex()).To(Equal(uint32(0)))

						Expect(iter.Next(iterator.AutoSpan)).To(BeFalse())
						Expect(iter.Close()).To(Succeed())
					},
				)

				It(
					"Should correctly handle mixed calculated and concrete channels across three domains",
					func(ctx SpecContext) {
						calcMixed := MustSucceed(
							creator.Create(ctx, calctestutil.Calculation{
								Handle:     "three_domain_mixed_calc",
								DataType:   telem.Float32T,
								Expression: "return three_domain_sensor * 3",
							}),
						)

						// Request both concrete and calculated channels
						iter := MustSucceed(iteratorSvc.Open(ctx, iterator.Config{
							Keys: []channel.Key{
								threeDomainDataCh.Key(),
								calcMixed.Key(),
							},
							Bounds: telem.TimeRangeMax,
						}))

						Expect(iter.SeekFirst()).To(BeTrue())
						Expect(iter.Next(iterator.AutoSpan)).To(BeTrue())

						// Verify concrete channel has original values with correct
						// alignments
						concreteV := iter.Value().Get(threeDomainDataCh.Key())
						Expect(concreteV.Series).To(HaveLen(3))
						Expect(
							concreteV.Series[0],
						).To(MatchSeriesDataV[float32](1, 2))
						Expect(
							concreteV.Series[0].Alignment,
						).To(Equal(threeDomainStretches[0]))
						Expect(
							concreteV.Series[1],
						).To(MatchSeriesDataV[float32](5, 6))
						Expect(
							concreteV.Series[1].Alignment,
						).To(Equal(threeDomainStretches[1]))
						Expect(
							concreteV.Series[2],
						).To(MatchSeriesDataV[float32](10, 11))
						Expect(
							concreteV.Series[2].Alignment,
						).To(Equal(threeDomainStretches[2]))

						// Verify calculated channel
						calcV := iter.Value().Get(calcMixed.Key())
						Expect(calcV.Series).To(HaveLen(3))
						Expect(
							calcV.Series[0],
						).To(MatchSeriesDataV[float32](3, 6))
						Expect(
							calcV.Series[0].Alignment,
						).To(Equal(threeDomainStretches[0]))
						Expect(
							calcV.Series[1],
						).To(MatchSeriesDataV[float32](15, 18))
						Expect(
							calcV.Series[1].Alignment,
						).To(Equal(threeDomainStretches[1]))
						Expect(
							calcV.Series[2],
						).To(MatchSeriesDataV[float32](30, 33))
						Expect(
							calcV.Series[2].Alignment,
						).To(Equal(threeDomainStretches[2]))

						Expect(iter.Next(iterator.AutoSpan)).To(BeFalse())
						Expect(iter.Close()).To(Succeed())
					},
				)

				It(
					"Should correctly handle large gap between domains",
					func(ctx SpecContext) {
						// Create channels specifically for this test with large time
						// gap
						gapDataCh := &channel.Channel{
							Handle:   "gap_domain_sensor",
							DataType: telem.Float32T,
						}
						channeltestutil.Create(ctx, node.DB, channelSvc, gapDataCh)
						keys := []channel.Key{gapDataCh.Key()}

						// First domain at t=1s
						writeSamples(
							ctx,
							node,
							keys,
							telem.NewSeriesSecondsTSV(1, 2, 3),
							telem.NewSeriesV[float32](1, 2, 3),
						)

						// Second domain at t=1000s (large gap)
						writeSamples(
							ctx,
							node,
							keys,
							telem.NewSeriesSecondsTSV(1000, 1001, 1002),
							telem.NewSeriesV[float32](1000, 1001, 1002),
						)
						gapStretches := readStretches(ctx, gapDataCh.Key(), 2)

						calc := MustSucceed(
							creator.Create(ctx, calctestutil.Calculation{
								Handle:     "gap_domain_calc",
								DataType:   telem.Float32T,
								Expression: "return gap_domain_sensor + 100",
							}),
						)

						iter := MustSucceed(iteratorSvc.Open(ctx, iterator.Config{
							Keys:   []channel.Key{calc.Key()},
							Bounds: telem.TimeRangeMax,
						}))

						Expect(iter.SeekFirst()).To(BeTrue())
						Expect(iter.Next(iterator.AutoSpan)).To(BeTrue())

						v := iter.Value().Get(calc.Key())
						Expect(v.Series).To(HaveLen(2))

						// Domain 0
						Expect(
							v.Series[0],
						).To(MatchSeriesDataV[float32](101, 102, 103))
						Expect(
							v.Series[0].Alignment,
						).To(Equal(gapStretches[0]))

						// Domain 1
						Expect(
							v.Series[1],
						).To(MatchSeriesDataV[float32](1100, 1101, 1102))
						Expect(
							v.Series[1].Alignment,
						).To(Equal(gapStretches[1]))

						Expect(iter.Next(iterator.AutoSpan)).To(BeFalse())
						Expect(iter.Close()).To(Succeed())
					},
				)

				It(
					"Should correctly handle multiple calculations on same source across three domains",
					func(ctx SpecContext) {
						calcDouble := MustSucceed(
							creator.Create(ctx, calctestutil.Calculation{
								Handle:     "three_domain_double",
								DataType:   telem.Float32T,
								Expression: "return three_domain_sensor * 2",
							}),
						)

						calcSquare := MustSucceed(
							creator.Create(ctx, calctestutil.Calculation{
								Handle:   "three_domain_square",
								DataType: telem.Float32T,
								Expression: "return three_domain_sensor * " +
									"three_domain_sensor",
							}),
						)

						calcPlusTen := MustSucceed(
							creator.Create(ctx, calctestutil.Calculation{
								Handle:     "three_domain_plus_ten",
								DataType:   telem.Float32T,
								Expression: "return three_domain_sensor + 10",
							}),
						)

						iter := MustSucceed(iteratorSvc.Open(ctx, iterator.Config{
							Keys: []channel.Key{
								calcDouble.Key(),
								calcSquare.Key(),
								calcPlusTen.Key(),
							},
							Bounds: telem.TimeRangeMax,
						}))

						Expect(iter.SeekFirst()).To(BeTrue())
						Expect(iter.Next(iterator.AutoSpan)).To(BeTrue())

						// Verify calcDouble: sensor * 2
						doubleV := iter.Value().Get(calcDouble.Key())
						Expect(doubleV.Series).To(HaveLen(3))
						Expect(
							doubleV.Series[0],
						).To(MatchSeriesDataV[float32](2, 4))
						Expect(
							doubleV.Series[0].Alignment,
						).To(Equal(threeDomainStretches[0]))
						Expect(
							doubleV.Series[1],
						).To(MatchSeriesDataV[float32](10, 12))
						Expect(
							doubleV.Series[1].Alignment,
						).To(Equal(threeDomainStretches[1]))
						Expect(
							doubleV.Series[2],
						).To(MatchSeriesDataV[float32](20, 22))
						Expect(
							doubleV.Series[2].Alignment,
						).To(Equal(threeDomainStretches[2]))

						// Verify calcSquare: sensor * sensor
						squareV := iter.Value().Get(calcSquare.Key())
						Expect(squareV.Series).To(HaveLen(3))
						Expect(
							squareV.Series[0],
						).To(MatchSeriesDataV[float32](1, 4))
						Expect(
							squareV.Series[0].Alignment,
						).To(Equal(threeDomainStretches[0]))
						Expect(
							squareV.Series[1],
						).To(MatchSeriesDataV[float32](25, 36))
						Expect(
							squareV.Series[1].Alignment,
						).To(Equal(threeDomainStretches[1]))
						Expect(
							squareV.Series[2],
						).To(MatchSeriesDataV[float32](100, 121))
						Expect(
							squareV.Series[2].Alignment,
						).To(Equal(threeDomainStretches[2]))

						// Verify calcPlusTen: sensor + 10
						plusTenV := iter.Value().Get(calcPlusTen.Key())
						Expect(plusTenV.Series).To(HaveLen(3))
						Expect(
							plusTenV.Series[0],
						).To(MatchSeriesDataV[float32](11, 12))
						Expect(
							plusTenV.Series[0].Alignment,
						).To(Equal(threeDomainStretches[0]))
						Expect(
							plusTenV.Series[1],
						).To(MatchSeriesDataV[float32](15, 16))
						Expect(
							plusTenV.Series[1].Alignment,
						).To(Equal(threeDomainStretches[1]))
						Expect(
							plusTenV.Series[2],
						).To(MatchSeriesDataV[float32](20, 21))
						Expect(
							plusTenV.Series[2].Alignment,
						).To(Equal(threeDomainStretches[2]))

						Expect(iter.Next(iterator.AutoSpan)).To(BeFalse())
						Expect(iter.Close()).To(Succeed())
					},
				)
			})
			It(
				"Should correctly handle interleaved channels with different clocks",
				func(ctx SpecContext) {
					// Two channels with different clocks, written by different
					// writers. The distribution framer may return the data and the
					// time of each channel in separate response frames. The
					// calculation transform merges them before passing to the
					// calculator.
					dataA := &channel.Channel{
						Handle:   "interleaved_sensor_a",
						DataType: telem.Float32T,
					}
					channeltestutil.Create(ctx, node.DB, channelSvc, dataA)
					dataB := &channel.Channel{
						Handle:   "interleaved_sensor_b",
						DataType: telem.Float32T,
					}
					channeltestutil.Create(ctx, node.DB, channelSvc, dataB)

					// Write channel A
					keysA := []channel.Key{dataA.Key()}
					clockA := writeSamples(
						ctx,
						node,
						keysA,
						telem.NewSeriesSecondsTSV(1, 2, 3),
						telem.NewSeriesV[float32](10, 20, 30),
					)

					// Write channel B, whose earlier start gives it another clock
					keysB := []channel.Key{dataB.Key()}
					clockB := writeSamples(
						ctx,
						node,
						keysB,
						telem.NewSeriesSecondsTSV(1, 2, 3),
						telem.NewSeriesV[float32](1, 2, 3),
					)
					Expect(clockB).ToNot(Equal(clockA))

					calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
						Handle:     "interleaved_calc",
						DataType:   telem.Float32T,
						Expression: "return interleaved_sensor_a + interleaved_sensor_b",
					}))

					iter := MustSucceed(iteratorSvc.Open(ctx, iterator.Config{
						Keys:   []channel.Key{calc.Key()},
						Bounds: telem.TimeRangeMax,
					}))
					Expect(iter.SeekFirst()).To(BeTrue())
					Expect(iter.Next(iterator.AutoSpan)).To(BeTrue())

					values := make([]float32, 0, 3)
					for _, s := range iter.Value().Get(calc.Key()).Series {
						values = append(values, s.Unmarshal[float32]()...)
					}
					Expect(values).To(Equal([]float32{11, 22, 33}))

					Expect(iter.Next(iterator.AutoSpan)).To(BeFalse())
					Expect(iter.Close()).To(Succeed())
				},
			)

			Describe("Uneven Writes", func() {
				type chain struct {
					a, b, sum *channel.Channel
				}
				newChain := func(ctx SpecContext, suffix string) chain {
					GinkgoHelper()
					a := &channel.Channel{
						Handle:   "uneven_a_" + suffix,
						DataType: telem.Float32T,
					}
					b := &channel.Channel{
						Handle:   "uneven_b_" + suffix,
						DataType: telem.Float32T,
					}
					channeltestutil.Create(ctx, node.DB, channelSvc, a)
					channeltestutil.Create(ctx, node.DB, channelSvc, b)
					sum := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
						Handle:     "uneven_sum_" + suffix,
						DataType:   telem.Float32T,
						Expression: "return " + a.Handle + " + " + b.Handle,
					}))
					return chain{a: a, b: b, sum: &sum}
				}
				// write commits one frame as its own domain.
				write := func(
					ctx SpecContext,
					stamps []telem.TimeStamp,
					channels []*channel.Channel,
					values ...[]float32,
				) {
					GinkgoHelper()
					keys := make(channel.Keys, len(channels))
					samples := make([]telem.Series, len(channels))
					for i, ch := range channels {
						keys[i] = ch.Key()
						samples[i] = telem.NewSeries(values[i])
					}
					writeSamples(
						ctx,
						node,
						keys,
						telem.NewSeriesSecondsTSV(stamps...),
						samples...,
					)
				}
				// read collects every series of each key that a read of keys returns,
				// in order, across spans.
				read := func(
					ctx SpecContext,
					span telem.TimeSpan,
					keys ...channel.Key,
				) map[channel.Key][]telem.Series {
					GinkgoHelper()
					iter := MustSucceed(iteratorSvc.Open(ctx, iterator.Config{
						Keys:   keys,
						Bounds: telem.TimeRangeMax,
					}))
					Expect(iter.SeekFirst()).To(BeTrue())
					out := make(map[channel.Key][]telem.Series)
					for iter.Next(span) {
						for key, s := range iter.Value().Entries() {
							out[key] = append(out[key], s)
						}
					}
					Expect(iter.Close()).To(Succeed())
					return out
				}
				writeFirstAlone := func(ctx SpecContext, c chain) {
					GinkgoHelper()
					write(
						ctx,
						[]telem.TimeStamp{1},
						[]*channel.Channel{c.a},
						[]float32{10},
					)
					write(
						ctx,
						[]telem.TimeStamp{2, 3, 4},
						[]*channel.Channel{c.a, c.b},
						[]float32{20, 30, 40},
						[]float32{2, 3, 4},
					)
				}

				writeLastAlone := func(ctx SpecContext, c chain) {
					GinkgoHelper()
					write(
						ctx,
						[]telem.TimeStamp{1, 2, 3},
						[]*channel.Channel{c.a, c.b},
						[]float32{10, 20, 30},
						[]float32{1, 2, 3},
					)
					write(
						ctx,
						[]telem.TimeStamp{4},
						[]*channel.Channel{c.a},
						[]float32{40},
					)
				}

				It("Should hold the last value across a missing first stamp", func(
					ctx SpecContext,
				) {
					c := newChain(ctx, "first")
					writeFirstAlone(ctx, c)
					out := read(ctx, iterator.AutoSpan, c.sum.Key())
					Expect(merged(out[c.sum.Key()])).To(
						MatchSeriesDataV[float32](22, 33, 44),
					)
					Expect(merged(timeOf(out, c.sum.Key()))).To(MatchSeriesData(
						telem.NewSeriesSecondsTSV(2, 3, 4),
					))
				})

				It("Should hold the last value across a missing middle stamp", func(
					ctx SpecContext,
				) {
					c := newChain(ctx, "middle")
					write(
						ctx,
						[]telem.TimeStamp{1, 2},
						[]*channel.Channel{c.a, c.b},
						[]float32{10, 20},
						[]float32{1, 2},
					)
					write(
						ctx,
						[]telem.TimeStamp{3},
						[]*channel.Channel{c.a},
						[]float32{30},
					)
					write(
						ctx,
						[]telem.TimeStamp{4, 5},
						[]*channel.Channel{c.a, c.b},
						[]float32{40, 50},
						[]float32{4, 5},
					)
					out := read(ctx, iterator.AutoSpan, c.sum.Key())
					Expect(merged(out[c.sum.Key()])).To(
						MatchSeriesDataV[float32](11, 22, 32, 44, 55),
					)
					Expect(merged(timeOf(out, c.sum.Key()))).To(MatchSeriesData(
						telem.NewSeriesSecondsTSV(1, 2, 3, 4, 5),
					))
				})

				It("Should hold the last value across a missing last stamp", func(
					ctx SpecContext,
				) {
					c := newChain(ctx, "last")
					writeLastAlone(ctx, c)
					out := read(ctx, iterator.AutoSpan, c.sum.Key())
					Expect(merged(out[c.sum.Key()])).To(
						MatchSeriesDataV[float32](11, 22, 33, 43),
					)
					Expect(merged(timeOf(out, c.sum.Key()))).To(MatchSeriesData(
						telem.NewSeriesSecondsTSV(1, 2, 3, 4),
					))
				})

				It("Should not pad from a later write of one channel alone", func(
					ctx SpecContext,
				) {
					c := newChain(ctx, "alone")
					write(
						ctx,
						[]telem.TimeStamp{1, 2, 3},
						[]*channel.Channel{c.a},
						[]float32{10, 20, 30},
					)
					writeTimedBy(
						ctx,
						node,
						c.a.Key(),
						c.b.Key(),
						telem.NewSeriesSecondsTSV(2),
						telem.NewSeriesV[float32](2),
					)
					out := read(ctx, iterator.AutoSpan, c.sum.Key())
					Expect(merged(out[c.sum.Key()])).To(
						MatchSeriesDataV[float32](22, 32),
					)
					Expect(merged(timeOf(out, c.sum.Key()))).To(MatchSeriesData(
						telem.NewSeriesSecondsTSV(2, 3),
					))
				})

				It("Should return a requested omitted channel intact", func(
					ctx SpecContext,
				) {
					c := newChain(ctx, "omitted")
					writeLastAlone(ctx, c)
					out := read(
						ctx, iterator.AutoSpan, c.sum.Key(), c.b.Key(),
					)
					Expect(merged(out[c.b.Key()])).To(
						MatchSeriesDataV[float32](1, 2, 3),
					)
					Expect(merged(out[c.sum.Key()])).To(
						MatchSeriesDataV[float32](11, 22, 33, 43),
					)
				})

				It("Should hold the last value across iterator spans", func(
					ctx SpecContext,
				) {
					c := newChain(ctx, "hold_spans")
					writeLastAlone(ctx, c)
					out := read(ctx, telem.Second, c.sum.Key())
					Expect(merged(out[c.sum.Key()])).To(
						MatchSeriesDataV[float32](11, 22, 33, 43),
					)
					Expect(merged(timeOf(out, c.sum.Key()))).To(MatchSeriesData(
						telem.NewSeriesSecondsTSV(1, 2, 3, 4),
					))
				})

				It("Should hold the last value across two omitted writes", func(
					ctx SpecContext,
				) {
					c := newChain(ctx, "twice")
					write(
						ctx,
						[]telem.TimeStamp{1, 2},
						[]*channel.Channel{c.a, c.b},
						[]float32{10, 20},
						[]float32{1, 2},
					)
					write(
						ctx,
						[]telem.TimeStamp{3},
						[]*channel.Channel{c.a},
						[]float32{30},
					)
					write(
						ctx,
						[]telem.TimeStamp{4},
						[]*channel.Channel{c.a},
						[]float32{40},
					)
					write(
						ctx,
						[]telem.TimeStamp{5},
						[]*channel.Channel{c.a, c.b},
						[]float32{50},
						[]float32{5},
					)
					out := read(ctx, iterator.AutoSpan, c.sum.Key())
					Expect(merged(out[c.sum.Key()])).To(
						MatchSeriesDataV[float32](11, 22, 32, 42, 55),
					)
					Expect(merged(timeOf(out, c.sum.Key()))).To(MatchSeriesData(
						telem.NewSeriesSecondsTSV(1, 2, 3, 4, 5),
					))
				})

				It("Should hold the last value through a nested chain", func(
					ctx SpecContext,
				) {
					c := newChain(ctx, "nested_last")
					nested := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
						Handle:     "uneven_nested_last",
						DataType:   telem.Float32T,
						Expression: "return " + c.sum.Handle + " + " + c.a.Handle,
					}))
					writeLastAlone(ctx, c)
					out := read(ctx, iterator.AutoSpan, nested.Key())
					Expect(merged(out[nested.Key()])).To(
						MatchSeriesDataV[float32](21, 42, 63, 83),
					)
					Expect(merged(timeOf(out, nested.Key()))).To(MatchSeriesData(
						telem.NewSeriesSecondsTSV(1, 2, 3, 4),
					))
				})

				It("Should align a nested chain across a missing stamp", func(
					ctx SpecContext,
				) {
					c := newChain(ctx, "nested")
					nested := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
						Handle:     "uneven_nested",
						DataType:   telem.Float32T,
						Expression: "return " + c.sum.Handle + " + " + c.a.Handle,
					}))
					writeFirstAlone(ctx, c)
					out := read(ctx, iterator.AutoSpan, nested.Key())
					Expect(merged(out[nested.Key()])).To(
						MatchSeriesDataV[float32](42, 63, 84),
					)
					Expect(merged(timeOf(out, nested.Key()))).To(MatchSeriesData(
						telem.NewSeriesSecondsTSV(2, 3, 4),
					))
				})

				It("Should align across iterator spans", func(ctx SpecContext) {
					c := newChain(ctx, "spans")
					writeFirstAlone(ctx, c)
					out := read(ctx, telem.Second, c.sum.Key())
					Expect(merged(out[c.sum.Key()])).To(
						MatchSeriesDataV[float32](22, 33, 44),
					)
					Expect(merged(timeOf(out, c.sum.Key()))).To(MatchSeriesData(
						telem.NewSeriesSecondsTSV(2, 3, 4),
					))
				})

				It("Should return a requested stored channel intact", func(
					ctx SpecContext,
				) {
					c := newChain(ctx, "stored")
					writeFirstAlone(ctx, c)
					out := read(
						ctx, iterator.AutoSpan, c.sum.Key(), c.a.Key(),
					)
					Expect(merged(out[c.a.Key()])).To(
						MatchSeriesDataV[float32](10, 20, 30, 40),
					)
					Expect(merged(out[c.sum.Key()])).To(
						MatchSeriesDataV[float32](22, 33, 44),
					)
				})
			})

			Describe("Primary Clock", func() {
				// read reads cfg forward, and returns every frame of the read merged
				// into one.
				read := func(ctx SpecContext, cfg iterator.Config) framer.Frame {
					GinkgoHelper()
					iter := MustSucceed(iteratorSvc.Open(ctx, cfg))
					Expect(iter.SeekFirst()).To(BeTrue())
					var frames []framer.Frame
					for iter.Next(iterator.AutoSpan) {
						fr := iter.Value()
						frames = append(frames, frame.Alloc(fr.Count()).Extend(fr))
					}
					Expect(iter.Close()).To(Succeed())
					return frame.Merge(frames)
				}
				// expectStamps expects fr to hold series of clock with the data of
				// stamps, one for each series of key, each with the alignment of that
				// series.
				expectStamps := func(
					fr framer.Frame,
					key, clock channel.Key,
					stamps ...telem.Series,
				) {
					GinkgoHelper()
					data := fr.Get(key).Series
					Expect(data).To(HaveLen(len(stamps)))
					time := fr.Get(clock).Series
					Expect(time).To(HaveLen(len(stamps)))
					for i, s := range data {
						Expect(s.Clock).To(Equal(uint32(clock)))
						Expect(time[i]).To(MatchSeriesData(stamps[i]))
						Expect(time[i].Alignment).To(Equal(s.Alignment))
					}
				}

				It("Should return each sample of a calculation once, timed by the "+
					"clock of its primary", func(ctx SpecContext) {
					calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
						Handle:     "clock_once",
						Expression: "return sensor_1 * 2",
					}))
					fr := read(ctx, iterator.Config{
						Keys:   []channel.Key{calc.Key()},
						Bounds: telem.TimeRangeMax,
					})
					Expect(fr.KeysSlice()).To(HaveEach(
						BeElementOf(calc.Key(), clock),
					))
					v := fr.Get(calc.Key())
					Expect(v.Series).To(HaveLen(2))
					Expect(v.Series[0]).To(MatchSeriesDataV[float32](2, 4, 6, 8, 10))
					Expect(v.Series[1]).
						To(MatchSeriesDataV[float32](12, 14, 16, 18, 20))
					Expect(v.Series[0].Alignment).To(Equal(stretches[0]))
					Expect(v.Series[1].Alignment).To(Equal(stretches[1]))
					expectStamps(
						fr,
						calc.Key(),
						clock,
						stampData.Series[0],
						stampData.Series[1],
					)
				})

				It("Should send the stored stamps of the primary's index once when "+
					"the read requests it, for samples that v0.62 stored", func(
					ctx SpecContext,
				) {
					index, old := createIndexedPair(
						ctx,
						node,
						channelSvc,
						"clock_requested_old",
					)
					for i, samples := range [][]float32{
						{1, 2, 3, 4, 5}, {6, 7, 8, 9, 10},
					} {
						stamps := stampData.Series[i]
						storeOnIndex(
							ctx,
							node,
							index,
							stamps.ValueAt[telem.TimeStamp](0),
							[]channel.Channel{index, old},
							stamps,
							telem.NewSeries(samples),
						)
					}
					calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
						Handle:     "clock_requested",
						Expression: "return clock_requested_old + 1",
					}))
					fr := read(ctx, iterator.Config{
						Keys:   []channel.Key{calc.Key(), index.Key()},
						Bounds: telem.TimeRangeMax,
					})
					Expect(fr.Get(calc.Key()).Series[0]).
						To(MatchSeriesDataV[float32](2, 3, 4, 5, 6))
					expectStamps(
						fr,
						calc.Key(),
						index.Key(),
						stampData.Series[0],
						stampData.Series[1],
					)
				})

				DescribeTable("Should read a calculation that joins another "+
					"calculation on another clock", func(
					ctx SpecContext,
					name string,
					start telem.TimeStamp,
					values [][]float32,
					stamps []telem.Series,
				) {
					keys := createSensor(ctx, name+"_slow")
					writeSamples(
						ctx,
						node,
						keys,
						telem.NewSeriesSecondsTSV(1, 2, 3, 4, 5),
						telem.NewSeriesV[float32](10, 20, 30, 40, 50),
					)
					writeSamples(
						ctx,
						node,
						keys,
						telem.NewSeriesSecondsTSV(8, 9, 10, 11, 12),
						telem.NewSeriesV[float32](80, 90, 100, 110, 120),
					)
					MustSucceed(creator.Create(ctx, calctestutil.Calculation{
						Handle:     name + "_scaled",
						Expression: "return " + name + "_slow * 2",
					}))
					primary := dataCh1.Key()
					calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
						Handle:     name,
						Expression: "return sensor_1 + " + name + "_scaled",
						Primary:    &primary,
					}))
					fr := read(ctx, iterator.Config{
						Keys:   []channel.Key{calc.Key()},
						Bounds: telem.TimeRange{Start: start, End: telem.TimeStampMax},
					})
					Expect(fr.KeysSlice()).To(HaveEach(
						BeElementOf(calc.Key(), clock),
					))
					v := fr.Get(calc.Key())
					Expect(v.Series).To(HaveLen(len(values)))
					for i, want := range values {
						Expect(v.Series[i]).To(MatchSeriesDataV(want...))
					}
					expectStamps(fr, calc.Key(), clock, stamps...)
				},
					Entry(
						"from the first sample",
						"joined_full",
						telem.TimeStamp(0),
						[][]float32{{21, 42, 63, 84, 105}, {166, 187, 208, 229, 250}},
						[]telem.Series{
							telem.NewSeriesSecondsTSV(1, 2, 3, 4, 5),
							telem.NewSeriesSecondsTSV(8, 9, 10, 11, 12),
						},
					),
					Entry(
						"from a later sample",
						"joined_later",
						telem.SecondTS*3,
						[][]float32{{63, 84, 105}, {166, 187, 208, 229, 250}},
						[]telem.Series{
							telem.NewSeriesSecondsTSV(3, 4, 5),
							telem.NewSeriesSecondsTSV(8, 9, 10, 11, 12),
						},
					),
				)

				It("Should reject a free channel with no calculation", func(
					ctx SpecContext,
				) {
					orphan := &channel.Channel{
						Handle:   "orphan_output",
						DataType: telem.Float32T,
						Virtual:  true,
						RawKey:   channel.FreeKey,
					}
					channeltestutil.Create(ctx, node.DB, channelSvc, orphan)
					Expect(iteratorSvc.Open(ctx, iterator.Config{
						Keys:   []channel.Key{orphan.Key()},
						Bounds: telem.TimeRangeMax,
					})).Error().To(MatchError(
						ContainSubstring("cannot read from free channel"),
					))
				})
			})

			Describe("Virtual Upstream Reads", func() {
				virtualErr := SatisfyAll(
					MatchError(query.ErrUnsupported),
					MatchError(
						ContainSubstring("cannot open iterator on virtual channel"),
					),
				)
				create := func(ctx SpecContext, chs ...*channel.Channel) {
					GinkgoHelper()
					for _, ch := range chs {
						channeltestutil.Create(ctx, node.DB, channelSvc, ch)
					}
				}

				It("Should reject a read of a virtual channel", func(ctx SpecContext) {
					virtual := &channel.Channel{
						Handle:   "virt_read",
						DataType: telem.Float32T,
						Virtual:  true,
					}
					create(ctx, virtual)
					Expect(iteratorSvc.Open(ctx, iterator.Config{
						Keys:   []channel.Key{virtual.Key()},
						Bounds: telem.TimeRangeMax,
					})).Error().To(SatisfyAll(
						MatchError(query.ErrUnsupported),
						MatchError(ContainSubstring(fmt.Sprintf(
							"channel <%d>: cannot open iterator on virtual channel",
							virtual.Key(),
						))),
					))
				})

				It("Should reject a calculation over a virtual channel alone", func(
					ctx SpecContext,
				) {
					create(ctx, &channel.Channel{
						Handle:   "virt_only",
						DataType: telem.Float32T,
						Virtual:  true,
					})
					calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
						Handle:     "virt_only_calc",
						DataType:   telem.Float32T,
						Expression: "return virt_only * 2",
					}))
					Expect(iteratorSvc.Open(ctx, iterator.Config{
						Keys:   []channel.Key{calc.Key()},
						Bounds: telem.TimeRangeMax,
					})).Error().To(virtualErr)
				})

				It("Should reject a calculation mixing virtual and stored inputs", func(
					ctx SpecContext,
				) {
					create(ctx, &channel.Channel{
						Handle:   "virt_mixed",
						DataType: telem.Float32T,
						Virtual:  true,
					})
					calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
						Handle:     "virt_mixed_calc",
						DataType:   telem.Float32T,
						Expression: "return sensor_1 + virt_mixed",
					}))
					Expect(iteratorSvc.Open(ctx, iterator.Config{
						Keys:   []channel.Key{calc.Key()},
						Bounds: telem.TimeRangeMax,
					})).Error().To(virtualErr)
				})

				It("Should reject a nested chain whose leaf is virtual", func(
					ctx SpecContext,
				) {
					create(ctx, &channel.Channel{
						Handle:   "virt_nested_leaf",
						DataType: telem.Float32T,
						Virtual:  true,
					})
					MustSucceed(creator.Create(ctx, calctestutil.Calculation{
						Handle:     "virt_nested_1",
						DataType:   telem.Float32T,
						Expression: "return virt_nested_leaf * 2",
					}))
					outer := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
						Handle:     "virt_nested_2",
						DataType:   telem.Float32T,
						Expression: "return virt_nested_1 + sensor_1",
					}))
					Expect(iteratorSvc.Open(ctx, iterator.Config{
						Keys:   []channel.Key{outer.Key()},
						Bounds: telem.TimeRangeMax,
					})).Error().To(virtualErr)
				})
			})
		})
	})

	Describe("Downsampling", func() {
		It("Should correctly downsample with a factor of 2", func(ctx SpecContext) {
			dataCh := &channel.Channel{
				Handle:   "downsample_sensor_2",
				DataType: telem.Float32T,
			}
			channeltestutil.Create(ctx, node.DB, channelSvc, dataCh)
			keys := []channel.Key{dataCh.Key()}
			writeSamples(
				ctx,
				node,
				keys,
				telem.NewSeriesSecondsTSV(1, 2, 3, 4, 5, 6, 7, 8),
				telem.NewSeriesV[float32](1, 2, 3, 4, 5, 6, 7, 8),
			)

			iter := MustSucceed(iteratorSvc.Open(ctx, iterator.Config{
				Keys:   keys,
				Bounds: telem.TimeRangeMax,
				Reduction: telem.Reduction{
					Variant: telem.StrideReduction{Factor: 2},
				},
			}))
			Expect(iter.SeekFirst()).To(BeTrue())
			Expect(iter.Next(iterator.AutoSpan)).To(BeTrue())

			iterValue := iter.Value()

			v := iterValue.Get(dataCh.Key())
			Expect(v.Series).To(HaveLen(1))
			Expect(v.Series[0]).To(MatchSeriesDataV[float32](1, 3, 5, 7))
			Expect(v.Series[0].AlignmentMultiple).To(Equal(uint32(2)))

			stamps := stampsOf(iterValue, dataCh.Key())
			Expect(stamps.Series).To(HaveLen(1))
			Expect(stamps.Series[0]).
				To(MatchSeriesData(telem.NewSeriesSecondsTSV(1, 3, 5, 7)))
			Expect(stamps.AlignmentBounds()).To(Equal(v.AlignmentBounds()))

			Expect(iter.Next(iterator.AutoSpan)).To(BeFalse())
			Expect(iter.Close()).To(Succeed())
		})

		DescribeTable("Should fail at stored video",
			func(ctx SpecContext, name string, declared telem.DataType) {
				ch := &channel.Channel{Handle: name, DataType: declared}
				channeltestutil.Create(ctx, node.DB, channelSvc, ch)
				keys := []channel.Key{ch.Key()}
				video := telem.Series{
					DataType: telem.VideoT,
					Data: telem.NewSeriesV(
						telem.EncodeVideoSample(telem.VideoSample{
							Codec:    telem.VideoCodecH264,
							Keyframe: true,
							Data:     []byte{1},
						}),
						telem.EncodeVideoSample(telem.VideoSample{
							Codec: telem.VideoCodecH264, Data: []byte{2},
						}),
					).Data,
				}
				writeWith(ctx, node, framer.WriterConfig{
					Keys:      keys,
					DataTypes: map[channel.Key]telem.DataType{ch.Key(): telem.VideoT},
				}, telem.NewSeriesSecondsTSV(1, 2), video)
				iter := MustSucceed(iteratorSvc.Open(ctx, iterator.Config{
					Keys:   keys,
					Bounds: telem.TimeRangeMax,
					Reduction: telem.Reduction{
						Variant: telem.StrideReduction{Factor: 2},
					},
				}))
				Expect(iter.SeekFirst()).To(BeTrue())
				Expect(iter.Next(iterator.AutoSpan)).To(BeFalse())
				Expect(iter.Close()).To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring("a stride cannot read video samples")),
				))
			},
			Entry("in a video channel", "stride_video", telem.VideoT),
			Entry("in a channel of another type", "stride_retyped", telem.Float32T),
		)

		It("Should downsample a calculation after it runs", func(ctx SpecContext) {
			dataCh := &channel.Channel{
				Handle:   "downsample_stateful_sensor",
				DataType: telem.Float32T,
			}
			channeltestutil.Create(ctx, node.DB, channelSvc, dataCh)
			keys := []channel.Key{dataCh.Key()}
			writeSamples(
				ctx,
				node,
				keys,
				telem.NewSeriesSecondsTSV(1, 2, 3, 4, 5, 6, 7, 8),
				telem.NewSeriesV[float32](1, 2, 3, 4, 5, 6, 7, 8),
			)

			total := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Handle:   "downsample_stateful_total",
				DataType: telem.Float32T,
				Expression: "total f32 $= 0\n" +
					"total = total + downsample_stateful_sensor\n" +
					"return total",
			}))

			iter := MustSucceed(iteratorSvc.Open(ctx, iterator.Config{
				Keys:   []channel.Key{total.Key()},
				Bounds: telem.TimeRangeMax,
				Reduction: telem.Reduction{
					Variant: telem.StrideReduction{Factor: 2},
				},
			}))
			Expect(iter.SeekFirst()).To(BeTrue())
			Expect(iter.Next(iterator.AutoSpan)).To(BeTrue())
			v := iter.Value().Get(total.Key())
			Expect(v.Series).To(HaveLen(1))
			// The running sum over every sample is 1, 3, 6, 10, 15, 21, 28, 36. Summing
			// a strided input would instead give 1, 4, 9, 16.
			Expect(v.Series[0]).To(MatchSeriesDataV[float32](1, 6, 15, 28))
			Expect(iter.Close()).To(Succeed())
		})

		It("Should correctly downsample with a factor of 3", func(ctx SpecContext) {
			dataCh := &channel.Channel{
				Handle:   "downsample_sensor_3",
				DataType: telem.Float32T,
			}
			channeltestutil.Create(ctx, node.DB, channelSvc, dataCh)
			keys := []channel.Key{dataCh.Key()}
			writeSamples(
				ctx,
				node,
				keys,
				telem.NewSeriesSecondsTSV(1, 2, 3, 4, 5, 6, 7, 8, 9),
				telem.NewSeriesV[float32](1, 2, 3, 4, 5, 6, 7, 8, 9),
			)

			iter := MustSucceed(iteratorSvc.Open(ctx, iterator.Config{
				Keys:   keys,
				Bounds: telem.TimeRangeMax,
				Reduction: telem.Reduction{
					Variant: telem.StrideReduction{Factor: 3},
				},
			}))
			Expect(iter.SeekFirst()).To(BeTrue())
			Expect(iter.Next(iterator.AutoSpan)).To(BeTrue())

			iterValue := iter.Value()

			stamps := stampsOf(iterValue, dataCh.Key())
			Expect(stamps.Series).To(HaveLen(1))
			Expect(stamps.Series[0]).
				To(MatchSeriesData(telem.NewSeriesSecondsTSV(1, 4, 7)))

			v := iterValue.Get(dataCh.Key())
			Expect(v.Series).To(HaveLen(1))
			Expect(v.Series[0]).To(MatchSeriesDataV[float32](1, 4, 7))

			Expect(iter.Next(iterator.AutoSpan)).To(BeFalse())
			Expect(iter.Close()).To(Succeed())
		})
		DescribeTable(
			"Should keep the samples of a late channel that the channel on its clock keeps",
			func(ctx SpecContext, suffix string, calculated bool) {
				dataCh := &channel.Channel{
					Handle:   "late_downsample_sensor_" + suffix,
					DataType: telem.Float32T,
				}
				channeltestutil.Create(ctx, node.DB, channelSvc, dataCh)
				full := &channel.Channel{
					Handle:   "full_downsample_sensor_" + suffix,
					DataType: telem.Float32T,
				}
				channeltestutil.Create(ctx, node.DB, channelSvc, full)
				writeSamples(
					ctx,
					node,
					channel.Keys{full.Key()},
					telem.NewSeriesSecondsTSV(1, 2, 3, 4, 5, 6, 7, 8),
					telem.NewSeriesV[float32](1, 2, 3, 4, 5, 6, 7, 8),
				)
				// The late channel starts at the fourth sample of the full one.
				writeTimedBy(
					ctx,
					node,
					full.Key(),
					dataCh.Key(),
					telem.NewSeriesSecondsTSV(4, 5, 6, 7, 8),
					telem.NewSeriesV[float32](4, 5, 6, 7, 8),
				)
				keys := []channel.Key{full.Key(), dataCh.Key()}
				var calc channel.Channel
				if calculated {
					calc = MustSucceed(creator.Create(ctx, calctestutil.Calculation{
						Handle:     "late_downsample_calc_" + suffix,
						DataType:   telem.Float32T,
						Expression: "return " + dataCh.Handle + " * 2",
					}))
					keys = append(keys, calc.Key())
				}
				iter := MustSucceed(iteratorSvc.Open(ctx, iterator.Config{
					Keys:   keys,
					Bounds: telem.TimeRangeMax,
					Reduction: telem.Reduction{
						Variant: telem.StrideReduction{Factor: 2},
					},
				}))
				Expect(iter.SeekFirst()).To(BeTrue())
				Expect(iter.Next(iterator.AutoSpan)).To(BeTrue())
				v := iter.Value()
				Expect(v.Get(full.Key()).Series[0]).
					To(MatchSeriesDataV[float32](1, 3, 5, 7))
				Expect(stampsOf(v, full.Key()).Series[0]).
					To(MatchSeriesData(telem.NewSeriesSecondsTSV(1, 3, 5, 7)))
				data := v.Get(dataCh.Key()).Series[0]
				Expect(data).To(MatchSeriesDataV[float32](5, 7))
				Expect(data.AlignmentMultiple).To(Equal(uint32(2)))
				Expect(v.Get(full.Key()).AlignmentBounds().Upper).
					To(Equal(data.AlignmentBounds().Upper))
				if calculated {
					doubled := v.Get(calc.Key()).Series[0]
					Expect(doubled).To(MatchSeriesDataV[float32](10, 14))
					Expect(doubled.AlignmentBounds()).To(Equal(data.AlignmentBounds()))
				}
				Expect(iter.Close()).To(Succeed())
			},
			Entry("Without a calculation", "plain", false),
			Entry("With a calculation", "calculated", true),
		)
		DescribeTable(
			"Should not downsample when factor is 0 or 1",
			func(ctx SpecContext, factor uint32) {
				suffix := strconv.FormatUint(uint64(factor), 10)
				dataCh := &channel.Channel{
					Handle:   "downsample_sensor" + suffix,
					DataType: telem.Float32T,
				}
				channeltestutil.Create(ctx, node.DB, channelSvc, dataCh)
				keys := []channel.Key{dataCh.Key()}
				writeSamples(
					ctx,
					node,
					keys,
					telem.NewSeriesSecondsTSV(1, 2, 3, 4),
					telem.NewSeriesV[float32](1, 2, 3, 4),
				)

				iter := MustSucceed(iteratorSvc.Open(ctx, iterator.Config{
					Keys:   keys,
					Bounds: telem.TimeRangeMax,
					Reduction: telem.Reduction{
						Variant: telem.StrideReduction{Factor: factor},
					},
				}))
				Expect(iter.SeekFirst()).To(BeTrue())
				Expect(iter.Next(iterator.AutoSpan)).To(BeTrue())
				v := iter.Value().Get(dataCh.Key())
				Expect(v.Series).To(HaveLen(1))
				Expect(v.Series[0]).To(MatchSeriesDataV[float32](1, 2, 3, 4))
				Expect(iter.Close()).To(Succeed())
			},
			Entry("factor is 0", uint32(0)),
			Entry("factor is 1", uint32(1)),
		)

		DescribeTable(
			"Should reduce each side of a data type change in its own type, in time "+
				"order, when the read also runs a calculation",
			func(ctx SpecContext, name string, after, want telem.Series) {
				retyped := &channel.Channel{
					Handle:   name + "_retyped",
					DataType: telem.Float32T,
				}
				channeltestutil.Create(ctx, node.DB, channelSvc, retyped)
				other := &channel.Channel{
					Handle:   name + "_other",
					DataType: telem.Float32T,
				}
				channeltestutil.Create(ctx, node.DB, channelSvc, other)
				keys := []channel.Key{retyped.Key(), other.Key()}
				write := func(stamps, samples, others telem.Series) {
					GinkgoHelper()
					writeWith(ctx, node, framer.WriterConfig{
						Keys: keys,
						DataTypes: map[channel.Key]telem.DataType{
							retyped.Key(): samples.DataType,
						},
					}, stamps, samples, others)
				}
				write(
					telem.NewSeriesSecondsTSV(1, 2, 3, 4, 5, 6),
					telem.NewSeriesV[float32](1, 2, 3, 4, 5, 7),
					telem.NewSeriesV[float32](1, 2, 3, 4, 5, 6),
				)
				write(
					telem.NewSeriesSecondsTSV(7, 8),
					after,
					telem.NewSeriesV[float32](7, 8),
				)
				calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Handle:     name + "_output",
					DataType:   telem.Float32T,
					Expression: "return " + name + "_other",
				}))
				// The 8 stamps give 2 groups of 4. The change is inside the second
				// group.
				iter := MustSucceed(iteratorSvc.Open(ctx, iterator.Config{
					Keys:   []channel.Key{retyped.Key(), calc.Key()},
					Bounds: telem.SecondTS.Range(9 * telem.SecondTS),
					Reduction: telem.Reduction{Variant: telem.LimitReduction{
						Aggregation: telem.AggregationAverage,
						PointLimit:  2,
					}},
				}))
				Expect(iter.SeekFirst()).To(BeTrue())
				Expect(iter.Next(iterator.AutoSpan)).To(BeTrue())
				got := iter.Value().Get(retyped.Key()).Series
				Expect(iter.Error()).To(Succeed())
				Expect(got).To(HaveLen(2))
				Expect(got[0]).To(MatchSeriesDataV[float32](2.5, 6))
				Expect(got[1]).To(MatchSeriesData(want))
				Expect(iter.Close()).To(Succeed())
			},
			Entry("to a type of another density",
				"retyped_wide",
				telem.NewSeriesV(10.0, 20),
				telem.NewSeriesV(15.0),
			),
			Entry("to a type of the same density",
				"retyped_same",
				telem.NewSeriesV[int32](10, 20),
				telem.NewSeriesV[int32](15),
			),
			Entry("to text",
				"retyped_text",
				telem.NewSeriesV("a", "bb"),
				telem.NewSeriesV("a", "bb"),
			),
		)

		It(
			"Should reduce each side of a change of unit in its own groups when the read "+
				"also runs a calculation",
			func(ctx SpecContext) {
				relabeled := &channel.Channel{
					Handle:   "unit_change",
					DataType: telem.Float32T,
				}
				channeltestutil.Create(ctx, node.DB, channelSvc, relabeled)
				other := &channel.Channel{
					Handle:   "unit_other",
					DataType: telem.Float32T,
				}
				channeltestutil.Create(ctx, node.DB, channelSvc, other)
				keys := []cesium.ChannelKey{
					uint32(relabeled.Key()), uint32(other.Key()),
				}
				write := func(unit uint16, stamps, samples telem.Series) {
					GinkgoHelper()
					w := MustSucceed(
						node.Storage.TS.OpenWriter(ctx, cesium.WriterConfig{
							Groups: []cesium.Group{{Keys: keys}},
							Start:  stamps.ValueAt[telem.TimeStamp](0),
							Types: map[cesium.ChannelKey]telem.DataType{
								keys[0]: telem.Float32T,
								keys[1]: telem.Float32T,
							},
							Units: map[cesium.ChannelKey]uint16{keys[0]: unit},
						}),
					)
					MustSucceed2(w.Write(ctx, telem.MultiFrame(
						append([]cesium.ChannelKey{w.Clocks()[0]}, keys...),
						[]telem.Series{stamps, samples, samples},
					), nil))
					MustSucceed2(w.Commit(ctx, nil))
					Expect(w.Close(ctx)).To(Succeed())
				}
				write(
					0,
					telem.NewSeriesSecondsTSV(1, 2, 3, 4, 5, 6),
					telem.NewSeriesV[float32](1, 2, 3, 4, 5, 7),
				)
				write(
					1,
					telem.NewSeriesSecondsTSV(7, 8),
					telem.NewSeriesV[float32](10, 20),
				)
				calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Handle:     "unit_output",
					DataType:   telem.Float32T,
					Expression: "return unit_other",
				}))
				// The 8 stamps give 2 groups of 4. The change is inside the second
				// group.
				iter := MustSucceed(iteratorSvc.Open(ctx, iterator.Config{
					Keys:   []channel.Key{relabeled.Key(), calc.Key()},
					Bounds: telem.SecondTS.Range(9 * telem.SecondTS),
					Reduction: telem.Reduction{Variant: telem.LimitReduction{
						Aggregation: telem.AggregationAverage,
						PointLimit:  2,
					}},
				}))
				Expect(iter.SeekFirst()).To(BeTrue())
				Expect(iter.Next(iterator.AutoSpan)).To(BeTrue())
				got := iter.Value()
				Expect(iter.Error()).To(Succeed())
				Expect(got.Get(relabeled.Key()).Series).To(HaveExactElements(
					SatisfyAll(
						MatchSeriesDataV[float32](2.5, 6), HaveField("Unit", BeZero()),
					),
					SatisfyAll(
						MatchSeriesDataV[float32](
							15,
						),
						HaveField("Unit", Equal(uint16(1))),
					),
				))
				// A channel with one unit keeps the group that the sessions share.
				Expect(merged(got.Get(calc.Key()).Series)).
					To(MatchSeriesDataV[float32](2.5, 10.5))
				Expect(iter.Close()).To(Succeed())
			},
		)

		It(
			"Should correctly combine downsampling with calculations",
			func(ctx SpecContext) {
				dataCh1 := &channel.Channel{
					Handle:   "downsample_calc_sensor1",
					DataType: telem.Float32T,
				}
				channeltestutil.Create(ctx, node.DB, channelSvc, dataCh1)
				dataCh2 := &channel.Channel{
					Handle:   "downsample_calc_sensor2",
					DataType: telem.Float32T,
				}
				channeltestutil.Create(ctx, node.DB, channelSvc, dataCh2)

				calculation := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Handle:     "downsample_calc_output",
					DataType:   telem.Float32T,
					Expression: "return downsample_calc_sensor1 + downsample_calc_sensor2",
				}))

				keys := []channel.Key{dataCh1.Key(), dataCh2.Key()}
				writeSamples(
					ctx,
					node,
					keys,
					telem.NewSeriesSecondsTSV(1, 2, 3, 4, 5, 6, 7, 8),
					telem.NewSeriesV[float32](1, 2, 3, 4, 5, 6, 7, 8),
					telem.NewSeriesV[float32](1, 2, 3, 4, 5, 6, 7, 8),
				)

				iter := MustSucceed(iteratorSvc.Open(ctx, iterator.Config{
					Keys: []channel.Key{
						calculation.Key(),
					},
					Bounds: telem.TimeRangeMax,
					Reduction: telem.Reduction{
						Variant: telem.StrideReduction{Factor: 2},
					},
				}))
				Expect(iter.SeekFirst()).To(BeTrue())
				Expect(iter.Next(iterator.AutoSpan)).To(BeTrue())

				// sensor1 + sensor2 = [2, 4, 6, 8, 10, 12, 14, 16]
				// downsampled by 2 = [2, 6, 10, 14]
				v := iter.Value().Get(calculation.Key())
				Expect(v.Series).To(HaveLen(1))
				Expect(v.Series[0]).To(MatchSeriesDataV[float32](2, 6, 10, 14))

				Expect(iter.Next(iterator.AutoSpan)).To(BeFalse())
				Expect(iter.Close()).To(Succeed())
			},
		)

		It(
			"Should correctly downsample across multiple domains",
			func(ctx SpecContext) {
				dataCh := &channel.Channel{
					Handle:   "downsample_multi_sensor",
					DataType: telem.Float32T,
				}
				channeltestutil.Create(ctx, node.DB, channelSvc, dataCh)
				keys := []channel.Key{dataCh.Key()}

				// First domain
				writeSamples(
					ctx,
					node,
					keys,
					telem.NewSeriesSecondsTSV(1, 2, 3, 4),
					telem.NewSeriesV[float32](1, 2, 3, 4),
				)

				// Second domain
				writeSamples(
					ctx,
					node,
					keys,
					telem.NewSeriesSecondsTSV(10, 11, 12, 13),
					telem.NewSeriesV[float32](10, 11, 12, 13),
				)

				iter := MustSucceed(iteratorSvc.Open(ctx, iterator.Config{
					Keys:   keys,
					Bounds: telem.TimeRangeMax,
					Reduction: telem.Reduction{
						Variant: telem.StrideReduction{Factor: 2},
					},
				}))
				Expect(iter.SeekFirst()).To(BeTrue())
				Expect(iter.Next(iterator.AutoSpan)).To(BeTrue())

				v := iter.Value().Get(dataCh.Key())
				Expect(v.Series).To(HaveLen(2))
				// Domain 0: [1, 2, 3, 4] downsampled by 2 = [1, 3]
				Expect(v.Series[0]).To(MatchSeriesDataV[float32](1, 3))
				// Domain 1: [10, 11, 12, 13] downsampled by 2 = [10, 12]
				Expect(v.Series[1]).To(MatchSeriesDataV[float32](10, 12))

				Expect(iter.Next(iterator.AutoSpan)).To(BeFalse())
				Expect(iter.Close()).To(Succeed())
			},
		)
	})

	Describe("Aggregation", func() {
		var (
			// sensorClock is the clock of sensorCh.
			sensorClock channel.Key
			sensorCh    *channel.Channel
			bounds      = telem.SecondTS.Range(101 * telem.SecondTS)
		)
		// createSensor creates the aggregate_sensor channel on node, and writes the
		// values 1 through 100 to it. It returns the channel and its clock.
		createSensor := func(
			ctx SpecContext,
			node testutil.Node,
			svc *channel.Service,
		) (sensor *channel.Channel, clock channel.Key) {
			GinkgoHelper()
			sensor = &channel.Channel{
				Handle:   "aggregate_sensor",
				DataType: telem.Float32T,
			}
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Create(ctx, sensor)
			})).To(Succeed())
			stamps := make([]telem.TimeStamp, 100)
			values := make([]float32, 100)
			for i := range 100 {
				stamps[i] = telem.TimeStamp(i+1) * telem.SecondTS
				values[i] = float32(i + 1)
			}
			keys := []channel.Key{sensor.Key()}
			clock = writeSamples(
				ctx,
				node,
				keys,
				telem.NewSeries(stamps),
				telem.NewSeries(values),
			)
			return sensor, clock
		}
		BeforeAll(func(ctx SpecContext) {
			ShouldNotLeakGoroutines()
			sensorCh, sensorClock = createSensor(ctx, node, channelSvc)
		})

		// read reads cfg with svc in one Next and returns the resulting frame.
		read := func(
			ctx SpecContext,
			svc *iterator.Service,
			cfg iterator.Config,
		) framer.Frame {
			GinkgoHelper()
			iter := MustSucceed(svc.Open(ctx, cfg))
			Expect(iter.SeekFirst()).To(BeTrue())
			Expect(iter.Next(telem.TimeSpanMax)).To(BeTrue())
			fr := iter.Value()
			Expect(iter.Close()).To(Succeed())
			return fr
		}

		aggregated := func(keys ...channel.Key) iterator.Config {
			return iterator.Config{
				Keys:   keys,
				Bounds: bounds,
				Reduction: telem.Reduction{Variant: telem.LimitReduction{
					Aggregation: telem.AggregationMinMax,
					PointLimit:  10,
				}},
			}
		}

		// groupEnds returns the first and last of each group of size values of v.
		groupEnds := func(v []float32, size int) []float32 {
			var out []float32
			for i := 0; i < len(v); i += size {
				out = append(out, v[i], v[min(i+size, len(v))-1])
			}
			return out
		}

		ramp := func(scale float32) []float32 {
			v := make([]float32, 100)
			for i := range v {
				v[i] = float32(i+1) * scale
			}
			return v
		}

		DescribeTable("Config validation",
			func(ctx SpecContext, cfg iterator.Config, message string) {
				cfg.Keys = []channel.Key{sensorCh.Key()}
				Expect(iteratorSvc.Open(ctx, cfg)).Error().
					To(MatchError(ContainSubstring(message)))
			},
			Entry(
				"a limit without a point limit",
				iterator.Config{Reduction: telem.Reduction{
					Variant: telem.LimitReduction{Aggregation: telem.AggregationMinMax},
				}},
				"point_limit: must be greater than or equal to 1",
			),
			Entry(
				"an unknown aggregation",
				iterator.Config{Reduction: telem.Reduction{
					Variant: telem.LimitReduction{
						Aggregation: "median",
						PointLimit:  10,
					},
				}},
				"aggregation: invalid aggregation: median",
			),
			Entry(
				"a limit without an aggregation",
				iterator.Config{Reduction: telem.Reduction{
					Variant: telem.LimitReduction{PointLimit: 10},
				}},
				"aggregation: invalid aggregation: ",
			),
		)

		// decode decodes a reduction from JSON, as a client request does.
		decode := func(data string) telem.Reduction {
			GinkgoHelper()
			var r telem.Reduction
			Expect(json.Unmarshal([]byte(data), &r)).To(Succeed())
			return r
		}

		It("Should reduce to min and max when a decoded limit omits the aggregation",
			func(ctx SpecContext) {
				v := read(ctx, iteratorSvc, iterator.Config{
					Keys:      []channel.Key{sensorCh.Key()},
					Bounds:    bounds,
					Reduction: decode(`{"variant":"limit","point_limit":10}`),
				}).Get(sensorCh.Key())
				Expect(v.Series).To(HaveLen(1))
				Expect(v.Series[0].Unmarshal[float32]()).
					To(Equal(groupEnds(ramp(1), 20)))
			},
		)

		It("Should reject a decoded limit with an explicit empty aggregation",
			func(ctx SpecContext) {
				Expect(iteratorSvc.Open(ctx, iterator.Config{
					Keys:   []channel.Key{sensorCh.Key()},
					Bounds: bounds,
					Reduction: decode(
						`{"variant":"limit","point_limit":10,"aggregation":""}`,
					),
				})).Error().To(MatchError(ContainSubstring("invalid aggregation")))
			},
		)

		It("Should reduce concrete channels in storage", func(ctx SpecContext) {
			fr := read(ctx, iteratorSvc, aggregated(sensorCh.Key()))
			v := fr.Get(sensorCh.Key())
			Expect(v.Series).To(HaveLen(1))
			Expect(v.Series[0].Unmarshal[float32]()).To(Equal(groupEnds(ramp(1), 20)))
			Expect(v.Series[0].AlignmentMultiple).To(Equal(uint32(10)))
			stamps := stampsOf(fr, sensorCh.Key())
			Expect(stamps.Series[0].AlignmentBounds()).
				To(Equal(v.Series[0].AlignmentBounds()))
		})

		It("Should reduce a calculation over the groups of its inputs", func(
			ctx SpecContext,
		) {
			calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Handle:     "aggregate_doubled",
				DataType:   telem.Float32T,
				Expression: "return aggregate_sensor * 2",
			}))
			fr := read(ctx, iteratorSvc, aggregated(calc.Key()))
			v := fr.Get(calc.Key())
			Expect(v.Series).To(HaveLen(1))
			Expect(v.Series[0].Unmarshal[float32]()).To(Equal(groupEnds(ramp(2), 20)))
			Expect(v.Series[0].AlignmentMultiple).To(Equal(uint32(10)))
			stamps := stampsOf(fr, calc.Key())
			Expect(stamps.Series).To(HaveLen(1))
			Expect(stamps.Series[0].AlignmentBounds()).
				To(Equal(v.Series[0].AlignmentBounds()))
			Expect(stamps.Series[0].Unmarshal[telem.TimeStamp]()[:2]).
				To(Equal([]telem.TimeStamp{telem.SecondTS, 20 * telem.SecondTS}))
		})

		It(
			"Should reduce the time of a channel over the groups of its data",
			func(
				ctx SpecContext,
			) {
				fr := read(ctx, iteratorSvc, aggregated(sensorCh.Key()))
				Expect(fr.KeysSlice()).To(ConsistOf(sensorClock, sensorCh.Key()))
				v := fr.Get(sensorCh.Key()).Series[0]
				stamps := fr.Get(sensorClock).Series[0]
				Expect(stamps.AlignmentBounds()).To(Equal(v.AlignmentBounds()))
				Expect(stamps.AlignmentMultiple).To(Equal(v.AlignmentMultiple))
				Expect(stamps.Unmarshal[telem.TimeStamp]()[:2]).
					To(Equal([]telem.TimeStamp{telem.SecondTS, 20 * telem.SecondTS}))
			},
		)

		It("Should reduce the time of a calculation read alone", func(ctx SpecContext) {
			calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Handle:     "aggregate_timed",
				Expression: "return aggregate_sensor * 4",
			}))
			fr := read(ctx, iteratorSvc, aggregated(calc.Key()))
			Expect(fr.KeysSlice()).To(ConsistOf(calc.Key(), sensorClock))
			v := fr.Get(calc.Key()).Series[0]
			stamps := stampsOf(fr, calc.Key()).Series[0]
			Expect(v.Clock).To(Equal(uint32(sensorClock)))
			Expect(stamps.AlignmentBounds()).To(Equal(v.AlignmentBounds()))
			Expect(stamps.Unmarshal[telem.TimeStamp]()[:2]).
				To(Equal([]telem.TimeStamp{telem.SecondTS, 20 * telem.SecondTS}))
		})

		It(
			"Should reduce concrete channels read with a calculation as storage does",
			func(
				ctx SpecContext,
			) {
				calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Handle:     "aggregate_negated",
					DataType:   telem.Float32T,
					Expression: "return -aggregate_sensor",
				}))
				alone := read(
					ctx,
					iteratorSvc,
					aggregated(sensorCh.Key()),
				)
				mixed := read(
					ctx,
					iteratorSvc,
					aggregated(calc.Key(), sensorCh.Key()),
				)
				Expect(mixed.Get(sensorCh.Key()).Series).To(HaveLen(1))
				Expect(mixed.Get(sensorCh.Key()).Series[0]).
					To(MatchSeries(alone.Get(sensorCh.Key()).Series[0]))
				Expect(mixed.TimeOf(sensorCh.Key()).Series).To(HaveLen(1))
				Expect(mixed.TimeOf(sensorCh.Key()).Series[0]).
					To(MatchSeries(alone.TimeOf(sensorCh.Key()).Series[0]))
			},
		)

		It("Should reduce a cut group with a calculation as storage does", func(
			ctx SpecContext,
		) {
			cut := &channel.Channel{
				Handle:   "aggregate_cut",
				DataType: telem.Float32T,
			}
			channeltestutil.Create(ctx, node.DB, channelSvc, cut)
			stamps := make([]telem.TimeStamp, 100)
			for i := range stamps {
				stamps[i] = telem.TimeStamp(i+1) * telem.SecondTS
			}
			full := &channel.Channel{Handle: "aggregate_full", DataType: telem.Float32T}
			channeltestutil.Create(ctx, node.DB, channelSvc, full)
			write := func(start int, s telem.Series) {
				GinkgoHelper()
				writeTimedBy(
					ctx,
					node,
					full.Key(),
					cut.Key(),
					telem.NewSeries(stamps[start:start+int(s.Len())]),
					s,
				)
			}
			writeSamples(
				ctx,
				node,
				channel.Keys{full.Key()},
				telem.NewSeries(stamps),
				telem.NewSeries(ramp(1)),
			)
			// Groups hold 20 samples, so the second write cuts the group at 40.
			v := ramp(1)
			v[45], v[55] = 500, -500
			write(0, telem.NewSeries(v[:50]))
			write(50, telem.NewSeries(v[50:]))
			calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Handle:     "aggregate_cut_doubled",
				DataType:   telem.Float32T,
				Expression: "return aggregate_cut * 2",
			}))
			points := []float32{1, 20, 21, 40, 500, -500, 61, 80, 81, 100}
			expected := telem.NewSeries(points).Data
			alone := read(ctx, iteratorSvc, aggregated(cut.Key())).Get(cut.Key())
			Expect(DataOf(alone)).To(Equal(expected))
			mixed := read(
				ctx,
				iteratorSvc,
				aggregated(calc.Key(), cut.Key()),
			).Get(cut.Key())
			Expect(DataOf(mixed)).To(Equal(expected))
		})

		It("Should reduce a stateful calculation after it runs", func(
			ctx SpecContext,
		) {
			calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Handle:   "aggregate_total",
				DataType: telem.Float32T,
				Expression: "total f32 $= 0\n" +
					"total = total + aggregate_sensor\n" +
					"return total",
			}))
			totals := make([]float32, 100)
			var sum float32
			for i := range totals {
				sum += float32(i + 1)
				totals[i] = sum
			}
			v := read(ctx, iteratorSvc, aggregated(calc.Key())).Get(calc.Key())
			Expect(v.Series).To(HaveLen(1))
			Expect(v.Series[0].Unmarshal[float32]()).To(Equal(groupEnds(totals, 20)))
		})

		It(
			"Should size the groups of a calculation by the inputs that its outputs count",
			func(
				ctx SpecContext,
			) {
				slow := &channel.Channel{
					Handle:   "aggregate_slow",
					DataType: telem.Float32T,
				}
				channeltestutil.Create(ctx, node.DB, channelSvc, slow)
				stamps := make([]telem.TimeStamp, 20)
				for i := range stamps {
					stamps[i] = telem.TimeStamp(5*(i+1)) * telem.SecondTS
				}
				keys := []channel.Key{slow.Key()}
				writeSamples(
					ctx,
					node,
					keys,
					telem.NewSeries(stamps),
					telem.NewSeries(make([]float32, 20)),
				)
				calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Handle:     "aggregate_fast_plus_slow",
					DataType:   telem.Float32T,
					Expression: "return aggregate_sensor + aggregate_slow",
				}))
				v := read(ctx, iteratorSvc, aggregated(calc.Key())).Get(calc.Key())
				sensor := read(ctx, iteratorSvc, aggregated(sensorCh.Key())).
					Get(sensorCh.Key())
				values := make([]float32, 0, v.Len())
				for i, s := range v.Series {
					// A stamp with a sample of both inputs steps the number by 2, so
					// the 96 outputs take 115 numbers. A group holds 20 for the 100
					// samples of one input and 4 for the 20 of the other. The last one
					// holds 19 of them in 2 points.
					want := sensor.Series[0].Multiple() + 2
					if i == len(v.Series)-1 {
						want = 9
					}
					Expect(s.Multiple()).To(Equal(want))
					values = append(values, s.Unmarshal[float32]()...)
				}
				// The calculation gives no output before the first slow sample at 5 s.
				Expect(values[0]).To(BeEquivalentTo(5))
				Expect(values[len(values)-1]).To(BeEquivalentTo(100))
				Expect(len(values)).To(BeNumerically("<", 20))
				Expect(v.Series[0].AlignmentMultiple).To(Equal(uint32(12)))
			},
		)

		It(
			"Should size the groups of a constant by the busiest of its reset channels",
			func(ctx SpecContext) {
				createReset := func(name string, count int) channel.Key {
					GinkgoHelper()
					reset := &channel.Channel{Name: name, DataType: telem.BooleanT}
					channeltestutil.Create(ctx, node.DB, channelSvc, reset)
					stamps := make([]telem.TimeStamp, count)
					for i := range stamps {
						stamps[i] = telem.TimeStamp(i+1) * telem.SecondTS
					}
					writeSamples(
						ctx,
						node,
						channel.Keys{reset.Key()},
						telem.NewSeries(stamps),
						telem.NewSeriesV(make([]bool, count)...),
					)
					return reset.Key()
				}
				busy := calculation.Window{
					Reset: new(createReset("aggregate_reset_busy", 100)),
				}
				quiet := calculation.Window{
					Reset: new(createReset("aggregate_reset_quiet", 20)),
				}
				calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Handle:     "aggregate_constant",
					Expression: "return 5.0",
					Operations: []calculation.Operation{
						{Variant: calculation.MaxOperation{Window: busy}},
						{Variant: calculation.MinOperation{Window: quiet}},
					},
				}))
				cfg := aggregated(calc.Key())
				cfg.Reduction = telem.Reduction{Variant: telem.LimitReduction{
					Aggregation: telem.AggregationAverage,
					PointLimit:  10,
				}}
				v := read(ctx, iteratorSvc, cfg).Get(calc.Key())
				Expect(v.Series).To(HaveLen(1))
				Expect(v.Series[0]).To(MatchSeriesDataV(5.0))
				// A group holds 10 for the 100 samples of one reset channel, and would
				// hold 2 for the 20 of the other.
				Expect(v.Series[0].AlignmentMultiple).To(Equal(uint32(10)))
			},
		)

		Describe("Chunks", func() {
			// Chunks reads from its own Core, whose storage sends a fixed-span read in
			// chunks of 7 samples per channel.
			var (
				node        testutil.Node
				iteratorSvc *iterator.Service
				channelSvc  *channel.Service
				creator     calctestutil.Creator
			)
			BeforeAll(func(ctx SpecContext) {
				ShouldNotLeakGoroutines()
				kv := DeferClose(memkv.New())
				store := &storage.Layer{
					KV:   kv,
					Gorp: gorp.Wrap(kv),
					TS: DeferCloseContext(MustSucceed(cesium.Open(
						ctx,
						"",
						cesium.WithFS(xfs.NewMem()),
						cesium.WithChunkSize(14),
						cesium.WithClockKeys(newClockKeys()),
					))),
				}
				StartRun(store.Run)
				node = testutil.NewNode(ctx, distribution.LayerConfig{Storage: store})
				var calcSvc *calculation.Service
				iteratorSvc, channelSvc, calcSvc = openServices(ctx, node)
				creator = calctestutil.Creator{
					DB:          node.DB,
					Channel:     channelSvc,
					Calculation: calcSvc,
				}
				createSensor(ctx, node, channelSvc)
			})
			// values returns the samples of every series in m, in order.
			values := func(m telem.MultiSeries) []float32 {
				out := make([]float32, 0, m.Len())
				for _, s := range m.Series {
					out = append(out, s.Unmarshal[float32]()...)
				}
				return out
			}

			It("Should reduce a calculation read in chunks to exact groups", func(
				ctx SpecContext,
			) {
				calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Handle:     "aggregate_tripled",
					DataType:   telem.Float32T,
					Expression: "return aggregate_sensor * 3",
				}))
				// A calculation steps its inputs in chunks of ChunkSize samples.
				cfg := aggregated(calc.Key())
				cfg.ChunkSize = 7
				fr := read(ctx, iteratorSvc, cfg)
				v := fr.Get(calc.Key())
				Expect(values(v)).To(Equal(groupEnds(ramp(3), 20)))
				Expect(stampsOf(fr, calc.Key()).AlignmentBounds()).
					To(Equal(v.AlignmentBounds()))
				// The Line joins only series whose time ranges do not overlap.
				for _, m := range []telem.MultiSeries{v, stampsOf(fr, calc.Key())} {
					Expect(len(m.Series)).To(BeNumerically(">", 1))
					for k := 1; k < len(m.Series); k++ {
						Expect(m.Series[k].TimeRange.Start).
							To(Equal(m.Series[k-1].TimeRange.End))
					}
				}
			})

			It("Should read a reduced calculation with AutoSpan in one reply", func(
				ctx SpecContext,
			) {
				calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Handle:     "aggregate_quadrupled",
					DataType:   telem.Float32T,
					Expression: "return aggregate_sensor * 4",
				}))
				cfg := aggregated(calc.Key())
				cfg.ChunkSize = 7
				iter := MustSucceed(iteratorSvc.Open(ctx, cfg))
				Expect(iter.SeekFirst()).To(BeTrue())
				Expect(iter.Next(iterator.AutoSpan)).To(BeTrue())
				Expect(values(iter.Value().Get(calc.Key()))).
					To(Equal(groupEnds(ramp(4), 20)))
				Expect(iter.Next(iterator.AutoSpan)).To(BeFalse())
				Expect(iter.Close()).To(Succeed())
			})

			It("Should reduce Prev with AutoSpan to the groups of Next", func(
				ctx SpecContext,
			) {
				calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Handle:     "aggregate_septupled",
					DataType:   telem.Float32T,
					Expression: "return aggregate_sensor * 7",
				}))
				cfg := aggregated(calc.Key())
				cfg.ChunkSize = 7
				type group struct {
					alignment telem.Alignment
					multiple  uint32
					values    []float32
				}
				// groups returns the alignment, alignment multiple, and samples of each
				// series in m.
				groups := func(m telem.MultiSeries) []group {
					out := make([]group, len(m.Series))
					for i, s := range m.Series {
						out[i] = group{
							alignment: s.Alignment,
							multiple:  s.AlignmentMultiple,
							values:    s.Unmarshal[float32](),
						}
					}
					return out
				}
				forward := MustSucceed(iteratorSvc.Open(ctx, cfg))
				Expect(forward.SeekFirst()).To(BeTrue())
				Expect(forward.Next(iterator.AutoSpan)).To(BeTrue())
				next := forward.Value().Get(calc.Key())
				Expect(forward.Close()).To(Succeed())
				backward := MustSucceed(iteratorSvc.Open(ctx, cfg))
				Expect(backward.SeekLast()).To(BeTrue())
				Expect(backward.Prev(iterator.AutoSpan)).To(BeTrue())
				prev := backward.Value().Get(calc.Key())
				Expect(backward.Prev(iterator.AutoSpan)).To(BeFalse())
				Expect(backward.Close()).To(Succeed())
				Expect(values(prev)).To(Equal(groupEnds(ramp(7), 20)))
				Expect(groups(prev)).To(Equal(groups(next)))
			})

			Describe("Of a text input", func() {
				// Each text takes 44 bytes or more, so a chunk of storage holds the
				// bytes of two.
				const samples = 30
				var (
					calc channel.Channel
					want []float32
				)
				BeforeAll(func(ctx SpecContext) {
					ShouldNotLeakGoroutines()
					text := &channel.Channel{
						Handle:   "chunk_text",
						DataType: telem.StringT,
					}
					channeltestutil.Create(ctx, node.DB, channelSvc, text)
					number := &channel.Channel{
						Handle:   "chunk_number",
						DataType: telem.Float32T,
					}
					channeltestutil.Create(ctx, node.DB, channelSvc, number)
					var (
						stamps  = make([]telem.TimeStamp, samples)
						texts   = make([]string, samples)
						numbers = make([]float32, samples)
					)
					want = make([]float32, samples)
					for i := range samples {
						stamps[i] = telem.TimeStamp(i+1) * telem.SecondTS
						texts[i] = strings.Repeat("a", 40+i%5)
						numbers[i] = float32(1_000 * i)
						want[i] = numbers[i] + float32(len(texts[i]))
					}
					keys := []channel.Key{text.Key(), number.Key()}
					writeSamples(
						ctx,
						node,
						keys,
						telem.NewSeries(stamps),
						telem.NewSeries(texts),
						telem.NewSeries(numbers),
					)
					calc = MustSucceed(creator.Create(ctx, calctestutil.Calculation{
						Handle:     "chunk_text_length",
						DataType:   telem.Float32T,
						Expression: "return f32(len(chunk_text)) + chunk_number",
					}))
				})

				DescribeTable(
					"Should give each sample once when bytes end the chunks",
					func(ctx SpecContext, span telem.TimeSpan, prev bool) {
						iter := MustSucceed(iteratorSvc.Open(ctx, iterator.Config{
							Keys: channel.Keys{calc.Key()},
							Bounds: telem.SecondTS.Range(
								(samples + 1) * telem.SecondTS,
							),
							ChunkSize: 7,
						}))
						seek, move := iter.SeekFirst, iter.Next
						if prev {
							seek, move = iter.SeekLast, iter.Prev
						}
						Expect(seek()).To(BeTrue())
						var got []float32
						for move(span) {
							v := values(iter.Value().Get(calc.Key()))
							if prev {
								got = append(v, got...)
							} else {
								got = append(got, v...)
							}
							Expect(len(got)).To(BeNumerically("<=", samples))
						}
						Expect(iter.Close()).To(Succeed())
						Expect(got).To(Equal(want))
					},
					Entry("Next, auto span", iterator.AutoSpan, false),
					Entry("Prev, auto span", iterator.AutoSpan, true),
					Entry("Next, all", telem.TimeSpanMax, false),
					Entry("Next, 9 seconds", 9*telem.Second, false),
					Entry("Prev, 9 seconds", 9*telem.Second, true),
				)
			})

			It("Should clip the groups of Prev with a fixed span at its edges", func(
				ctx SpecContext,
			) {
				calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Handle:     "aggregate_octupled",
					DataType:   telem.Float32T,
					Expression: "return aggregate_sensor * 8",
				}))
				iter := MustSucceed(iteratorSvc.Open(ctx, aggregated(calc.Key())))
				Expect(iter.SeekLast()).To(BeTrue())
				Expect(iter.Prev(30 * telem.Second)).To(BeTrue())
				v := ramp(8)
				Expect(values(iter.Value().Get(calc.Key()))).
					To(Equal([]float32{v[70], v[79], v[80], v[99]}))
				Expect(iter.Close()).To(Succeed())
			})

			It("Should keep each group inside its domain when read in chunks", func(
				ctx SpecContext,
			) {
				sensor := &channel.Channel{
					Handle:   "aggregate_split",
					DataType: telem.Float32T,
				}
				channeltestutil.Create(ctx, node.DB, channelSvc, sensor)
				keys := []channel.Key{sensor.Key()}
				// The second half starts 1.75 steps after the first ends, so it
				// starts a new stretch.
				stamps := make([]telem.TimeStamp, 100)
				for i := range stamps {
					stamps[i] = telem.TimeStamp(i+1) * telem.SecondTS
					if i >= 50 {
						stamps[i] += 750 * telem.MillisecondTS
					}
				}
				all := ramp(1)
				for _, half := range [][2]int{{0, 50}, {50, 100}} {
					writeSamples(
						ctx,
						node,
						keys,
						telem.NewSeries(stamps[half[0]:half[1]]),
						telem.NewSeries(all[half[0]:half[1]]),
					)
				}
				calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Handle:     "aggregate_split_doubled",
					DataType:   telem.Float32T,
					Expression: "return aggregate_split * 2",
				}))
				v := read(ctx, iteratorSvc, aggregated(calc.Key())).Get(calc.Key())
				doubled := ramp(2)
				Expect(values(v)).To(Equal(append(
					groupEnds(doubled[:50], 20),
					groupEnds(doubled[50:], 20)...,
				)))
			})

			It("Should keep the stride of a calculation read in chunks", func(
				ctx SpecContext,
			) {
				calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Handle:     "aggregate_quintupled",
					DataType:   telem.Float32T,
					Expression: "return aggregate_sensor * 5",
				}))
				fr := read(ctx, iteratorSvc, iterator.Config{
					Keys:   []channel.Key{calc.Key()},
					Bounds: bounds,
					Reduction: telem.Reduction{
						Variant: telem.StrideReduction{Factor: 3},
					},
				})
				var expected []float32
				for i := 0; i < 100; i += 3 {
					expected = append(expected, float32(i+1)*5)
				}
				Expect(values(fr.Get(calc.Key()))).To(Equal(expected))
			})
		})

		It("Should resize groups when the bounds change", func(ctx SpecContext) {
			calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Handle:     "aggregate_halved",
				DataType:   telem.Float32T,
				Expression: "return aggregate_sensor / 2",
			}))
			iter := MustSucceed(iteratorSvc.Open(ctx, aggregated(calc.Key())))
			Expect(iter.SetBounds(telem.SecondTS.Range(51 * telem.SecondTS))).
				To(BeTrue())
			Expect(iter.SeekFirst()).To(BeTrue())
			Expect(iter.Next(telem.TimeSpanMax)).To(BeTrue())
			v := iter.Value().Get(calc.Key())
			Expect(v.Series).To(HaveLen(1))
			Expect(v.Series[0].Unmarshal[float32]()).
				To(Equal(groupEnds(ramp(0.5)[:50], 10)))
			Expect(iter.Close()).To(Succeed())
		})
	})
})

var _ = Describe("Close", func() {
	It("Should reject every call after Close", func(ctx SpecContext) {
		node := testutil.NewNode(ctx)
		iteratorSvc, channelSvc, _ := openServices(ctx, node)
		ch := &channel.Channel{Handle: "Scott", DataType: telem.Float32T}
		channeltestutil.Create(ctx, node.DB, channelSvc, ch)
		iter := MustSucceed(iteratorSvc.Open(ctx, iterator.Config{
			Keys:   []channel.Key{ch.Key()},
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

// errStoreRead is the error of each read that a readFailDB fails.
var errStoreRead = errors.New("store read failed")

// readFailDB counts the reads of a key-value store, and fails each read after the first
// limit ones. It fails none while limit is negative.
type readFailDB struct {
	kv.DB
	reads, limit atomic.Int64
}

func (d *readFailDB) fail() bool {
	n, limit := d.reads.Add(1), d.limit.Load()
	return limit >= 0 && n > limit
}

func (d *readFailDB) Get(key []byte, opts ...any) ([]byte, io.Closer, error) {
	if d.fail() {
		return nil, nil, errStoreRead
	}
	return d.DB.Get(key, opts...)
}

func (d *readFailDB) OpenIterator(opts kv.IteratorOptions) (kv.Iterator, error) {
	if d.fail() {
		return nil, errStoreRead
	}
	return d.DB.OpenIterator(opts)
}

var _ = Describe("Read failure", func() {
	var (
		faulty      *FaultyFS
		db          *readFailDB
		iteratorSvc *iterator.Service
		channelSvc  *channel.Service
		creator     calctestutil.Creator
		node        testutil.Node
	)
	BeforeEach(func(ctx SpecContext) {
		faulty = WrapFaultyFS(xfs.NewMem())
		db = &readFailDB{DB: DeferClose(memkv.New())}
		db.limit.Store(-1)
		store := &storage.Layer{
			KV:   db,
			Gorp: gorp.Wrap(db),
			TS: DeferCloseContext(
				MustSucceed(cesium.Open(
					ctx,
					"",
					cesium.WithFS(faulty),
					cesium.WithClockKeys(newClockKeys()),
				)),
			),
		}
		StartRun(store.Run)
		node = testutil.NewNode(ctx, distribution.LayerConfig{Storage: store})
		var calcSvc *calculation.Service
		iteratorSvc, channelSvc, calcSvc = openServices(ctx, node)
		creator = calctestutil.Creator{
			DB:          node.DB,
			Channel:     channelSvc,
			Calculation: calcSvc,
		}
	})

	It("Should return the read error from Close", func(ctx SpecContext) {
		ch := &channel.Channel{Handle: "Shackleton", DataType: telem.Float32T}
		channeltestutil.Create(ctx, node.DB, channelSvc, ch)
		writeSamples(
			ctx,
			node,
			channel.Keys{ch.Key()},
			telem.NewSeriesSecondsTSV(1, 2, 3),
			telem.NewSeriesV[float32](1, 2, 3),
		)

		iter := MustSucceed(iteratorSvc.Open(ctx, iterator.Config{
			Keys:   []channel.Key{ch.Key()},
			Bounds: telem.TimeRangeMax,
		}))
		Expect(iter.SeekFirst()).To(BeTrue())
		faulty.SetOptions(WithFailReadAt())
		Expect(iter.Next(iterator.AutoSpan)).To(BeFalse())
		Expect(iter.Close()).To(MatchError(ContainSubstring(ErrFault.Error())))
		Expect(iter.Close()).To(Succeed())
	})

	It("Should turn a panic of the stored half into its error", func(
		ctx SpecContext,
	) {
		sensor := &channel.Channel{Handle: "nansen_sensor", DataType: telem.Float32T}
		channeltestutil.Create(ctx, node.DB, channelSvc, sensor)
		writeSamples(
			ctx,
			node,
			channel.Keys{sensor.Key()},
			telem.NewSeriesSecondsTSV(1, 2, 3),
			telem.NewSeriesV[float32](1, 2, 3),
		)
		calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
			Handle:     "nansen_doubled",
			DataType:   telem.Float32T,
			Expression: "return nansen_sensor * 2",
		}))
		iter := MustSucceed(iteratorSvc.Open(ctx, iterator.Config{
			Keys:   []channel.Key{sensor.Key(), calc.Key()},
			Bounds: telem.TimeRangeMax,
		}))
		Expect(iter.SeekFirst()).To(BeTrue())
		// The stored half reads first, so the one panic is its own. The read of the
		// calculation fails after it.
		var broke atomic.Bool
		faulty.SetOptions(WithFailWhere(FaultOpReadAt, func(string) bool {
			if broke.CompareAndSwap(false, true) {
				panic("the disk broke")
			}
			return true
		}))
		Expect(iter.Next(iterator.AutoSpan)).To(BeFalse())
		Expect(iter.Error()).To(MatchError(ContainSubstring("the disk broke")))
		Expect(iter.Close()).To(MatchError(ContainSubstring("the disk broke")))
	})

	It("Should clear the read error of a calculation on a seek", func(ctx SpecContext) {
		sensor := &channel.Channel{
			Handle:   "scott_sensor",
			DataType: telem.Float32T,
		}
		channeltestutil.Create(ctx, node.DB, channelSvc, sensor)
		keys := []channel.Key{sensor.Key()}
		writeSamples(
			ctx,
			node,
			keys,
			telem.NewSeriesSecondsTSV(1, 2, 3),
			telem.NewSeriesV[float32](1, 2, 3),
		)
		calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
			Handle:     "scott_doubled",
			DataType:   telem.Float32T,
			Expression: "return scott_sensor * 2",
		}))
		iter := MustSucceed(iteratorSvc.Open(ctx, iterator.Config{
			Keys:   []channel.Key{calc.Key()},
			Bounds: telem.TimeRangeMax,
		}))
		Expect(iter.SeekFirst()).To(BeTrue())
		faulty.SetOptions(WithFailReadAt())
		Expect(iter.Next(iterator.AutoSpan)).To(BeFalse())
		faulty.SetOptions()
		Expect(iter.SeekFirst()).To(BeTrue())
		Expect(iter.Error()).To(Succeed())
		Expect(iter.Next(iterator.AutoSpan)).To(BeTrue())
		Expect(iter.Value().Get(calc.Key()).Series[0]).
			To(MatchSeriesDataV[float32](2, 4, 6))
		Expect(iter.SeekFirst()).To(BeTrue())
		faulty.SetOptions(WithFailReadAt())
		Expect(iter.Next(iterator.AutoSpan)).To(BeFalse())
		faulty.SetOptions()
		Expect(iter.SetBounds(telem.TimeRangeMax)).To(BeTrue())
		Expect(iter.Error()).To(Succeed())
		Expect(iter.Close()).To(Succeed())
	})

	It("Should keep the read error of a calculation until a seek", func(
		ctx SpecContext,
	) {
		sensor := &channel.Channel{
			Handle:   "amundsen_sensor",
			DataType: telem.Float32T,
		}
		channeltestutil.Create(ctx, node.DB, channelSvc, sensor)
		keys := []channel.Key{sensor.Key()}
		writeSamples(
			ctx,
			node,
			keys,
			telem.NewSeriesSecondsTSV(1, 2, 3),
			telem.NewSeriesV[float32](1, 2, 3),
		)
		calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
			Handle:     "amundsen_doubled",
			DataType:   telem.Float32T,
			Expression: "return amundsen_sensor * 2",
		}))
		iter := MustSucceed(iteratorSvc.Open(ctx, iterator.Config{
			Keys:   []channel.Key{calc.Key()},
			Bounds: telem.TimeRangeMax,
		}))
		Expect(iter.SeekFirst()).To(BeTrue())
		faulty.SetOptions(WithFailReadAt())
		Expect(iter.Next(iterator.AutoSpan)).To(BeFalse())
		faulty.SetOptions()
		Expect(iter.Next(iterator.AutoSpan)).To(BeFalse())
		Expect(iter.Prev(iterator.AutoSpan)).To(BeFalse())
		Expect(iter.Error()).To(MatchError(ContainSubstring(ErrFault.Error())))
		Expect(iter.SeekGE(telem.SecondTS)).To(BeTrue())
		Expect(iter.Error()).To(Succeed())
		Expect(iter.Next(iterator.AutoSpan)).To(BeTrue())
		Expect(iter.Value().Get(calc.Key()).Series[0]).
			To(MatchSeriesDataV[float32](2, 4, 6))
		Expect(iter.Close()).To(Succeed())
	})

	It("Should fail the open of a calculation at each read that the key-value store "+
		"fails", func(ctx SpecContext) {
		ch := &channel.Channel{Handle: "wilkins_sensor", DataType: telem.Float32T}
		channeltestutil.Create(ctx, node.DB, channelSvc, ch)
		calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
			Handle:     "wilkins_doubled",
			DataType:   telem.Float32T,
			Expression: "return wilkins_sensor * 2",
		}))
		n := int64(0)
		for ; ; n++ {
			db.reads.Store(0)
			db.limit.Store(n)
			iter, err := iteratorSvc.Open(ctx, iterator.Config{
				Keys:   []channel.Key{calc.Key()},
				Bounds: telem.TimeRangeMax,
			})
			db.limit.Store(-1)
			if db.reads.Load() <= n {
				Expect(err).ToNot(HaveOccurred())
				Expect(iter.Close()).To(Succeed())
				break
			}
			Expect(err).To(MatchError(errStoreRead))
		}
		Expect(n).To(BeNumerically(">", 0))
	})

	It("Should fail the open or the first read of a calculation at each read that "+
		"storage fails", func(ctx SpecContext) {
		for i, name := range []string{"storm_fast", "storm_slow"} {
			ch := &channel.Channel{Handle: name, DataType: telem.Float32T}
			channeltestutil.Create(ctx, node.DB, channelSvc, ch)
			writeSamples(
				ctx,
				node,
				channel.Keys{ch.Key()},
				telem.NewSeriesSecondsTSV(
					telem.TimeStamp(1+i), telem.TimeStamp(3+i), telem.TimeStamp(5+i),
				),
				telem.NewSeriesV[float32](1, 2, 3),
			)
		}
		MustSucceed(creator.Create(ctx, calctestutil.Calculation{
			Handle:     "storm_doubled",
			DataType:   telem.Float32T,
			Expression: "return storm_slow * 2",
		}))
		sum := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
			Handle:     "storm_sum",
			DataType:   telem.Float32T,
			Expression: "return storm_fast + storm_doubled",
		}))
		// read opens an iterator and reads from 5 s on with storage that fails after n
		// reads. It returns the error of the read and whether storage failed.
		read := func(n int) (err error, failed bool) {
			reads := 0
			faulty.SetOptions(WithFailWhere(FaultOpReadAt, func(string) bool {
				reads++
				return reads > n
			}))
			defer func() { failed = reads > n }()
			defer faulty.SetOptions()
			iter, err := iteratorSvc.Open(ctx, iterator.Config{
				Keys:   []channel.Key{sum.Key()},
				Bounds: telem.TimeRangeMax,
				Reduction: telem.Reduction{Variant: telem.LimitReduction{
					Aggregation: telem.AggregationDecimate,
					PointLimit:  2,
				}},
			})
			if err != nil {
				return err, false
			}
			if iter.SeekGE(5 * telem.SecondTS) {
				iter.Next(iterator.AutoSpan)
			}
			return iter.Close(), false
		}
		n := 0
		for ; ; n++ {
			err, failed := read(n)
			if !failed {
				Expect(err).ToNot(HaveOccurred())
				break
			}
			Expect(err).To(MatchError(ContainSubstring(ErrFault.Error())))
		}
		Expect(n).To(BeNumerically(">", 0))
	})

	Describe("Latest", func() {
		// create creates the channel name, and writes its second as its value each
		// second from 1 s to last.
		create := func(ctx SpecContext, name string, last int) {
			GinkgoHelper()
			data := channel.Channel{
				Handle: name, DataType: telem.Float32T,
			}
			channeltestutil.Create(ctx, node.DB, channelSvc, &data)
			stamps, values := make([]telem.TimeStamp, last), make([]float32, last)
			for i := range last {
				stamps[i] = telem.TimeStamp(i+1) * telem.SecondTS
				values[i] = float32(i + 1)
			}
			keys := []channel.Key{data.Key()}
			writeSamples(
				ctx,
				node,
				keys,
				telem.NewSeries(stamps),
				telem.NewSeries(values),
			)
		}
		// calculate creates the calculation name of expression.
		calculate := func(
			ctx SpecContext,
			name, expression string,
			operations ...calculation.Operation,
		) channel.Key {
			GinkgoHelper()
			return MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Handle:     name,
				Expression: "return " + expression,
				Operations: operations,
			})).Key()
		}

		It("Should give the values after a chunk that storage cannot read, and its "+
			"error on the next step back", func(ctx SpecContext) {
			create(ctx, "byrd", 40)
			// The window gives fewer values than it takes samples, so the read goes
			// back past the first chunk.
			calc := calculate(ctx, "byrd_average", "byrd", calculation.Operation{
				Variant: calculation.AvgOperation{
					Duration: new(4 * telem.Second),
				},
			})
			// latest reads back once with storage that fails after n reads. It returns
			// the ack and whether storage failed.
			latest := func(n int) (iter *iterator.Iterator, ok, failed bool) {
				GinkgoHelper()
				iter = MustSucceed(iteratorSvc.Open(ctx, iterator.Config{
					Keys:      []channel.Key{calc},
					Bounds:    telem.TimeRangeMax,
					ChunkSize: 5,
				}))
				Expect(iter.SeekLast()).To(BeTrue())
				reads := 0
				faulty.SetOptions(WithFailWhere(FaultOpReadAt, func(string) bool {
					reads++
					return reads > n
				}))
				ok = iter.Prev(iterator.AutoSpan)
				faulty.SetOptions()
				return iter, ok, reads > n
			}
			late := -1
			for n := 0; ; n++ {
				iter, ok, failed := latest(n)
				if !failed {
					Expect(ok).To(BeTrue())
					Expect(iter.Close()).To(Succeed())
					break
				}
				if ok {
					late = n
					Expect(iter.Value().Get(calc).Series).ToNot(BeEmpty())
					Expect(iter.Error()).To(Succeed())
					Expect(iter.Close()).To(Succeed())
					continue
				}
				Expect(iter.Error()).
					To(MatchError(ContainSubstring(ErrFault.Error())))
				Expect(iter.SeekLast()).To(BeTrue())
				Expect(iter.Close()).To(Succeed())
			}
			Expect(late).To(BeNumerically(">", 0))
			iter, ok, _ := latest(late)
			Expect(ok).To(BeTrue())
			Expect(iter.Prev(iterator.AutoSpan)).To(BeFalse())
			Expect(iter.Error()).To(MatchError(ContainSubstring(ErrFault.Error())))
			Expect(iter.SeekLast()).To(BeTrue())
			Expect(iter.Prev(iterator.AutoSpan)).To(BeTrue())
			Expect(iter.Close()).To(Succeed())
		})

		It("Should give the newest values when storage fails to read the first stamp "+
			"of an input", func(ctx SpecContext) {
			create(ctx, "mertz", 40)
			calc := calculate(ctx, "mertz_double", "mertz * 2")
			iter := MustSucceed(iteratorSvc.Open(ctx, iterator.Config{
				Keys:      []channel.Key{calc},
				Bounds:    telem.TimeRangeMax,
				ChunkSize: 5,
			}))
			Expect(iter.SeekLast()).To(BeTrue())
			// A read back starts with the first stamp of each input.
			reads := 0
			faulty.SetOptions(WithFailWhere(FaultOpReadAt, func(string) bool {
				reads++
				return reads == 1
			}))
			ok := iter.Prev(iterator.AutoSpan)
			faulty.SetOptions()
			Expect(reads).To(BeNumerically(">", 1))
			Expect(ok).To(BeTrue())
			Expect(iter.Value().Get(calc).Series[0]).
				To(MatchSeriesDataV[float32](72, 74, 76, 78, 80))
			Expect(iter.Close()).To(Succeed())
		})

		It("Should clear the read error of two calculations on a seek", func(
			ctx SpecContext,
		) {
			create(ctx, "ross", 40)
			iter := MustSucceed(iteratorSvc.Open(ctx, iterator.Config{
				Keys: []channel.Key{
					calculate(ctx, "ross_double", "ross * 2"),
					calculate(ctx, "ross_triple", "ross * 3"),
				},
				Bounds:    telem.TimeRangeMax,
				ChunkSize: 5,
			}))
			Expect(iter.SeekLast()).To(BeTrue())
			faulty.SetOptions(WithFailReadAt())
			Expect(iter.Prev(iterator.AutoSpan)).To(BeFalse())
			faulty.SetOptions()
			Expect(iter.Error()).To(MatchError(ContainSubstring(ErrFault.Error())))
			Expect(iter.SeekLast()).To(BeTrue())
			Expect(iter.Error()).To(Succeed())
			Expect(iter.Close()).To(Succeed())
		})

		It("Should stop reading storage when its context ends", func(ctx SpecContext) {
			create(ctx, "mawson_fast", 40)
			create(ctx, "mawson_slow", 3)
			calc := calculate(ctx, "mawson", "mawson_fast + mawson_slow")
			// count returns how many times a latest read reads storage when its context
			// ends at read stop.
			count := func(stop int) int {
				GinkgoHelper()
				stream := MustSucceed(iteratorSvc.NewStream(ctx, iterator.Config{
					Keys:      []channel.Key{calc},
					Bounds:    telem.TimeRangeMax,
					ChunkSize: 1,
				}))
				sCtx, cancel := signal.WithCancel(ctx)
				req := confluence.NewStream[iterator.Request]()
				res := confluence.NewStream[iterator.Response]()
				stream.InFrom(req)
				stream.OutTo(res)
				stream.Flow(sCtx, confluence.CloseOutputInletsOnExit())
				pipeline := framer.IteratorPipeline{
					Requests:  req,
					Responses: res,
					Shutdown:  cancel,
					WaitGroup: sCtx,
				}
				discard := func(iterator.Response) error { return nil }
				Expect(pipeline.Exec(
					iterator.Request{Command: iterator.CommandSeekLast}, discard,
				).Ack).To(BeTrue())
				reads := 0
				faulty.SetOptions(WithFailWhere(FaultOpReadAt, func(string) bool {
					if reads++; reads == stop {
						cancel()
					}
					return false
				}))
				ack := pipeline.Exec(iterator.Request{
					Command: iterator.CommandPrev, Span: iterator.AutoSpan,
				}, discard).Ack
				faulty.SetOptions()
				Expect(ack).To(Equal(stop == 0))
				if stop == 0 {
					Expect(pipeline.Close()).To(Succeed())
				} else {
					Expect(pipeline.Close()).To(MatchError(context.Canceled))
				}
				return reads
			}
			Expect(count(1)).To(BeNumerically("<", count(0)))
		})
	})

	It("Should release the channels it read when sizing groups fails", func(
		ctx SpecContext,
	) {
		sensor := &channel.Channel{
			Handle:   "amundsen_sensor",
			DataType: telem.Float32T,
		}
		channeltestutil.Create(ctx, node.DB, channelSvc, sensor)
		keys := []channel.Key{sensor.Key()}
		writeSamples(
			ctx,
			node,
			keys,
			telem.NewSeriesSecondsTSV(1, 2, 3),
			telem.NewSeriesV[float32](1, 2, 3),
		)
		calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
			Handle:     "amundsen_doubled",
			DataType:   telem.Float32T,
			Expression: "return amundsen_sensor * 2",
		}))

		faulty.SetOptions(WithFailReadAt())
		Expect(iteratorSvc.Open(ctx, iterator.Config{
			Keys:   []channel.Key{calc.Key()},
			Bounds: telem.TimeRangeMax,
			Reduction: telem.Reduction{Variant: telem.LimitReduction{
				Aggregation: telem.AggregationMinMax,
				PointLimit:  2,
			}},
		})).Error().To(MatchError(ContainSubstring(ErrFault.Error())))
		faulty.SetOptions()
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return channeltestutil.Delete(ctx, channelSvc, tx, keys...)
		})).To(Succeed())
	})
})
