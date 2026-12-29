// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package framer_test

import (
	"context"
	"fmt"
	"io"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/iterator"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("DeleteTimeRange", Ordered, func() {
	scenarios := []func(context.Context) scenario{
		storageScenario,
	}
	for _, createScenario := range scenarios {
		var s scenario
		BeforeAll(func(ctx SpecContext) {
			ShouldNotLeakGoroutines()
			s = DeferClose(createScenario(ctx))
		})
		Describe("Happy Path", func() {
			Context(s.name+" - Happy Path", func() {
				var i *iterator.Iterator
				BeforeEach(func(ctx SpecContext) {
					w := MustSucceed(s.dist.Framer.OpenWriter(ctx, writer.Config{
						Keys:           s.keys,
						Start:          10 * telem.SecondTS,
						ControlSubject: testSubject,
					}))
					clock := w.Clocks()[s.keys[0]]
					Expect(w.Write(frame.NewMulti(
						append(channel.Keys{clock}, s.keys...),
						[]telem.Series{
							telem.NewSeriesSecondsTSV(10, 11, 12),
							telem.NewSeriesV[int64](10, 11, 12),
							telem.NewSeriesV[int64](20, 21, 22),
							telem.NewSeriesV[int64](30, 31, 32),
						},
					))).To(BeTrue())
					Expect(MustCommit(w)).To(Equal(telem.SecondTS*12 + 1))
					Expect(w.Close()).To(Succeed())
					i = MustOpen(
						s.dist.Framer.OpenIterator(
							GinkgoT().Context(),
							iterator.Config{
								Keys:   s.keys,
								Bounds: telem.TimeRangeMax,
							},
						),
					)
				})
				AfterEach(func(ctx SpecContext) {
					Expect(
						s.dist.Framer.DeleteTimeRange(ctx, s.keys, telem.TimeRangeMax),
					).To(Succeed())
				})

				It("Should delete one channel by key", func(ctx SpecContext) {
					Expect(
						s.dist.Framer.DeleteTimeRange(
							ctx,
							s.keys[:1],
							(10 * telem.SecondTS).Range(12*telem.SecondTS),
						),
					).To(Succeed())
					Expect(i.SeekFirst()).To(BeTrue())
					Expect(i.Next(telem.TimeSpanMax)).To(BeTrue())
					expectLast(i.Value(), s.keys[0], 12)
				})
				DescribeTable("Should delete many channels by keys", func(
					ctx SpecContext,
					del func(
						svc *framer.Service,
						ctx context.Context,
						keys channel.Keys,
						timeRanges ...telem.TimeRange,
					) error,
				) {
					Expect(
						del(
							s.dist.Framer,
							ctx,
							s.keys,
							(10 * telem.SecondTS).Range(12*telem.SecondTS),
						),
					).To(Succeed())
					Expect(i.SeekFirst()).To(BeTrue())
					Expect(i.Next(telem.TimeSpanMax)).To(BeTrue())
					expectLast(i.Value(), s.keys[1], 22)
				},
					Entry("with DeleteTimeRange", (*framer.Service).DeleteTimeRange),
					Entry("with ExpireTimeRange", (*framer.Service).ExpireTimeRange),
				)
				It("Should delete all data in a time range", func(ctx SpecContext) {
					Expect(
						s.dist.Framer.DeleteTimeRange(ctx, s.keys, telem.TimeRangeMax),
					).To(Succeed())
					Expect(i.SeekFirst()).To(BeFalse())
				})
				It(
					"Should leave the data of a canceled delete in place",
					func(ctx SpecContext) {
						canceled, cancel := context.WithCancel(ctx)
						cancel()
						Expect(
							s.dist.Framer.DeleteTimeRange(
								canceled,
								s.keys,
								telem.TimeRangeMax,
							),
						).To(MatchError(context.Canceled))
						Expect(i.SeekFirst()).To(BeTrue())
						Expect(i.Next(telem.TimeSpanMax)).To(BeTrue())
						Expect(i.Value().Get(s.keys[0]).Len()).To(Equal(int64(3)))
					},
				)
				It(
					"Should be idempotent when deleting an empty range",
					func(ctx SpecContext) {
						emptyRange := (100 * telem.SecondTS).Range(200 * telem.SecondTS)
						Expect(
							s.dist.Framer.DeleteTimeRange(ctx, s.keys, emptyRange),
						).To(Succeed())
						Expect(i.SeekFirst()).To(BeTrue())
						Expect(i.Next(telem.TimeSpanMax)).To(BeTrue())
						Expect(i.Value().Get(s.keys[0]).Len()).To(Equal(int64(3)))
					},
				)
				It("Should skip free channels", func(ctx SpecContext) {
					free := MustSucceed(s.dist.CreateChannels(ctx, []channel.Channel{{
						Name:     "free",
						DataType: telem.Float32T,
						RawKey:   channel.FreeKey,
						Virtual:  true,
					}}))
					keys := channel.Keys{s.keys[0], free[0].Key()}
					Expect(
						s.dist.Framer.DeleteTimeRange(ctx, keys, telem.TimeRangeMax),
					).To(Succeed())
					Expect(i.SeekFirst()).To(BeTrue())
					Expect(i.Next(telem.TimeSpanMax)).To(BeTrue())
					Expect(i.Value().Get(s.keys[0]).Len()).To(BeZero())
					Expect(i.Value().Get(s.keys[1]).Len()).To(Equal(int64(3)))
				})
				It("Should skip virtual channels", func(ctx SpecContext) {
					virtual := channel.Channel{
						Name:     "virtual",
						DataType: telem.Float32T,
						Virtual:  true,
					}
					created := MustSucceed(
						s.dist.CreateChannels(ctx, []channel.Channel{virtual}),
					)
					keys := channel.Keys{s.keys[0], created[0].Key()}
					Expect(
						s.dist.Framer.DeleteTimeRange(ctx, keys, telem.TimeRangeMax),
					).To(Succeed())
					Expect(i.SeekFirst()).To(BeTrue())
					Expect(i.Next(telem.TimeSpanMax)).To(BeTrue())
					Expect(i.Value().Get(s.keys[0]).Len()).To(BeZero())
					Expect(i.Value().Get(s.keys[1]).Len()).To(Equal(int64(3)))
				})
				It(
					"Should be a no-op when no keys are provided",
					func(ctx SpecContext) {
						Expect(
							s.dist.Framer.DeleteTimeRange(ctx, nil, telem.TimeRangeMax),
						).To(Succeed())
						Expect(i.SeekFirst()).To(BeTrue())
						Expect(i.Next(telem.TimeSpanMax)).To(BeTrue())
						Expect(i.Value().Get(s.keys[0]).Len()).To(Equal(int64(3)))
					},
				)
			})
		})
		Describe("Held time range", func() {
			It("Should refuse a delete that reaches the time range of an open persist "+
				"only writer, naming the writer and the time range it holds", func(
				ctx SpecContext,
			) {
				subject := control.Subject{Key: "holder", Name: "Holder"}
				w := MustSucceed(s.dist.Framer.OpenWriter(ctx, writer.Config{
					ControlSubject: subject,
					Keys:           s.keys,
					Start:          10 * telem.SecondTS,
					Mode:           writer.ModePersistOnly,
				}))
				Expect(s.dist.Framer.DeleteTimeRange(
					ctx,
					s.keys[:1],
					(5 * telem.SecondTS).Range(30*telem.SecondTS),
				)).To(SatisfyAll(
					MatchError(control.ErrUnauthorized),
					MatchError(ContainSubstring(fmt.Sprintf(
						"cannot access time range %v because writer %v holds it",
						(10*telem.SecondTS).SpanRange(telem.Nanosecond),
						subject,
					))),
				))
				Expect(w.Close()).To(Succeed())
			})
			It("Should name the channel that a writer holds beside a channel that no "+
				"writer holds", func(ctx SpecContext) {
				chs := MustSucceed(s.dist.CreateChannels(ctx, []channel.Channel{
					{Name: "free_of_writers", DataType: telem.Float32T},
					{Name: "held", DataType: telem.Float32T},
				}))
				other, held := chs[0].Key(), chs[1].Key()
				subject := control.Subject{Key: "holder", Name: "Holder"}
				w := MustSucceed(s.dist.Framer.OpenWriter(ctx, writer.Config{
					ControlSubject: subject,
					Keys:           channel.Keys{held},
					Start:          10 * telem.SecondTS,
					Mode:           writer.ModePersistOnly,
				}))
				DeferCleanup(func() { Expect(w.Close()).To(Succeed()) })
				Expect(s.dist.Framer.DeleteTimeRange(
					ctx,
					channel.Keys{other, held},
					(10 * telem.SecondTS).Range(13*telem.SecondTS),
				)).To(SatisfyAll(
					MatchError(control.ErrUnauthorized),
					MatchError(HavePrefix(fmt.Sprintf(
						"channel <%d>: cannot access time range ",
						held,
					))),
				))
			})
		})
		Describe("Recording channel", func() {
			var key channel.Key
			BeforeEach(func(ctx SpecContext) {
				key = MustSucceed(s.dist.CreateChannels(ctx, []channel.Channel{
					{Name: "recording", DataType: telem.Int64T},
				}))[0].Key()
			})
			// write stores a sample of key at each of seconds, with its second as its
			// value.
			write := func(w *writer.Writer, seconds ...telem.TimeStamp) {
				GinkgoHelper()
				values := lo.Map(seconds, func(s telem.TimeStamp, _ int) int64 {
					return int64(s)
				})
				Expect(w.Write(frame.NewMulti(
					channel.Keys{w.Clocks()[key], key},
					[]telem.Series{
						telem.NewSeriesSecondsTSV(seconds...),
						telem.NewSeries(values),
					},
				))).To(BeTrue())
				MustCommit(w)
			}
			open := func(
				ctx context.Context,
				start telem.TimeStamp,
				mode writer.Mode,
			) *writer.Writer {
				GinkgoHelper()
				return MustSucceed(s.dist.Framer.OpenWriter(ctx, writer.Config{
					ControlSubject: testSubject,
					Keys:           channel.Keys{key},
					Start:          start * telem.SecondTS,
					Mode:           mode,
				}))
			}
			read := func(g Gomega, ctx context.Context) []int64 {
				GinkgoHelper()
				iter, err := s.dist.Framer.OpenIterator(ctx, iterator.Config{
					Keys: channel.Keys{key}, Bounds: telem.TimeRangeMax,
				})
				g.Expect(err).ToNot(HaveOccurred())
				defer func() { g.Expect(iter.Close()).To(Succeed()) }()
				var out []int64
				if iter.SeekFirst() && iter.Next(telem.TimeSpanMax) {
					for _, series := range iter.Value().Get(key).Series {
						out = append(out, series.Unmarshal[int64]()...)
					}
				}
				return out
			}
			remove := func(ctx context.Context) error {
				return s.dist.Framer.DeleteTimeRange(
					ctx, channel.Keys{key}, telem.TimeRangeMax,
				)
			}

			It(
				"Should delete all but its newest saved sample, and let the writer go on",
				func(ctx SpecContext) {
					w := open(ctx, 10, writer.ModePersistStream)
					write(w, 10, 11, 12)
					Eventually(ctx, func(g Gomega) {
						g.Expect(remove(ctx)).To(Succeed())
						g.Expect(read(g, ctx)).To(Equal([]int64{12}))
					}).Should(Succeed())
					write(w, 13)
					Expect(w.Close()).To(Succeed())
					Expect(read(Default, ctx)).To(Equal([]int64{12, 13}))
				},
			)

			It("Should refuse to delete newer data in the same call", func(
				ctx SpecContext,
			) {
				w := open(ctx, 20, writer.ModePersistOnly)
				write(w, 20, 21)
				Expect(w.Close()).To(Succeed())
				w = open(ctx, 10, writer.ModePersistStream)
				write(w, 10, 11)
				Eventually(ctx, func() error { return remove(ctx) }).Should(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(HavePrefix(fmt.Sprintf("channel <%d>: ", key))),
					MatchError(ContainSubstring(fmt.Sprintf(
						"the channel also holds newer data from %v", 20*telem.SecondTS,
					))),
				))
				Expect(w.Close()).To(Succeed())
				Expect(read(Default, ctx)).To(Equal([]int64{10, 11, 20, 21}))
			})
		})
		Describe("Channel not found", func() {
			Specify("By key", func(ctx SpecContext) {
				Expect(
					s.dist.Framer.DeleteTimeRange(
						ctx,
						channel.Keys{10},
						telem.TimeRangeMax,
					),
				).To(MatchError(cesium.ErrChannelNotFound))
			})
		})
	}
})

