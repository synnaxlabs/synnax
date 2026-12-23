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
	"encoding/json/v2"
	"fmt"
	"strconv"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	distnode "github.com/synnaxlabs/synnax/pkg/distribution/node"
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
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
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
		Framer:  node.Framer,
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
		It("Should set the clock of each series to its channel's index", func(
			ctx SpecContext,
		) {
			idx := &channel.Channel{
				Name:     "clock_index",
				DataType: telem.TimestampT,
				IsIndex:  true,
			}
			channeltestutil.Create(ctx, node.DB, channelSvc, idx)
			data := &channel.Channel{
				Name:       "clock_data",
				DataType:   telem.Float32T,
				LocalIndex: idx.LocalKey,
			}
			channeltestutil.Create(ctx, node.DB, channelSvc, data)
			keys := channel.Keys{idx.Key(), data.Key()}
			w := MustSucceed(node.Framer.OpenWriter(ctx, framer.WriterConfig{
				Start:          telem.SecondTS,
				Keys:           keys,
				ControlSubject: testSubject,
			}))
			Expect(w.Write(frame.NewMulti(keys, []telem.Series{
				telem.NewSeriesSecondsTSV(1, 2),
				telem.NewSeriesV[float32](1, 2),
			}))).To(BeTrue())
			Expect(w.Close()).To(Succeed())
			iter := MustSucceed(iteratorSvc.Open(ctx, iterator.Config{
				Keys:   keys,
				Bounds: telem.TimeRangeMax,
			}))
			Expect(iter.SeekFirst()).To(BeTrue())
			Expect(iter.Next(iterator.AutoSpan)).To(BeTrue())
			for _, key := range keys {
				Expect(iter.Value().Frame.Get(key).Series[0].Clock).
					To(Equal(uint32(idx.Key())))
			}
			Expect(iter.Close()).To(Succeed())
		})

		Describe("Time", func() {
			var (
				idx  *channel.Channel
				data *channel.Channel
			)
			BeforeAll(func(ctx SpecContext) {
				ShouldNotLeakGoroutines()
				idx = &channel.Channel{
					Name:     "time_index",
					DataType: telem.TimestampT,
					IsIndex:  true,
				}
				channeltestutil.Create(ctx, node.DB, channelSvc, idx)
				data = &channel.Channel{
					Name:       "time_data",
					DataType:   telem.Float32T,
					LocalIndex: idx.LocalKey,
				}
				channeltestutil.Create(ctx, node.DB, channelSvc, data)
				keys := channel.Keys{idx.Key(), data.Key()}
				w := MustSucceed(node.Framer.OpenWriter(ctx, framer.WriterConfig{
					Start:          telem.SecondTS,
					Keys:           keys,
					ControlSubject: testSubject,
				}))
				Expect(w.Write(frame.NewMulti(keys, []telem.Series{
					telem.NewSeriesSecondsTSV(1, 2, 3),
					telem.NewSeriesV[float32](1, 2, 3),
				}))).To(BeTrue())
				Expect(w.Close()).To(Succeed())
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
					Expect(fr.KeysSlice()).To(ConsistOf(idx.Key(), data.Key()))
					stamps := fr.Get(idx.Key()).Series[0]
					values := fr.Get(data.Key()).Series[0]
					Expect(stamps).To(MatchSeriesDataV[telem.TimeStamp](
						telem.SecondTS, 2*telem.SecondTS, 3*telem.SecondTS,
					))
					Expect(stamps.Clock).To(Equal(uint32(idx.Key())))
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

			It("Should read the time once when the read also requests the index", func(
				ctx SpecContext,
			) {
				fr := read(ctx, iterator.Config{
					Keys:        channel.Keys{data.Key(), idx.Key()},
					UntimedKeys: channel.Keys{data.Key()},
				})
				Expect(fr.KeysSlice()).To(ConsistOf(idx.Key(), data.Key()))
				Expect(read(ctx, iterator.Config{
					Keys: channel.Keys{data.Key(), idx.Key()},
				}).Count()).To(Equal(2))
			})

			It("Should refuse an untimed key that the read does not request", func(
				ctx SpecContext,
			) {
				Expect(iteratorSvc.Open(ctx, iterator.Config{
					Keys:        channel.Keys{data.Key()},
					Bounds:      telem.TimeRangeMax,
					UntimedKeys: channel.Keys{idx.Key()},
				})).Error().To(MatchError(fmt.Sprintf(
					"untimed_keys: channel %d is not requested",
					idx.Key(),
				)))
			})
		})

		It("Should read written frames correctly", func(ctx SpecContext) {
			ch := &channel.Channel{
				Name:     "Matt",
				DataType: telem.TimestampT,
				IsIndex:  true,
			}
			channeltestutil.Create(ctx, node.DB, channelSvc, ch)
			w := MustSucceed(node.Framer.OpenWriter(ctx, framer.WriterConfig{
				Start:          telem.SecondTS,
				Keys:           []channel.Key{ch.Key()},
				ControlSubject: testSubject,
			}))
			fr := frame.NewUnary(ch.Key(), telem.NewSeriesSecondsTSV(1, 2, 3))
			Expect(w.Write(fr)).To(BeTrue())
			Expect(w.Close()).To(Succeed())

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
				ch := &channel.Channel{
					Name:     "canceled",
					DataType: telem.TimestampT,
					IsIndex:  true,
				}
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
				indexCh *channel.Channel
				idxData telem.MultiSeries
				dataCh1 *channel.Channel
				dataCh2 *channel.Channel
				// stretches holds the alignment of each stretch of indexCh.
				stretches []telem.Alignment
			)
			createIndexed := func(
				ctx SpecContext,
				indexName, dataName string,
			) []channel.Key {
				GinkgoHelper()
				idx := &channel.Channel{
					Name:     indexName,
					DataType: telem.TimestampT,
					IsIndex:  true,
				}
				channeltestutil.Create(ctx, node.DB, channelSvc, idx)
				data := &channel.Channel{
					Name:       dataName,
					DataType:   telem.Float32T,
					LocalIndex: idx.LocalKey,
				}
				channeltestutil.Create(ctx, node.DB, channelSvc, data)
				return []channel.Key{idx.Key(), data.Key()}
			}
			writeSession := func(
				ctx SpecContext,
				keys []channel.Key,
				start telem.TimeStamp,
				series ...telem.Series,
			) {
				GinkgoHelper()
				w := MustSucceed(node.Framer.OpenWriter(ctx, framer.WriterConfig{
					Start:            start,
					Keys:             keys,
					EnableAutoCommit: new(true),
					ControlSubject:   testSubject,
				}))
				Expect(w.Write(frame.NewMulti(keys, series))).To(BeTrue())
				Expect(w.Close()).To(Succeed())
			}
			// readStretches reads the index channel idx and returns the alignment of
			// each of its stretches. Each stretch starts at sample index 0, and its
			// domain number is above the one of the stretch before it.
			readStretches := func(
				ctx SpecContext,
				idx channel.Key,
				count int,
			) []telem.Alignment {
				GinkgoHelper()
				iter := MustSucceed(iteratorSvc.Open(ctx, iterator.Config{
					Keys:   []channel.Key{idx},
					Bounds: telem.TimeRangeMax,
				}))
				Expect(iter.SeekFirst()).To(BeTrue())
				Expect(iter.Next(iterator.AutoSpan)).To(BeTrue())
				series := iter.Value().Get(idx).Series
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
				indexCh = &channel.Channel{
					Name:     "time",
					DataType: telem.TimestampT,
					IsIndex:  true,
				}
				channeltestutil.Create(ctx, node.DB, channelSvc, indexCh)
				dataCh1 = &channel.Channel{
					Name:       "sensor_1",
					DataType:   telem.Float32T,
					LocalIndex: indexCh.LocalKey,
				}
				channeltestutil.Create(ctx, node.DB, channelSvc, dataCh1)
				dataCh2 = &channel.Channel{
					Name:       "sensor_2",
					DataType:   telem.Float32T,
					LocalIndex: indexCh.LocalKey,
				}
				channeltestutil.Create(ctx, node.DB, channelSvc, dataCh2)
				keys := []channel.Key{indexCh.Key(), dataCh1.Key(), dataCh2.Key()}
				w := MustSucceed(node.Framer.OpenWriter(ctx, framer.WriterConfig{
					Start:            telem.SecondTS,
					Keys:             keys,
					EnableAutoCommit: new(true),
					ControlSubject:   testSubject,
				}))
				idxData = telem.MultiSeries{Series: []telem.Series{
					telem.NewSeriesSecondsTSV(1, 2, 3, 4, 5),
					telem.NewSeriesSecondsTSV(8, 9, 10, 11, 12),
				}}
				fr := frame.NewMulti(
					keys,
					[]telem.Series{
						idxData.Series[0],
						telem.NewSeriesV[float32](1, 2, 3, 4, 5),
						telem.NewSeriesV[float32](-2, -3, -4, -5, -6),
					},
				)
				Expect(w.Write(fr)).To(BeTrue())
				Expect(w.Close()).To(Succeed())
				w = MustSucceed(node.Framer.OpenWriter(ctx, framer.WriterConfig{
					Start:            telem.SecondTS * 8,
					Keys:             keys,
					EnableAutoCommit: new(true),
					ControlSubject:   testSubject,
				}))
				fr = frame.NewMulti(
					keys,
					[]telem.Series{
						idxData.Series[1],
						telem.NewSeriesV[float32](6, 7, 8, 9, 10),
						telem.NewSeriesV[float32](-3, -4, -5, -6, -7),
					},
				)
				Expect(w.Write(fr)).To(BeTrue())
				Expect(w.Close()).To(Succeed())
				stretches = readStretches(ctx, indexCh.Key(), 2)
			})

			It("Should correctly calculate output values", func(ctx SpecContext) {
				keys := createIndexed(ctx, "continued_time", "continued_sensor")
				writeSession(
					ctx,
					keys,
					telem.SecondTS,
					telem.NewSeriesSecondsTSV(1, 2, 3, 4, 5),
					telem.NewSeriesV[float32](1, 2, 3, 4, 5),
				)
				writeSession(
					ctx,
					keys,
					telem.SecondTS*6,
					telem.NewSeriesSecondsTSV(6, 7, 8, 9, 10),
					telem.NewSeriesV[float32](6, 7, 8, 9, 10),
				)
				calculation := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name:       "output",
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
					keys := createIndexed(ctx, "gap_time", "gap_sensor")
					writeSession(
						ctx,
						keys,
						telem.SecondTS,
						telem.NewSeriesSecondsTSV(1, 2, 3, 4, 5),
						telem.NewSeriesV[float32](1, 2, 3, 4, 5),
					)
					writeSession(
						ctx,
						keys,
						telem.SecondTS*15/2,
						telem.NewSeriesV(
							telem.SecondTS*15/2,
							telem.SecondTS*17/2,
							telem.SecondTS*19/2,
						),
						telem.NewSeriesV[float32](6, 7, 8),
					)
					calculation := MustSucceed(
						creator.Create(ctx, calctestutil.Calculation{
							Name:       "gap_output",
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
				"Should exit on cancel when nothing reads its responses",
				func(
					ctx SpecContext,
					name string,
					reduction telem.Reduction,
				) {
					calculation := MustSucceed(
						creator.Create(ctx, calctestutil.Calculation{
							Name:       name,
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

			It("Should carry calculation state across domains", func(
				ctx SpecContext,
			) {
				total := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name:       "running_total",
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
							Name:       "calc_b",
							DataType:   telem.Float32T,
							Expression: "return sensor_1 * 2",
						}))

						// Create C: calculated channel that depends on calculated
						// channel B
						calcC := MustSucceed(
							creator.Create(ctx, calctestutil.Calculation{
								Name:       "calc_c",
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
						Expect(v.Series[0]).To(MatchSeriesData(idxData.Series[0]))
						Expect(
							v.Series[0].Alignment,
						).To(Equal(stretches[0]))
						Expect(v.Series[1]).To(MatchSeriesData(idxData.Series[1]))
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
							Name:       "calc_b_3level",
							DataType:   telem.Float32T,
							Expression: "return sensor_1 * 2",
						}))

						// Create C: depends on B (calculated)
						MustSucceed(creator.Create(ctx, calctestutil.Calculation{
							Name:       "calc_c_3level",
							DataType:   telem.Float32T,
							Expression: "return calc_b_3level + 5",
						}))

						// Create D: depends on C (calculated)
						calcD := MustSucceed(
							creator.Create(ctx, calctestutil.Calculation{
								Name:       "calc_d_3level",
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
						Expect(v.Series[0]).To(MatchSeriesData(idxData.Series[0]))
						Expect(
							v.Series[0].Alignment,
						).To(Equal(stretches[0]))
						Expect(v.Series[1]).To(MatchSeriesData(idxData.Series[1]))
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
								Name:       "calc_c_diamond",
								DataType:   telem.Float32T,
								Expression: "return sensor_1 + 10",
							}),
						)

						// Create D: also depends on sensor_1 (concrete)
						MustSucceed(creator.Create(ctx, calctestutil.Calculation{
							Name:       "calc_d_diamond",
							DataType:   telem.Float32T,
							Expression: "return sensor_1 * 5",
						}))

						// Create E: depends on both C and D (calculated)
						calcE := MustSucceed(
							creator.Create(ctx, calctestutil.Calculation{
								Name:       "calc_e_diamond",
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
						Expect(v.Series[0]).To(MatchSeriesData(idxData.Series[0]))
						Expect(
							v.Series[0].Alignment,
						).To(Equal(stretches[0]))
						Expect(v.Series[1]).To(MatchSeriesData(idxData.Series[1]))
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
						Name:     "calc_circ_base",
						DataType: telem.Float32T,
						Virtual:  true,
					}
					channeltestutil.Create(ctx, node.DB, channelSvc, &base)
					calcA := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
						Name:       "calc_circ_a",
						DataType:   telem.Float32T,
						Expression: "return calc_circ_base + 1",
					}))
					calcB := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
						Name:       "calc_circ_b",
						DataType:   telem.Float32T,
						Expression: "return calc_circ_a + 1",
					}))
					Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
						w := channelSvc.NewWriter(tx)
						if err := w.Rename(
							ctx,
							base.Key(),
							"calc_circ_old",
							false,
						); err != nil {
							return err
						}
						return w.Rename(ctx, calcB.Key(), "calc_circ_base", false)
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
							Name:       "calc_mixed",
							DataType:   telem.Float32T,
							Expression: "return sensor_1 + sensor_2",
						}))

						// Create another calculated that depends on the first
						calcMixedNested := MustSucceed(
							creator.Create(ctx, calctestutil.Calculation{
								Name:       "calc_mixed_nested",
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
					threeDomainIndexCh *channel.Channel
					threeDomainDataCh  *channel.Channel
					threeDomainIdxData telem.MultiSeries
					// threeDomainStretches holds the alignment of each stretch of
					// threeDomainIndexCh.
					threeDomainStretches []telem.Alignment
				)
				BeforeAll(func(ctx SpecContext) {
					ShouldNotLeakGoroutines()
					threeDomainIndexCh = &channel.Channel{
						Name:     "three_domain_time",
						DataType: telem.TimestampT,
						IsIndex:  true,
					}
					channeltestutil.Create(ctx, node.DB, channelSvc, threeDomainIndexCh)
					threeDomainDataCh = &channel.Channel{
						Name:       "three_domain_sensor",
						DataType:   telem.Float32T,
						LocalIndex: threeDomainIndexCh.LocalKey,
					}
					channeltestutil.Create(ctx, node.DB, channelSvc, threeDomainDataCh)
					keys := []channel.Key{
						threeDomainIndexCh.Key(),
						threeDomainDataCh.Key(),
					}

					threeDomainIdxData = telem.MultiSeries{Series: []telem.Series{
						telem.NewSeriesSecondsTSV(1, 2),
						telem.NewSeriesSecondsTSV(5, 6),
						telem.NewSeriesSecondsTSV(10, 11),
					}}

					// First domain
					w := MustSucceed(node.Framer.OpenWriter(ctx, framer.WriterConfig{
						Start:            telem.SecondTS,
						Keys:             keys,
						EnableAutoCommit: new(true),
						ControlSubject:   testSubject,
					}))
					fr := frame.NewMulti(
						keys,
						[]telem.Series{
							threeDomainIdxData.Series[0],
							telem.NewSeriesV[float32](1, 2),
						},
					)
					Expect(w.Write(fr)).To(BeTrue())
					Expect(w.Close()).To(Succeed())

					// Second domain
					w = MustSucceed(node.Framer.OpenWriter(ctx, framer.WriterConfig{
						Start:            telem.SecondTS * 5,
						Keys:             keys,
						EnableAutoCommit: new(true),
						ControlSubject:   testSubject,
					}))
					fr = frame.NewMulti(
						keys,
						[]telem.Series{
							threeDomainIdxData.Series[1],
							telem.NewSeriesV[float32](5, 6),
						},
					)
					Expect(w.Write(fr)).To(BeTrue())
					Expect(w.Close()).To(Succeed())

					// Third domain
					w = MustSucceed(node.Framer.OpenWriter(ctx, framer.WriterConfig{
						Start:            telem.SecondTS * 10,
						Keys:             keys,
						EnableAutoCommit: new(true),
						ControlSubject:   testSubject,
					}))
					fr = frame.NewMulti(
						keys,
						[]telem.Series{
							threeDomainIdxData.Series[2],
							telem.NewSeriesV[float32](10, 11),
						},
					)
					Expect(w.Write(fr)).To(BeTrue())
					Expect(w.Close()).To(Succeed())
					threeDomainStretches = readStretches(
						ctx,
						threeDomainIndexCh.Key(),
						3,
					)
				})

				It(
					"Should correctly calculate values across three domains with proper alignment",
					func(ctx SpecContext) {
						calc := MustSucceed(
							creator.Create(ctx, calctestutil.Calculation{
								Name:       "three_domain_calc",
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

						// Verify index alignments match
						idxV := stampsOf(iter.Value(), calc.Key())
						Expect(idxV.Series).To(HaveLen(3))
						Expect(
							idxV.Series[0].Alignment,
						).To(Equal(threeDomainStretches[0]))
						Expect(
							idxV.Series[1].Alignment,
						).To(Equal(threeDomainStretches[1]))
						Expect(
							idxV.Series[2].Alignment,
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
							Name:       "three_domain_calc_b",
							DataType:   telem.Float32T,
							Expression: "return three_domain_sensor * 2",
						}))

						// C depends on B (calculated)
						calcC := MustSucceed(
							creator.Create(ctx, calctestutil.Calculation{
								Name:       "three_domain_calc_c",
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

						// Verify index alignments match
						idxV := stampsOf(iter.Value(), calcC.Key())
						Expect(idxV.Series).To(HaveLen(3))
						Expect(
							idxV.Series[0].Alignment,
						).To(Equal(threeDomainStretches[0]))
						Expect(
							idxV.Series[1].Alignment,
						).To(Equal(threeDomainStretches[1]))
						Expect(
							idxV.Series[2].Alignment,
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
								Name:       "three_domain_diamond_c",
								DataType:   telem.Float32T,
								Expression: "return three_domain_sensor + 10",
							}),
						)

						// D also depends on three_domain_sensor
						MustSucceed(creator.Create(ctx, calctestutil.Calculation{
							Name:       "three_domain_diamond_d",
							DataType:   telem.Float32T,
							Expression: "return three_domain_sensor * 5",
						}))

						// E depends on both C and D
						calcE := MustSucceed(
							creator.Create(ctx, calctestutil.Calculation{
								Name:     "three_domain_diamond_e",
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
								Name:       "three_domain_mixed_calc",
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
						gapIndexCh := &channel.Channel{
							Name:     "gap_domain_time",
							DataType: telem.TimestampT,
							IsIndex:  true,
						}
						channeltestutil.Create(ctx, node.DB, channelSvc, gapIndexCh)
						gapDataCh := &channel.Channel{
							Name:       "gap_domain_sensor",
							DataType:   telem.Float32T,
							LocalIndex: gapIndexCh.LocalKey,
						}
						channeltestutil.Create(ctx, node.DB, channelSvc, gapDataCh)
						keys := []channel.Key{gapIndexCh.Key(), gapDataCh.Key()}

						// First domain at t=1s
						w := MustSucceed(
							node.Framer.OpenWriter(ctx, framer.WriterConfig{
								Start:            telem.SecondTS,
								Keys:             keys,
								EnableAutoCommit: new(true),
								ControlSubject:   testSubject,
							}),
						)
						Expect(w.Write(frame.NewMulti(
							keys,
							[]telem.Series{
								telem.NewSeriesSecondsTSV(1, 2, 3),
								telem.NewSeriesV[float32](1, 2, 3),
							},
						))).To(BeTrue())
						Expect(w.Close()).To(Succeed())

						// Second domain at t=1000s (large gap)
						w = MustSucceed(node.Framer.OpenWriter(ctx, framer.WriterConfig{
							Start:            telem.SecondTS * 1000,
							Keys:             keys,
							EnableAutoCommit: new(true),
							ControlSubject:   testSubject,
						}))
						Expect(w.Write(frame.NewMulti(
							keys,
							[]telem.Series{
								telem.NewSeriesSecondsTSV(1000, 1001, 1002),
								telem.NewSeriesV[float32](1000, 1001, 1002),
							},
						))).To(BeTrue())
						Expect(w.Close()).To(Succeed())
						gapStretches := readStretches(ctx, gapIndexCh.Key(), 2)

						calc := MustSucceed(
							creator.Create(ctx, calctestutil.Calculation{
								Name:       "gap_domain_calc",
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
								Name:       "three_domain_double",
								DataType:   telem.Float32T,
								Expression: "return three_domain_sensor * 2",
							}),
						)

						calcSquare := MustSucceed(
							creator.Create(ctx, calctestutil.Calculation{
								Name:     "three_domain_square",
								DataType: telem.Float32T,
								Expression: "return three_domain_sensor * " +
									"three_domain_sensor",
							}),
						)

						calcPlusTen := MustSucceed(
							creator.Create(ctx, calctestutil.Calculation{
								Name:       "three_domain_plus_ten",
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
				"Should correctly handle interleaved channels with different indexes",
				func(ctx SpecContext) {
					// Two channels with different indexes, written by different
					// writers. The distribution framer may return data and index for
					// each channel in separate response frames. The calculation
					// transform merges them before passing to the calculator.
					idxA := &channel.Channel{
						Name:     "interleaved_time_a",
						DataType: telem.TimestampT,
						IsIndex:  true,
					}
					channeltestutil.Create(ctx, node.DB, channelSvc, idxA)
					idxB := &channel.Channel{
						Name:     "interleaved_time_b",
						DataType: telem.TimestampT,
						IsIndex:  true,
					}
					channeltestutil.Create(ctx, node.DB, channelSvc, idxB)
					dataA := &channel.Channel{
						Name:       "interleaved_sensor_a",
						DataType:   telem.Float32T,
						LocalIndex: idxA.LocalKey,
					}
					channeltestutil.Create(ctx, node.DB, channelSvc, dataA)
					dataB := &channel.Channel{
						Name:       "interleaved_sensor_b",
						DataType:   telem.Float32T,
						LocalIndex: idxB.LocalKey,
					}
					channeltestutil.Create(ctx, node.DB, channelSvc, dataB)

					// Write channel A with index A
					keysA := []channel.Key{idxA.Key(), dataA.Key()}
					wA := MustSucceed(node.Framer.OpenWriter(ctx, framer.WriterConfig{
						Start:            telem.SecondTS,
						Keys:             keysA,
						EnableAutoCommit: new(true),
						ControlSubject:   testSubject,
					}))
					Expect(wA.Write(frame.NewMulti(
						keysA,
						[]telem.Series{
							telem.NewSeriesSecondsTSV(1, 2, 3),
							telem.NewSeriesV[float32](10, 20, 30),
						},
					))).To(BeTrue())
					Expect(wA.Close()).To(Succeed())

					// Write channel B with index B
					keysB := []channel.Key{idxB.Key(), dataB.Key()}
					wB := MustSucceed(node.Framer.OpenWriter(ctx, framer.WriterConfig{
						Start:            telem.SecondTS,
						Keys:             keysB,
						EnableAutoCommit: new(true),
						ControlSubject:   testSubject,
					}))
					Expect(wB.Write(frame.NewMulti(
						keysB,
						[]telem.Series{
							telem.NewSeriesSecondsTSV(1, 2, 3),
							telem.NewSeriesV[float32](1, 2, 3),
						},
					))).To(BeTrue())
					Expect(wB.Close()).To(Succeed())

					calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
						Name:       "interleaved_calc",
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
					index, a, b, sum *channel.Channel
				}
				newChain := func(ctx SpecContext, suffix string) chain {
					GinkgoHelper()
					index := &channel.Channel{
						Name:     "uneven_time_" + suffix,
						DataType: telem.TimestampT,
						IsIndex:  true,
					}
					channeltestutil.Create(ctx, node.DB, channelSvc, index)
					a := &channel.Channel{
						Name:       "uneven_a_" + suffix,
						DataType:   telem.Float32T,
						LocalIndex: index.LocalKey,
					}
					b := &channel.Channel{
						Name:       "uneven_b_" + suffix,
						DataType:   telem.Float32T,
						LocalIndex: index.LocalKey,
					}
					channeltestutil.Create(ctx, node.DB, channelSvc, a)
					channeltestutil.Create(ctx, node.DB, channelSvc, b)
					sum := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
						Name:       "uneven_sum_" + suffix,
						DataType:   telem.Float32T,
						Expression: "return " + a.Name + " + " + b.Name,
					}))
					return chain{index: index, a: a, b: b, sum: &sum}
				}
				// write commits one frame as its own domain.
				write := func(
					ctx SpecContext,
					index *channel.Channel,
					stamps []telem.TimeStamp,
					channels []*channel.Channel,
					values ...[]float32,
				) {
					GinkgoHelper()
					start := telem.SecondTS * stamps[0]
					keys := append(make([]channel.Key, 0, 1+len(channels)), index.Key())
					series := append(
						make([]telem.Series, 0, 1+len(channels)),
						telem.NewSeriesSecondsTSV(stamps...),
					)
					for i, ch := range channels {
						keys = append(keys, ch.Key())
						series = append(series, telem.NewSeriesV[float32](values[i]...))
					}
					w := MustSucceed(node.Framer.OpenWriter(ctx, framer.WriterConfig{
						Start:            start,
						Keys:             keys,
						EnableAutoCommit: new(true),
						ControlSubject:   testSubject,
					}))
					Expect(w.Write(frame.NewMulti(keys, series))).To(BeTrue())
					Expect(w.Close()).To(Succeed())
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
						c.index,
						[]telem.TimeStamp{1},
						[]*channel.Channel{c.a},
						[]float32{10},
					)
					write(
						ctx,
						c.index,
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
						c.index,
						[]telem.TimeStamp{1, 2, 3},
						[]*channel.Channel{c.a, c.b},
						[]float32{10, 20, 30},
						[]float32{1, 2, 3},
					)
					write(
						ctx,
						c.index,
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
						c.index,
						[]telem.TimeStamp{1, 2},
						[]*channel.Channel{c.a, c.b},
						[]float32{10, 20},
						[]float32{1, 2},
					)
					write(
						ctx,
						c.index,
						[]telem.TimeStamp{3},
						[]*channel.Channel{c.a},
						[]float32{30},
					)
					write(
						ctx,
						c.index,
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
						c.index,
						[]telem.TimeStamp{1, 2, 3},
						[]*channel.Channel{c.a},
						[]float32{10, 20, 30},
					)
					w := MustSucceed(node.Framer.OpenWriter(ctx, framer.WriterConfig{
						Start:            telem.SecondTS * 2,
						Keys:             []channel.Key{c.b.Key()},
						EnableAutoCommit: new(true),
						ControlSubject:   testSubject,
					}))
					Expect(w.Write(frame.NewUnary(
						c.b.Key(), telem.NewSeriesV[float32](2),
					))).To(BeTrue())
					Expect(w.Close()).To(Succeed())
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
						c.index,
						[]telem.TimeStamp{1, 2},
						[]*channel.Channel{c.a, c.b},
						[]float32{10, 20},
						[]float32{1, 2},
					)
					write(
						ctx,
						c.index,
						[]telem.TimeStamp{3},
						[]*channel.Channel{c.a},
						[]float32{30},
					)
					write(
						ctx,
						c.index,
						[]telem.TimeStamp{4},
						[]*channel.Channel{c.a},
						[]float32{40},
					)
					write(
						ctx,
						c.index,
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
						Name:       "uneven_nested_last",
						DataType:   telem.Float32T,
						Expression: "return " + c.sum.Name + " + " + c.a.Name,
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
						Name:       "uneven_nested",
						DataType:   telem.Float32T,
						Expression: "return " + c.sum.Name + " + " + c.a.Name,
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
						frames = append(frames, iter.Value().ShallowCopy())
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
					"index of its primary", func(ctx SpecContext) {
					calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
						Name:       "clock_once",
						Expression: "return sensor_1 * 2",
					}))
					fr := read(ctx, iterator.Config{
						Keys:   []channel.Key{calc.Key()},
						Bounds: telem.TimeRangeMax,
					})
					Expect(fr.KeysSlice()).To(HaveEach(
						BeElementOf(calc.Key(), indexCh.Key()),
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
						indexCh.Key(),
						idxData.Series[0],
						idxData.Series[1],
					)
				})

				It("Should send the stored stamps of the primary's index once when "+
					"the read requests it", func(ctx SpecContext) {
					calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
						Name:       "clock_requested",
						Expression: "return sensor_1 + 1",
					}))
					fr := read(ctx, iterator.Config{
						Keys:   []channel.Key{calc.Key(), indexCh.Key()},
						Bounds: telem.TimeRangeMax,
					})
					Expect(fr.Get(calc.Key()).Series[0]).
						To(MatchSeriesDataV[float32](2, 3, 4, 5, 6))
					expectStamps(
						fr,
						calc.Key(),
						indexCh.Key(),
						idxData.Series[0],
						idxData.Series[1],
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
					keys := createIndexed(ctx, name+"_time", name+"_slow")
					writeSession(
						ctx,
						keys,
						telem.SecondTS,
						telem.NewSeriesSecondsTSV(1, 2, 3, 4, 5),
						telem.NewSeriesV[float32](10, 20, 30, 40, 50),
					)
					writeSession(
						ctx,
						keys,
						telem.SecondTS*8,
						telem.NewSeriesSecondsTSV(8, 9, 10, 11, 12),
						telem.NewSeriesV[float32](80, 90, 100, 110, 120),
					)
					MustSucceed(creator.Create(ctx, calctestutil.Calculation{
						Name:       name + "_scaled",
						Expression: "return " + name + "_slow * 2",
					}))
					primary := dataCh1.Key()
					calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
						Name:       name,
						Expression: "return sensor_1 + " + name + "_scaled",
						Primary:    &primary,
					}))
					fr := read(ctx, iterator.Config{
						Keys:   []channel.Key{calc.Key()},
						Bounds: telem.TimeRange{Start: start, End: telem.TimeStampMax},
					})
					Expect(fr.KeysSlice()).To(HaveEach(
						BeElementOf(calc.Key(), indexCh.Key()),
					))
					v := fr.Get(calc.Key())
					Expect(v.Series).To(HaveLen(len(values)))
					for i, want := range values {
						Expect(v.Series[i]).To(MatchSeriesDataV(want...))
					}
					expectStamps(fr, calc.Key(), indexCh.Key(), stamps...)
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

				It("Should reject a free index with no calculated owner", func(
					ctx SpecContext,
				) {
					orphan := &channel.Channel{
						Name:        "idx_only_orphan_time",
						DataType:    telem.TimestampT,
						IsIndex:     true,
						Virtual:     true,
						Leaseholder: distnode.KeyFree,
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
						Name:     "virt_read",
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
						Name:     "virt_only",
						DataType: telem.Float32T,
						Virtual:  true,
					})
					calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
						Name:       "virt_only_calc",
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
						Name:     "virt_mixed",
						DataType: telem.Float32T,
						Virtual:  true,
					})
					calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
						Name:       "virt_mixed_calc",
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
						Name:     "virt_nested_leaf",
						DataType: telem.Float32T,
						Virtual:  true,
					})
					MustSucceed(creator.Create(ctx, calctestutil.Calculation{
						Name:       "virt_nested_1",
						DataType:   telem.Float32T,
						Expression: "return virt_nested_leaf * 2",
					}))
					outer := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
						Name:       "virt_nested_2",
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
			indexCh := &channel.Channel{
				Name:     "downsample_time_2",
				DataType: telem.TimestampT,
				IsIndex:  true,
			}
			channeltestutil.Create(ctx, node.DB, channelSvc, indexCh)
			dataCh := &channel.Channel{
				Name:       "downsample_sensor_2",
				DataType:   telem.Float32T,
				LocalIndex: indexCh.LocalKey,
			}
			channeltestutil.Create(ctx, node.DB, channelSvc, dataCh)
			keys := []channel.Key{indexCh.Key(), dataCh.Key()}
			w := MustSucceed(node.Framer.OpenWriter(ctx, framer.WriterConfig{
				Start:            telem.SecondTS,
				Keys:             keys,
				EnableAutoCommit: new(true),
				ControlSubject:   testSubject,
			}))
			fr := frame.NewMulti(
				keys,
				[]telem.Series{
					telem.NewSeriesSecondsTSV(1, 2, 3, 4, 5, 6, 7, 8),
					telem.NewSeriesV[float32](1, 2, 3, 4, 5, 6, 7, 8),
				},
			)
			Expect(w.Write(fr)).To(BeTrue())
			Expect(w.Close()).To(Succeed())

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

			idxV := iterValue.Get(indexCh.Key())
			Expect(idxV.Series).To(HaveLen(1))
			Expect(idxV.Series[0]).
				To(MatchSeriesData(telem.NewSeriesSecondsTSV(1, 3, 5, 7)))
			Expect(idxV.AlignmentBounds()).To(Equal(v.AlignmentBounds()))

			Expect(iter.Next(iterator.AutoSpan)).To(BeFalse())
			Expect(iter.Close()).To(Succeed())
		})

		It("Should downsample a calculation after it runs", func(ctx SpecContext) {
			indexCh := &channel.Channel{
				Name:     "downsample_stateful_time",
				DataType: telem.TimestampT,
				IsIndex:  true,
			}
			channeltestutil.Create(ctx, node.DB, channelSvc, indexCh)
			dataCh := &channel.Channel{
				Name:       "downsample_stateful_sensor",
				DataType:   telem.Float32T,
				LocalIndex: indexCh.LocalKey,
			}
			channeltestutil.Create(ctx, node.DB, channelSvc, dataCh)
			keys := []channel.Key{indexCh.Key(), dataCh.Key()}
			w := MustSucceed(node.Framer.OpenWriter(ctx, framer.WriterConfig{
				Start:            telem.SecondTS,
				Keys:             keys,
				EnableAutoCommit: new(true),
				ControlSubject:   testSubject,
			}))
			Expect(w.Write(frame.NewMulti(
				keys,
				[]telem.Series{
					telem.NewSeriesSecondsTSV(1, 2, 3, 4, 5, 6, 7, 8),
					telem.NewSeriesV[float32](1, 2, 3, 4, 5, 6, 7, 8),
				},
			))).To(BeTrue())
			Expect(w.Close()).To(Succeed())

			total := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Name:     "downsample_stateful_total",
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
			indexCh := &channel.Channel{
				Name:     "downsample_time_3",
				DataType: telem.TimestampT,
				IsIndex:  true,
			}
			channeltestutil.Create(ctx, node.DB, channelSvc, indexCh)
			dataCh := &channel.Channel{
				Name:       "downsample_sensor_3",
				DataType:   telem.Float32T,
				LocalIndex: indexCh.LocalKey,
			}
			channeltestutil.Create(ctx, node.DB, channelSvc, dataCh)
			keys := []channel.Key{indexCh.Key(), dataCh.Key()}
			w := MustSucceed(node.Framer.OpenWriter(ctx, framer.WriterConfig{
				Start:            telem.SecondTS,
				Keys:             keys,
				EnableAutoCommit: new(true),
				ControlSubject:   testSubject,
			}))
			fr := frame.NewMulti(
				keys,
				[]telem.Series{
					telem.NewSeriesSecondsTSV(1, 2, 3, 4, 5, 6, 7, 8, 9),
					telem.NewSeriesV[float32](1, 2, 3, 4, 5, 6, 7, 8, 9),
				},
			)
			Expect(w.Write(fr)).To(BeTrue())
			Expect(w.Close()).To(Succeed())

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

			idxValue := iterValue.Get(indexCh.Key())
			Expect(idxValue.Series).To(HaveLen(1))
			Expect(idxValue.Series[0]).
				To(MatchSeriesData(telem.NewSeriesSecondsTSV(1, 4, 7)))

			v := iterValue.Get(dataCh.Key())
			Expect(v.Series).To(HaveLen(1))
			Expect(v.Series[0]).To(MatchSeriesDataV[float32](1, 4, 7))

			Expect(iter.Next(iterator.AutoSpan)).To(BeFalse())
			Expect(iter.Close()).To(Succeed())
		})
		DescribeTable(
			"Should keep the samples of a late data channel that its index keeps",
			func(ctx SpecContext, suffix string, calculated bool) {
				indexCh := &channel.Channel{
					Name:     "late_downsample_time_" + suffix,
					DataType: telem.TimestampT,
					IsIndex:  true,
				}
				channeltestutil.Create(ctx, node.DB, channelSvc, indexCh)
				dataCh := &channel.Channel{
					Name:       "late_downsample_sensor_" + suffix,
					DataType:   telem.Float32T,
					LocalIndex: indexCh.LocalKey,
				}
				channeltestutil.Create(ctx, node.DB, channelSvc, dataCh)
				write := func(start telem.TimeStamp, key channel.Key, s telem.Series) {
					GinkgoHelper()
					w := MustSucceed(node.Framer.OpenWriter(ctx, framer.WriterConfig{
						Start:            start,
						Keys:             []channel.Key{key},
						EnableAutoCommit: new(true),
						ControlSubject:   testSubject,
					}))
					Expect(w.Write(frame.NewUnary(key, s))).To(BeTrue())
					Expect(w.Close()).To(Succeed())
				}
				write(
					telem.SecondTS,
					indexCh.Key(),
					telem.NewSeriesSecondsTSV(1, 2, 3, 4, 5, 6, 7, 8),
				)
				// The data channel starts at the fourth index sample.
				write(
					4*telem.SecondTS,
					dataCh.Key(),
					telem.NewSeriesV[float32](4, 5, 6, 7, 8),
				)
				keys := []channel.Key{indexCh.Key(), dataCh.Key()}
				var calc channel.Channel
				if calculated {
					calc = MustSucceed(creator.Create(ctx, calctestutil.Calculation{
						Name:       "late_downsample_calc_" + suffix,
						DataType:   telem.Float32T,
						Expression: "return " + dataCh.Name + " * 2",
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
				Expect(v.Get(indexCh.Key()).Series[0]).
					To(MatchSeriesData(telem.NewSeriesSecondsTSV(1, 3, 5, 7)))
				data := v.Get(dataCh.Key()).Series[0]
				Expect(data).To(MatchSeriesDataV[float32](5, 7))
				Expect(data.AlignmentMultiple).To(Equal(uint32(2)))
				Expect(v.Get(indexCh.Key()).AlignmentBounds().Upper).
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
				indexCh := &channel.Channel{
					Name:     "downsample_time" + suffix,
					DataType: telem.TimestampT,
					IsIndex:  true,
				}
				channeltestutil.Create(ctx, node.DB, channelSvc, indexCh)
				dataCh := &channel.Channel{
					Name:       "downsample_sensor" + suffix,
					DataType:   telem.Float32T,
					LocalIndex: indexCh.LocalKey,
				}
				channeltestutil.Create(ctx, node.DB, channelSvc, dataCh)
				keys := []channel.Key{indexCh.Key(), dataCh.Key()}
				w := MustSucceed(node.Framer.OpenWriter(ctx, framer.WriterConfig{
					Start:            telem.SecondTS,
					Keys:             keys,
					EnableAutoCommit: new(true),
					ControlSubject:   testSubject,
				}))
				fr := frame.NewMulti(
					keys,
					[]telem.Series{
						telem.NewSeriesSecondsTSV(1, 2, 3, 4),
						telem.NewSeriesV[float32](1, 2, 3, 4),
					},
				)
				Expect(w.Write(fr)).To(BeTrue())
				Expect(w.Close()).To(Succeed())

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
				index := &channel.Channel{
					Name:     name + "_time",
					DataType: telem.TimestampT,
					IsIndex:  true,
				}
				channeltestutil.Create(ctx, node.DB, channelSvc, index)
				retyped := &channel.Channel{
					Name:       name + "_retyped",
					DataType:   telem.Float32T,
					LocalIndex: index.LocalKey,
				}
				channeltestutil.Create(ctx, node.DB, channelSvc, retyped)
				other := &channel.Channel{
					Name:       name + "_other",
					DataType:   telem.Float32T,
					LocalIndex: index.LocalKey,
				}
				channeltestutil.Create(ctx, node.DB, channelSvc, other)
				keys := []channel.Key{index.Key(), retyped.Key(), other.Key()}
				write := func(start telem.TimeStamp, series ...telem.Series) {
					GinkgoHelper()
					w := MustSucceed(node.Framer.OpenWriter(ctx, framer.WriterConfig{
						Start:          start,
						Keys:           keys,
						ControlSubject: testSubject,
						DataTypes: map[channel.Key]telem.DataType{
							retyped.Key(): series[1].DataType,
						},
					}))
					MustSucceed(w.Write(frame.NewMulti(keys, series)))
					Expect(w.Close()).To(Succeed())
				}
				write(
					telem.SecondTS,
					telem.NewSeriesSecondsTSV(1, 2, 3, 4, 5, 6),
					telem.NewSeriesV[float32](1, 2, 3, 4, 5, 7),
					telem.NewSeriesV[float32](1, 2, 3, 4, 5, 6),
				)
				write(
					7*telem.SecondTS,
					telem.NewSeriesSecondsTSV(7, 8),
					after,
					telem.NewSeriesV[float32](7, 8),
				)
				calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name:       name + "_output",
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
			"Should correctly combine downsampling with calculations",
			func(ctx SpecContext) {
				indexCh := &channel.Channel{
					Name:     "downsample_calc_time",
					DataType: telem.TimestampT,
					IsIndex:  true,
				}
				channeltestutil.Create(ctx, node.DB, channelSvc, indexCh)
				dataCh1 := &channel.Channel{
					Name:       "downsample_calc_sensor1",
					DataType:   telem.Float32T,
					LocalIndex: indexCh.LocalKey,
				}
				channeltestutil.Create(ctx, node.DB, channelSvc, dataCh1)
				dataCh2 := &channel.Channel{
					Name:       "downsample_calc_sensor2",
					DataType:   telem.Float32T,
					LocalIndex: indexCh.LocalKey,
				}
				channeltestutil.Create(ctx, node.DB, channelSvc, dataCh2)

				calculation := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name:       "downsample_calc_output",
					DataType:   telem.Float32T,
					Expression: "return downsample_calc_sensor1 + downsample_calc_sensor2",
				}))

				keys := []channel.Key{indexCh.Key(), dataCh1.Key(), dataCh2.Key()}
				w := MustSucceed(node.Framer.OpenWriter(ctx, framer.WriterConfig{
					Start:            telem.SecondTS,
					Keys:             keys,
					EnableAutoCommit: new(true),
					ControlSubject:   testSubject,
				}))
				fr := frame.NewMulti(
					keys,
					[]telem.Series{
						telem.NewSeriesSecondsTSV(1, 2, 3, 4, 5, 6, 7, 8),
						telem.NewSeriesV[float32](1, 2, 3, 4, 5, 6, 7, 8),
						telem.NewSeriesV[float32](1, 2, 3, 4, 5, 6, 7, 8),
					},
				)
				Expect(w.Write(fr)).To(BeTrue())
				Expect(w.Close()).To(Succeed())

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
				indexCh := &channel.Channel{
					Name:     "downsample_multi_time",
					DataType: telem.TimestampT,
					IsIndex:  true,
				}
				channeltestutil.Create(ctx, node.DB, channelSvc, indexCh)
				dataCh := &channel.Channel{
					Name:       "downsample_multi_sensor",
					DataType:   telem.Float32T,
					LocalIndex: indexCh.LocalKey,
				}
				channeltestutil.Create(ctx, node.DB, channelSvc, dataCh)
				keys := []channel.Key{indexCh.Key(), dataCh.Key()}

				// First domain
				w := MustSucceed(node.Framer.OpenWriter(ctx, framer.WriterConfig{
					Start:            telem.SecondTS,
					Keys:             keys,
					EnableAutoCommit: new(true),
					ControlSubject:   testSubject,
				}))
				Expect(w.Write(frame.NewMulti(
					keys,
					[]telem.Series{
						telem.NewSeriesSecondsTSV(1, 2, 3, 4),
						telem.NewSeriesV[float32](1, 2, 3, 4),
					},
				))).To(BeTrue())
				Expect(w.Close()).To(Succeed())

				// Second domain
				w = MustSucceed(node.Framer.OpenWriter(ctx, framer.WriterConfig{
					Start:            telem.SecondTS * 10,
					Keys:             keys,
					EnableAutoCommit: new(true),
					ControlSubject:   testSubject,
				}))
				Expect(w.Write(frame.NewMulti(
					keys,
					[]telem.Series{
						telem.NewSeriesSecondsTSV(10, 11, 12, 13),
						telem.NewSeriesV[float32](10, 11, 12, 13),
					},
				))).To(BeTrue())
				Expect(w.Close()).To(Succeed())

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
			indexCh  *channel.Channel
			sensorCh *channel.Channel
			bounds   = telem.SecondTS.Range(101 * telem.SecondTS)
		)
		// createSensor creates the aggregate_time index and the aggregate_sensor
		// channel on node, and writes the values 1 through 100 to them.
		createSensor := func(
			ctx SpecContext,
			node testutil.Node,
			svc *channel.Service,
		) (index, sensor *channel.Channel) {
			GinkgoHelper()
			index = &channel.Channel{
				Name:     "aggregate_time",
				DataType: telem.TimestampT,
				IsIndex:  true,
			}
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Create(ctx, index)
			})).To(Succeed())
			sensor = &channel.Channel{
				Name:       "aggregate_sensor",
				DataType:   telem.Float32T,
				LocalIndex: index.LocalKey,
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
			keys := []channel.Key{index.Key(), sensor.Key()}
			fw := MustSucceed(node.Framer.OpenWriter(ctx, framer.WriterConfig{
				Start:            telem.SecondTS,
				Keys:             keys,
				EnableAutoCommit: new(true),
				ControlSubject:   testSubject,
			}))
			Expect(fw.Write(frame.NewMulti(
				keys,
				[]telem.Series{telem.NewSeries(stamps), telem.NewSeries(values)},
			))).To(BeTrue())
			Expect(fw.Close()).To(Succeed())
			return index, sensor
		}
		BeforeAll(func(ctx SpecContext) {
			ShouldNotLeakGoroutines()
			indexCh, sensorCh = createSensor(ctx, node, channelSvc)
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
			fr := read(ctx, iteratorSvc, aggregated(indexCh.Key(), sensorCh.Key()))
			v := fr.Get(sensorCh.Key())
			Expect(v.Series).To(HaveLen(1))
			Expect(v.Series[0].Unmarshal[float32]()).To(Equal(groupEnds(ramp(1), 20)))
			Expect(v.Series[0].AlignmentMultiple).To(Equal(uint32(10)))
			idx := fr.Get(indexCh.Key())
			Expect(idx.Series[0].AlignmentBounds()).
				To(Equal(v.Series[0].AlignmentBounds()))
		})

		It("Should reduce a calculation over the groups of its inputs", func(
			ctx SpecContext,
		) {
			calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Name:       "aggregate_doubled",
				DataType:   telem.Float32T,
				Expression: "return aggregate_sensor * 2",
			}))
			fr := read(ctx, iteratorSvc, aggregated(calc.Key()))
			v := fr.Get(calc.Key())
			Expect(v.Series).To(HaveLen(1))
			Expect(v.Series[0].Unmarshal[float32]()).To(Equal(groupEnds(ramp(2), 20)))
			Expect(v.Series[0].AlignmentMultiple).To(Equal(uint32(10)))
			idx := stampsOf(fr, calc.Key())
			Expect(idx.Series).To(HaveLen(1))
			Expect(idx.Series[0].AlignmentBounds()).
				To(Equal(v.Series[0].AlignmentBounds()))
			Expect(idx.Series[0].Unmarshal[telem.TimeStamp]()[:2]).
				To(Equal([]telem.TimeStamp{telem.SecondTS, 20 * telem.SecondTS}))
		})

		It(
			"Should reduce the time of a channel over the groups of its data",
			func(
				ctx SpecContext,
			) {
				fr := read(ctx, iteratorSvc, aggregated(sensorCh.Key()))
				Expect(fr.KeysSlice()).To(ConsistOf(indexCh.Key(), sensorCh.Key()))
				v := fr.Get(sensorCh.Key()).Series[0]
				idx := fr.Get(indexCh.Key()).Series[0]
				Expect(idx.AlignmentBounds()).To(Equal(v.AlignmentBounds()))
				Expect(idx.AlignmentMultiple).To(Equal(v.AlignmentMultiple))
				Expect(idx.Unmarshal[telem.TimeStamp]()[:2]).
					To(Equal([]telem.TimeStamp{telem.SecondTS, 20 * telem.SecondTS}))
			},
		)

		It("Should reduce the time of a calculation read alone", func(ctx SpecContext) {
			calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Name:       "aggregate_timed",
				Expression: "return aggregate_sensor * 4",
			}))
			fr := read(ctx, iteratorSvc, aggregated(calc.Key()))
			Expect(fr.KeysSlice()).To(ConsistOf(calc.Key(), indexCh.Key()))
			v := fr.Get(calc.Key()).Series[0]
			idx := stampsOf(fr, calc.Key()).Series[0]
			Expect(v.Clock).To(Equal(uint32(indexCh.Key())))
			Expect(idx.AlignmentBounds()).To(Equal(v.AlignmentBounds()))
			Expect(idx.Unmarshal[telem.TimeStamp]()[:2]).
				To(Equal([]telem.TimeStamp{telem.SecondTS, 20 * telem.SecondTS}))
		})

		It(
			"Should reduce concrete channels read with a calculation as storage does",
			func(
				ctx SpecContext,
			) {
				calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name:       "aggregate_negated",
					DataType:   telem.Float32T,
					Expression: "return -aggregate_sensor",
				}))
				alone := read(
					ctx,
					iteratorSvc,
					aggregated(indexCh.Key(), sensorCh.Key()),
				)
				mixed := read(
					ctx,
					iteratorSvc,
					aggregated(calc.Key(), indexCh.Key(), sensorCh.Key()),
				)
				for _, key := range []channel.Key{indexCh.Key(), sensorCh.Key()} {
					Expect(mixed.Get(key).Series).To(HaveLen(1))
					Expect(mixed.Get(key).Series[0]).
						To(MatchSeries(alone.Get(key).Series[0]))
				}
			},
		)

		It("Should reduce a cut group with a calculation as storage does", func(
			ctx SpecContext,
		) {
			index := &channel.Channel{
				Name:     "aggregate_cut_time",
				DataType: telem.TimestampT,
				IsIndex:  true,
			}
			channeltestutil.Create(ctx, node.DB, channelSvc, index)
			cut := &channel.Channel{
				Name:       "aggregate_cut",
				DataType:   telem.Float32T,
				LocalIndex: index.LocalKey,
			}
			channeltestutil.Create(ctx, node.DB, channelSvc, cut)
			stamps := make([]telem.TimeStamp, 100)
			for i := range stamps {
				stamps[i] = telem.TimeStamp(i+1) * telem.SecondTS
			}
			write := func(key channel.Key, start int, s telem.Series) {
				GinkgoHelper()
				w := MustSucceed(node.Framer.OpenWriter(ctx, framer.WriterConfig{
					Start:            stamps[start],
					Keys:             []channel.Key{key},
					EnableAutoCommit: new(true),
					ControlSubject:   testSubject,
				}))
				Expect(w.Write(frame.NewUnary(key, s))).To(BeTrue())
				Expect(w.Close()).To(Succeed())
			}
			write(index.Key(), 0, telem.NewSeries(stamps))
			// Groups hold 20 samples, so the second write cuts the group at 40.
			v := ramp(1)
			v[45], v[55] = 500, -500
			write(cut.Key(), 0, telem.NewSeries(v[:50]))
			write(cut.Key(), 50, telem.NewSeries(v[50:]))
			calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Name:       "aggregate_cut_doubled",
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
				Name:     "aggregate_total",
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
			"Should size the groups of a calculation by the indexes that its outputs count",
			func(
				ctx SpecContext,
			) {
				slowIndex := &channel.Channel{
					Name:     "aggregate_slow_time",
					DataType: telem.TimestampT,
					IsIndex:  true,
				}
				channeltestutil.Create(ctx, node.DB, channelSvc, slowIndex)
				slow := &channel.Channel{
					Name:       "aggregate_slow",
					DataType:   telem.Float32T,
					LocalIndex: slowIndex.LocalKey,
				}
				channeltestutil.Create(ctx, node.DB, channelSvc, slow)
				stamps := make([]telem.TimeStamp, 20)
				for i := range stamps {
					stamps[i] = telem.TimeStamp(5*(i+1)) * telem.SecondTS
				}
				keys := []channel.Key{slowIndex.Key(), slow.Key()}
				w := MustSucceed(node.Framer.OpenWriter(ctx, framer.WriterConfig{
					Start:            5 * telem.SecondTS,
					Keys:             keys,
					EnableAutoCommit: new(true),
					ControlSubject:   testSubject,
				}))
				Expect(w.Write(frame.NewMulti(keys, []telem.Series{
					telem.NewSeries(stamps),
					telem.NewSeries(make([]float32, 20)),
				}))).To(BeTrue())
				Expect(w.Close()).To(Succeed())
				calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name:       "aggregate_fast_plus_slow",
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
					// samples of one index and 4 for the 20 of the other. The last one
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
					Name:       "aggregate_tripled",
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
					Name:       "aggregate_quadrupled",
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
					Name:       "aggregate_septupled",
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
					index := &channel.Channel{
						Name:     "chunk_text_time",
						DataType: telem.TimestampT,
						IsIndex:  true,
					}
					channeltestutil.Create(ctx, node.DB, channelSvc, index)
					text := &channel.Channel{
						Name:       "chunk_text",
						DataType:   telem.StringT,
						LocalIndex: index.LocalKey,
					}
					channeltestutil.Create(ctx, node.DB, channelSvc, text)
					number := &channel.Channel{
						Name:       "chunk_number",
						DataType:   telem.Float32T,
						LocalIndex: index.LocalKey,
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
					keys := []channel.Key{index.Key(), text.Key(), number.Key()}
					w := MustSucceed(node.Framer.OpenWriter(ctx, framer.WriterConfig{
						Start:            telem.SecondTS,
						Keys:             keys,
						EnableAutoCommit: new(true),
						ControlSubject:   testSubject,
					}))
					Expect(w.Write(frame.NewMulti(keys, []telem.Series{
						telem.NewSeries(stamps),
						telem.NewSeries(texts),
						telem.NewSeries(numbers),
					}))).To(BeTrue())
					Expect(w.Close()).To(Succeed())
					calc = MustSucceed(creator.Create(ctx, calctestutil.Calculation{
						Name:       "chunk_text_length",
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
					Name:       "aggregate_octupled",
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
				index := &channel.Channel{
					Name:     "aggregate_split_time",
					DataType: telem.TimestampT,
					IsIndex:  true,
				}
				channeltestutil.Create(ctx, node.DB, channelSvc, index)
				sensor := &channel.Channel{
					Name:       "aggregate_split",
					DataType:   telem.Float32T,
					LocalIndex: index.LocalKey,
				}
				channeltestutil.Create(ctx, node.DB, channelSvc, sensor)
				keys := []channel.Key{index.Key(), sensor.Key()}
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
					w := MustSucceed(node.Framer.OpenWriter(ctx, framer.WriterConfig{
						Start:            stamps[half[0]],
						Keys:             keys,
						EnableAutoCommit: new(true),
						ControlSubject:   testSubject,
					}))
					Expect(w.Write(frame.NewMulti(keys, []telem.Series{
						telem.NewSeries(stamps[half[0]:half[1]]),
						telem.NewSeries(all[half[0]:half[1]]),
					}))).To(BeTrue())
					Expect(w.Close()).To(Succeed())
				}
				calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name:       "aggregate_split_doubled",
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
					Name:       "aggregate_quintupled",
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
				Name:       "aggregate_halved",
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
		ch := &channel.Channel{
			Name:     "Scott",
			DataType: telem.TimestampT,
			IsIndex:  true,
		}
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

var _ = Describe("Read failure", func() {
	var (
		faulty      *FaultyFS
		iteratorSvc *iterator.Service
		channelSvc  *channel.Service
		creator     calctestutil.Creator
		node        testutil.Node
	)
	BeforeEach(func(ctx SpecContext) {
		faulty = WrapFaultyFS(xfs.NewMem())
		kv := DeferClose(memkv.New())
		store := &storage.Layer{
			KV:   kv,
			Gorp: gorp.Wrap(kv),
			TS: DeferCloseContext(
				MustSucceed(cesium.Open(ctx, "", cesium.WithFS(faulty))),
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
		ch := &channel.Channel{
			Name:     "Shackleton",
			DataType: telem.TimestampT,
			IsIndex:  true,
		}
		channeltestutil.Create(ctx, node.DB, channelSvc, ch)
		w := MustSucceed(node.Framer.OpenWriter(ctx, framer.WriterConfig{
			Start:          telem.SecondTS,
			Keys:           []channel.Key{ch.Key()},
			ControlSubject: testSubject,
		}))
		MustSucceed(
			w.Write(frame.NewUnary(ch.Key(), telem.NewSeriesSecondsTSV(1, 2, 3))),
		)
		Expect(w.Close()).To(Succeed())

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

	It("Should clear the read error of a calculation on a seek", func(ctx SpecContext) {
		index := &channel.Channel{
			Name:     "Scott",
			DataType: telem.TimestampT,
			IsIndex:  true,
		}
		channeltestutil.Create(ctx, node.DB, channelSvc, index)
		sensor := &channel.Channel{
			Name:       "scott_sensor",
			DataType:   telem.Float32T,
			LocalIndex: index.LocalKey,
		}
		channeltestutil.Create(ctx, node.DB, channelSvc, sensor)
		keys := []channel.Key{index.Key(), sensor.Key()}
		w := MustSucceed(node.Framer.OpenWriter(ctx, framer.WriterConfig{
			Start:          telem.SecondTS,
			Keys:           keys,
			ControlSubject: testSubject,
		}))
		MustSucceed(w.Write(frame.NewMulti(keys, []telem.Series{
			telem.NewSeriesSecondsTSV(1, 2, 3),
			telem.NewSeriesV[float32](1, 2, 3),
		})))
		Expect(w.Close()).To(Succeed())
		calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
			Name:       "scott_doubled",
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
		index := &channel.Channel{
			Name:     "Amundsen",
			DataType: telem.TimestampT,
			IsIndex:  true,
		}
		channeltestutil.Create(ctx, node.DB, channelSvc, index)
		sensor := &channel.Channel{
			Name:       "amundsen_sensor",
			DataType:   telem.Float32T,
			LocalIndex: index.LocalKey,
		}
		channeltestutil.Create(ctx, node.DB, channelSvc, sensor)
		keys := []channel.Key{index.Key(), sensor.Key()}
		w := MustSucceed(node.Framer.OpenWriter(ctx, framer.WriterConfig{
			Start:          telem.SecondTS,
			Keys:           keys,
			ControlSubject: testSubject,
		}))
		MustSucceed(w.Write(frame.NewMulti(keys, []telem.Series{
			telem.NewSeriesSecondsTSV(1, 2, 3),
			telem.NewSeriesV[float32](1, 2, 3),
		})))
		Expect(w.Close()).To(Succeed())
		calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
			Name:       "amundsen_doubled",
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

	Describe("Latest", func() {
		// create creates the channel name, and writes its second as its value each
		// second from 1 s to last.
		create := func(ctx SpecContext, name string, last int) {
			GinkgoHelper()
			index := channel.Channel{
				Name: name + "_time", DataType: telem.TimestampT, IsIndex: true,
			}
			channeltestutil.Create(ctx, node.DB, channelSvc, &index)
			data := channel.Channel{
				Name: name, DataType: telem.Float32T, LocalIndex: index.LocalKey,
			}
			channeltestutil.Create(ctx, node.DB, channelSvc, &data)
			stamps, values := make([]telem.TimeStamp, last), make([]float32, last)
			for i := range last {
				stamps[i] = telem.TimeStamp(i+1) * telem.SecondTS
				values[i] = float32(i + 1)
			}
			keys := []channel.Key{index.Key(), data.Key()}
			w := MustSucceed(node.Framer.OpenWriter(ctx, framer.WriterConfig{
				Start:          telem.SecondTS,
				Keys:           keys,
				ControlSubject: testSubject,
			}))
			MustSucceed(w.Write(frame.NewMulti(keys, []telem.Series{
				telem.NewSeries(stamps), telem.NewSeries(values),
			})))
			Expect(w.Close()).To(Succeed())
		}
		// calculate creates the calculation name of expression.
		calculate := func(
			ctx SpecContext,
			name, expression string,
			operations ...calculation.Operation,
		) channel.Key {
			GinkgoHelper()
			return MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Name:       name,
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
				var value []iterator.Response
				Expect(pipeline.Exec(
					iterator.Request{Command: iterator.CommandSeekLast}, &value,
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
				}, &value).Ack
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
		index := &channel.Channel{
			Name:     "Amundsen",
			DataType: telem.TimestampT,
			IsIndex:  true,
		}
		channeltestutil.Create(ctx, node.DB, channelSvc, index)
		sensor := &channel.Channel{
			Name:       "amundsen_sensor",
			DataType:   telem.Float32T,
			LocalIndex: index.LocalKey,
		}
		channeltestutil.Create(ctx, node.DB, channelSvc, sensor)
		keys := []channel.Key{index.Key(), sensor.Key()}
		w := MustSucceed(node.Framer.OpenWriter(ctx, framer.WriterConfig{
			Start:          telem.SecondTS,
			Keys:           keys,
			ControlSubject: testSubject,
		}))
		MustSucceed(w.Write(frame.NewMulti(keys, []telem.Series{
			telem.NewSeriesSecondsTSV(1, 2, 3),
			telem.NewSeriesV[float32](1, 2, 3),
		})))
		Expect(w.Close()).To(Succeed())
		calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
			Name:       "amundsen_doubled",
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