var _ = Describe("No channel resolver", func() {
	It("Should refuse a delete of a channel that is not free", func(ctx SpecContext) {
		n := testutil.NewNode(ctx)
		ch := MustSucceed(n.CreateChannels(ctx, newChannelSet()[:1]))[0]
		n.Framer.SetChannelResolver(nil)
		Expect(n.Framer.DeleteTimeRange(
			ctx,
			channel.Keys{ch.Key()},
			telem.TimeRangeMax,
		)).To(MatchError(
			"cannot delete a time range: no channel resolver configured",
		))
	})
})

// expectLast asserts that fr holds one sample of key, value at 12 s.
func expectLast(fr frame.Frame, key channel.Key, value int64) {
	GinkgoHelper()
	series := fr.Get(key).Series
	Expect(series).To(HaveLen(1))
	Expect(series[0]).To(MatchSeriesData(telem.NewSeriesV(value)))
	// The frame holds stamps for each alignment that its series have.
	Expect(fr.Get(channel.Key(series[0].Clock)).Series).To(ContainElement(SatisfyAll(
		WithTransform(
			telem.Series.AlignmentBounds,
			Equal(series[0].AlignmentBounds()),
		),
		MatchSeriesData(telem.NewSeriesSecondsTSV(12)),
	)))
}

type scenario struct {
	dist     testutil.Node
	closer   io.Closer
	name     string
	keys     channel.Keys
	channels []channel.Channel
	names    []string
}

func (s scenario) Close() error { return s.closer.Close() }

func newChannelSet() []channel.Channel {
	return []channel.Channel{
		{
			Name:     "test1",
			DataType: telem.Int64T,
		},
		{
			Name:     "test2",
			DataType: telem.Int64T,
		},
		{
			Name:     "test3",
			DataType: telem.Int64T,
		},
	}
}

func storageScenario(ctx context.Context) scenario {
	GinkgoHelper()
	channels := newChannelSet()
	dist := testutil.OpenNode(GinkgoT().Context())
	channels = MustSucceed(dist.CreateChannels(ctx, channels))
	keys := testutil.ChannelKeys(channels)
	names := lo.Map(channels, func(ch channel.Channel, _ int) string { return ch.Name })
	return scenario{
		name:     "Storage",
		keys:     keys,
		channels: channels,
		names:    names,
		dist:     dist,
		closer:   dist,
	}
}
