// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package writer_test

import (
	"context"
	"fmt"
	"io"
	"math/rand/v2"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/distribution"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/iterator"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/synnax/pkg/distribution/node"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/storage"
	"github.com/synnaxlabs/x/confluence"
	confluencetestutil "github.com/synnaxlabs/x/confluence/testutil"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

var _ = Describe("Writer", func() {
	Describe("Happy Path", Ordered, func() {
		scenarios := []func(context.Context) scenario{
			storageScenario,
			freeWriterScenario,
		}
		for i, sF := range scenarios {
			var s scenario
			BeforeAll(func(ctx SpecContext) {
				ShouldNotLeakGoroutines()
				s = DeferClose(sF(ctx))
			})
			Specify(fmt.Sprintf("Scenario: %v - Happy Path", i), func(ctx SpecContext) {
				writer := MustOpen(s.dist.Framer.OpenWriter(ctx, writer.Config{
					Keys:           s.keys,
					Start:          10 * telem.SecondTS,
					Sync:           new(true),
					ControlSubject: testSubject,
				}))
				Expect(writer.Write(frame.NewMulti(
					s.keys,
					[]telem.Series{
						telem.NewSeriesV[int64](1, 2, 3),
						telem.NewSeriesV[int64](3, 4, 5),
						telem.NewSeriesV[int64](5, 6, 7),
					},
				))).To(BeTrue())
				MustCommit(writer)
				Expect(writer.Write(frame.NewMulti(
					s.keys,
					[]telem.Series{
						telem.NewSeriesV[int64](1, 2, 3),
						telem.NewSeriesV[int64](3, 4, 5),
						telem.NewSeriesV[int64](5, 6, 7),
					},
				))).To(BeTrue())
				MustCommit(writer)
			})
		}
	})

	Describe("Variable Channels", Ordered, func() {
		var (
			s     scenario
			idxCh channel.Channel
			strCh channel.Channel
		)
		BeforeAll(func(ctx SpecContext) {
			ShouldNotLeakGoroutines()
			node := testutil.OpenNode(GinkgoT().Context())
			idxCh = channel.Channel{
				Name:     "variable_time",
				IsIndex:  true,
				DataType: telem.TimestampT,
			}
			idxCh = MustSucceed(node.CreateChannels(ctx, []channel.Channel{idxCh}))[0]
			strCh = channel.Channel{
				Name:       "variable_str",
				DataType:   telem.StringT,
				LocalIndex: idxCh.LocalKey,
			}
			strCh = MustSucceed(node.CreateChannels(ctx, []channel.Channel{strCh}))[0]
			s = DeferClose(scenario{
				dist:   node,
				closer: node,
				name:   "Variable",
				keys:   []channel.Key{idxCh.Key(), strCh.Key()},
			})
		})
		It("Should write and read persisted string data", func(ctx SpecContext) {
			w := MustOpen(s.dist.Framer.OpenWriter(ctx, writer.Config{
				Keys:           s.keys,
				Start:          10 * telem.SecondTS,
				Sync:           new(true),
				ControlSubject: testSubject,
			}))
			Expect(w.Write(frame.NewMulti(
				s.keys,
				[]telem.Series{
					telem.NewSeriesSecondsTSV(10, 11, 12),
					telem.NewSeriesV("hello", "world", "foo"),
				},
			))).To(BeTrue())
			MustCommit(w)
			iter := MustSucceed(s.dist.Framer.OpenIterator(ctx, iterator.Config{
				Keys:   []channel.Key{strCh.Key()},
				Bounds: telem.TimeRangeMax,
			}))
			Expect(iter.SeekFirst()).To(BeTrue())
			Expect(iter.Next(telem.TimeSpanMax)).To(BeTrue())
			Expect(
				SeriesAt(iter.Value(), 0).Unmarshal[string](),
			).To(Equal([]string{"hello", "world", "foo"}))
			Expect(iter.Close()).To(Succeed())
		})
		It("Should write mixed fixed and variable channels", func(ctx SpecContext) {
			floatCh := channel.Channel{
				Name:       "variable_float",
				DataType:   telem.Float64T,
				LocalIndex: idxCh.LocalKey,
			}
			floatCh = MustSucceed(
				s.dist.CreateChannels(ctx, []channel.Channel{floatCh}),
			)[0]
			keys := []channel.Key{idxCh.Key(), floatCh.Key(), strCh.Key()}
			w := MustOpen(s.dist.Framer.OpenWriter(ctx, writer.Config{
				Keys:           keys,
				Start:          20 * telem.SecondTS,
				Sync:           new(true),
				ControlSubject: testSubject,
			}))
			Expect(w.Write(frame.NewMulti(
				keys,
				[]telem.Series{
					telem.NewSeriesSecondsTSV(20, 21, 22),
					telem.NewSeriesV(1.1, 2.2, 3.3),
					telem.NewSeriesV("a", "b", "c"),
				},
			))).To(BeTrue())
			MustCommit(w)
			iter := MustSucceed(s.dist.Framer.OpenIterator(ctx, iterator.Config{
				Keys:   []channel.Key{strCh.Key()},
				Bounds: (20 * telem.SecondTS).Range(23 * telem.SecondTS),
			}))
			Expect(iter.SeekFirst()).To(BeTrue())
			Expect(iter.Next(telem.TimeSpanMax)).To(BeTrue())
			Expect(
				SeriesAt(iter.Value(), 0).Unmarshal[string](),
			).To(Equal([]string{"a", "b", "c"}))
			Expect(iter.Close()).To(Succeed())
		})
	})

	Describe("Canceled Context", Ordered, func() {
		var s scenario
		BeforeAll(func(ctx SpecContext) {
			ShouldNotLeakGoroutines()
			s = DeferClose(storageScenario(ctx))
		})
		DescribeTable("Should return ErrClosed when the pipeline ends first",
			func(ctx SpecContext, exec func(*writer.Writer, frame.Frame)) {
				cfg := writer.Config{
					Keys:              s.keys,
					Start:             10 * telem.SecondTS,
					Authorities:       []control.Authority{control.AuthorityAbsolute},
					ErrOnUnauthorized: new(true),
					Sync:              new(true),
					ControlSubject:    testSubject,
				}
				cCtx, cancel := context.WithCancel(ctx)
				defer cancel()
				w := MustSucceed(s.dist.Framer.OpenWriter(cCtx, cfg))
				cancel()
				Eventually(ctx, func() error {
					next, err := s.dist.Framer.OpenWriter(ctx, cfg)
					if err != nil {
						return err
					}
					return next.Close()
				}).Should(Succeed())
				exec(w, frame.NewMulti(s.keys, []telem.Series{
					telem.NewSeriesV[int64](1),
					telem.NewSeriesV[int64](2),
					telem.NewSeriesV[int64](3),
				}))
				Expect(w.Close()).To(Succeed())
			},
			Entry("Write", func(w *writer.Writer, fr frame.Frame) {
				GinkgoHelper()
				Expect(w.Write(fr)).Error().To(MatchError(writer.ErrClosed))
			}),
			Entry("Commit", func(w *writer.Writer, _ frame.Frame) {
				GinkgoHelper()
				Expect(w.Commit()).Error().To(MatchError(writer.ErrClosed))
			}),
		)
	})

	Describe("Open Errors", Ordered, func() {
		var s scenario
		BeforeAll(func(ctx SpecContext) {
			ShouldNotLeakGoroutines()
			s = DeferClose(storageScenario(ctx))
		})
		It("Should return an error if no keys are provided", func(ctx SpecContext) {
			Expect(s.dist.Framer.OpenWriter(ctx, writer.Config{
				Keys:           []channel.Key{},
				Start:          10 * telem.SecondTS,
				Sync:           new(true),
				ControlSubject: testSubject,
			})).Error().To(MatchError(ContainSubstring("keys: must be non-empty")))
		})
		It("Should return an error if the subject has no name", func(ctx SpecContext) {
			Expect(s.dist.Framer.OpenWriter(ctx, writer.Config{
				ControlSubject: control.Subject{Key: "unnamed"},
				Keys:           s.keys,
				Start:          10 * telem.SecondTS,
				Sync:           new(true),
			})).Error().To(MatchError(ContainSubstring("control_subject.name: required")))
		})
		It("Should return an error for an unknown mode", func(ctx SpecContext) {
			Expect(s.dist.Framer.OpenWriter(ctx, writer.Config{
				Keys:           s.keys,
				Start:          10 * telem.SecondTS,
				Mode:           writer.ModeStreamOnly + 1,
				Sync:           new(true),
				ControlSubject: testSubject,
			})).Error().To(MatchError(ContainSubstring("mode: unknown writer mode 4")))
		})
		It(
			"Should return an error if a provided key has no storage channel",
			func(ctx SpecContext) {
				Expect(s.dist.Framer.OpenWriter(ctx, writer.Config{
					Keys:           []channel.Key{channel.NewKey(1, 22), s.keys[0]},
					Start:          10 * telem.SecondTS,
					Sync:           new(true),
					ControlSubject: testSubject,
				})).Error().To(SatisfyAll(
					MatchError(query.ErrNotFound),
					MatchError(ContainSubstring("not found")),
				))
			},
		)
		It("Should return an error if a free key has no record", func(ctx SpecContext) {
			free := channel.NewKey(node.KeyFree, 22)
			Expect(s.dist.Framer.OpenWriter(ctx, writer.Config{
				Keys:           []channel.Key{free},
				Start:          10 * telem.SecondTS,
				ControlSubject: testSubject,
			})).Error().To(SatisfyAll(
				MatchError(query.ErrNotFound),
				MatchError(HavePrefix(fmt.Sprintf("channel <%d>: ", free))),
			))
		})
		DescribeTable(
			"Should open a session that writes a data channel that the writer of another "+
				"session holds",
			func(ctx SpecContext, sharedFirst bool) {
				st := MustSucceed(storage.OpenLayer(ctx, storage.LayerConfig{
					InMemory: new(true),
				}))
				DeferCleanup(
					func(ctx SpecContext) { Expect(st.Close(ctx)).To(Succeed()) },
				)
				DeferCleanup(StartRun(st.Run))
				host := testutil.NewNode(ctx, distribution.LayerConfig{Storage: st})
				idx := MustSucceed(host.CreateChannels(ctx, []channel.Channel{{
					Name:        "time",
					IsIndex:     true,
					DataType:    telem.TimestampT,
					Leaseholder: 1,
				}}))[0]
				data := MustSucceed(host.CreateChannels(ctx, []channel.Channel{{
					Name:        "data",
					LocalIndex:  idx.LocalKey,
					DataType:    telem.Int64T,
					Leaseholder: 1,
				}}))[0]
				shared := channel.Keys{idx.Key(), data.Key()}
				own := channel.Keys{data.Key()}
				liveKeys, otherKeys := shared, own
				if !sharedFirst {
					liveKeys, otherKeys = own, shared
				}
				live := MustSucceed(host.Framer.OpenWriter(ctx, writer.Config{
					ControlSubject: control.Subject{Key: "live", Name: "Live"},
					Keys:           liveKeys,
					Start:          10 * telem.SecondTS,
					Sync:           new(true),
				}))
				other := MustSucceed(host.Framer.OpenWriter(ctx, writer.Config{
					ControlSubject: testSubject,
					Keys:           otherKeys,
					Start:          10 * telem.SecondTS,
					Sync:           new(true),
				}))
				Expect(other.Close()).To(Succeed())
				Expect(live.Close()).To(Succeed())
			},
			Entry("after the writer of its clock", true),
			Entry("before the writer of its clock", false),
		)
	})

	Describe("Requests", func() {
		It("Should reject an unknown command", func(ctx SpecContext) {
			host := testutil.NewNode(ctx)
			keys := channel.KeysFromChannels(
				MustSucceed(host.CreateChannels(ctx, []channel.Channel{{
					Name:     "unknown_time",
					IsIndex:  true,
					DataType: telem.TimestampT,
				}})),
			)
			w := MustSucceed(host.Framer.NewStreamWriter(ctx, writer.Config{
				Keys:           keys,
				Start:          10 * telem.SecondTS,
				ControlSubject: testSubject,
			}))
			sCtx, cancel := signal.Isolated()
			defer cancel()
			in, out := confluencetestutil.Attach(w, 1)
			w.Flow(sCtx, confluence.CloseOutputInletsOnExit())
			in.Inlet() <- writer.Request{Command: writer.Command(9)}
			var res writer.Response
			Eventually(ctx, out.Outlet()).Should(Receive(&res))
			Expect(res.Err).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("invalid writer command")),
			))
			in.Close()
			Expect(sCtx.Wait()).To(MatchError(validate.ErrValidation))
		})
	})

	Describe("Write Group Propagation", func() {
		DescribeTable(
			"Should propagate the writer's group to the streamer response",
			func(ctx SpecContext, open func(context.Context) scenario) {
				s := DeferClose(open(ctx))
				streamer := MustSucceed(s.dist.Framer.NewStreamer(framer.StreamerConfig{
					Keys:        s.keys,
					SendOpenAck: new(true),
				}))
				_, out := confluencetestutil.Attach(streamer, 10)
				sCtx, cancel := signal.WithCancel(ctx)
				defer cancel()
				streamer.Flow(sCtx)
				var res framer.StreamerResponse
				Eventually(ctx, out.Outlet()).Should(Receive(&res))
				w := MustOpen(s.dist.Framer.OpenWriter(ctx, writer.Config{
					Keys:           s.keys,
					Start:          10 * telem.SecondTS,
					Sync:           new(true),
					ControlSubject: control.Subject{Group: 42, Name: "test_writer"},
				}))
				Expect(w.Write(frame.NewMulti(
					s.keys,
					[]telem.Series{
						telem.NewSeriesV[int64](1, 2, 3),
						telem.NewSeriesV[int64](3, 4, 5),
						telem.NewSeriesV[int64](5, 6, 7),
					},
				))).To(BeTrue())
				Eventually(ctx, out.Outlet()).Should(Receive(&res))
				Expect(res.Group).To(Equal(uint32(42)))
			},
			Entry("Storage", storageScenario),
			Entry("Free", freeWriterScenario),
		)
		DescribeTable(
			"Should set group to zero when the writer has no group",
			func(ctx SpecContext, open func(context.Context) scenario) {
				s := DeferClose(open(ctx))
				streamer := MustSucceed(s.dist.Framer.NewStreamer(framer.StreamerConfig{
					Keys:        s.keys,
					SendOpenAck: new(true),
				}))
				_, out := confluencetestutil.Attach(streamer, 10)
				sCtx, cancel := signal.WithCancel(ctx)
				defer cancel()
				streamer.Flow(sCtx)
				var res framer.StreamerResponse
				Eventually(ctx, out.Outlet()).Should(Receive(&res))
				w := MustOpen(s.dist.Framer.OpenWriter(ctx, writer.Config{
					Keys:           s.keys,
					Start:          10 * telem.SecondTS,
					Sync:           new(true),
					ControlSubject: testSubject,
				}))
				Expect(w.Write(frame.NewMulti(
					s.keys,
					[]telem.Series{
						telem.NewSeriesV[int64](1, 2, 3),
						telem.NewSeriesV[int64](3, 4, 5),
						telem.NewSeriesV[int64](5, 6, 7),
					},
				))).To(BeTrue())
				Eventually(ctx, out.Outlet()).Should(Receive(&res))
				Expect(res.Group).To(Equal(uint32(0)))
			},
			Entry("Storage", storageScenario),
			Entry("Free", freeWriterScenario),
		)
	})

	Describe("Free Write Group Isolation", func() {
		It(
			"Should propagate distinct groups from different writers",
			func(ctx SpecContext) {
				s := DeferClose(freeWriterScenario(ctx))
				streamer := MustSucceed(s.dist.Framer.NewStreamer(framer.StreamerConfig{
					Keys:        s.keys,
					SendOpenAck: new(true),
				}))
				_, out := confluencetestutil.Attach(streamer, 10)
				sCtx, cancel := signal.WithCancel(ctx)
				defer cancel()
				streamer.Flow(sCtx)
				var res framer.StreamerResponse
				Eventually(ctx, out.Outlet()).Should(Receive(&res))
				w1 := MustOpen(s.dist.Framer.OpenWriter(ctx, writer.Config{
					Keys:           s.keys,
					Start:          10 * telem.SecondTS,
					Sync:           new(true),
					ControlSubject: control.Subject{Group: 10, Name: "test_writer"},
				}))
				w2 := MustOpen(s.dist.Framer.OpenWriter(ctx, writer.Config{
					Keys:           s.keys,
					Start:          10 * telem.SecondTS,
					Sync:           new(true),
					ControlSubject: control.Subject{Group: 20, Name: "test_writer"},
				}))
				Expect(w1.Write(frame.NewMulti(
					s.keys,
					[]telem.Series{
						telem.NewSeriesV[int64](1, 2, 3),
						telem.NewSeriesV[int64](3, 4, 5),
						telem.NewSeriesV[int64](5, 6, 7),
					},
				))).To(BeTrue())
				Eventually(ctx, out.Outlet()).Should(Receive(&res))
				Expect(res.Group).To(Equal(uint32(10)))
				Expect(w2.Write(frame.NewMulti(
					s.keys,
					[]telem.Series{
						telem.NewSeriesV[int64](8, 9, 10),
						telem.NewSeriesV[int64](11, 12, 13),
						telem.NewSeriesV[int64](14, 15, 16),
					},
				))).To(BeTrue())
				Eventually(ctx, out.Outlet()).Should(Receive(&res))
				Expect(res.Group).To(Equal(uint32(20)))
			},
		)
	})

	Describe("End Domain", func() {
		It(
			"Should end the domain of an index",
			func(ctx SpecContext) {
				host := testutil.NewNode(ctx)
				idx := MustSucceed(host.CreateChannels(ctx, []channel.Channel{{
					Name:     "local_time",
					IsIndex:  true,
					DataType: telem.TimestampT,
				}}))[0]
				data := MustSucceed(host.CreateChannels(ctx, []channel.Channel{{
					Name:       "local",
					DataType:   telem.Int64T,
					LocalIndex: idx.LocalKey,
				}}))[0]
				keys := channel.Keys{idx.Key(), data.Key()}
				frameAt := func(seconds ...telem.TimeStamp) frame.Frame {
					stamps := make([]telem.TimeStamp, len(seconds))
					values := make([]int64, len(seconds))
					for i, s := range seconds {
						stamps[i] = s * telem.SecondTS
						values[i] = int64(s)
					}
					return frame.NewMulti(keys, []telem.Series{
						telem.NewSeries(stamps),
						telem.NewSeries(values),
					})
				}
				w := MustSucceed(host.Framer.OpenWriter(ctx, writer.Config{
					Keys:           keys,
					Start:          10 * telem.SecondTS,
					Sync:           new(true),
					ControlSubject: testSubject,
				}))
				Expect(w.Write(frameAt(10, 11))).To(BeTrue())
				MustCommit(w)
				Expect(w.EndDomain(channel.Keys{idx.Key()})).To(BeTrue())
				Expect(w.Write(frameAt(20, 21))).To(BeTrue())
				MustCommit(w)
				fill := MustSucceed(host.Framer.OpenWriter(ctx, writer.Config{
					Keys:           keys,
					Start:          12 * telem.SecondTS,
					Mode:           writer.ModePersistOnly,
					Sync:           new(true),
					ControlSubject: testSubject,
				}))
				Expect(fill.Write(frameAt(12, 13))).To(BeTrue())
				MustCommit(fill)
				Expect(fill.Close()).To(Succeed())
				Expect(w.Close()).To(Succeed())
			},
		)
		It(
			"Should return false when another writer holds control",
			func(ctx SpecContext) {
				host := testutil.NewNode(ctx)
				keys := channel.KeysFromChannels(
					MustSucceed(host.CreateChannels(ctx, []channel.Channel{{
						Name:     "host_time",
						IsIndex:  true,
						DataType: telem.TimestampT,
					}})),
				)
				w := MustSucceed(host.Framer.OpenWriter(ctx, writer.Config{
					ControlSubject: control.Subject{Key: "low", Name: "low"},
					Keys:           keys,
					Start:          10 * telem.SecondTS,
					Authorities:    []control.Authority{1},
					Sync:           new(true),
				}))
				holder := MustSucceed(host.Framer.OpenWriter(ctx, writer.Config{
					ControlSubject: control.Subject{Key: "high", Name: "high"},
					Keys:           keys,
					Start:          10 * telem.SecondTS,
					Authorities:    []control.Authority{control.AuthorityAbsolute},
					Sync:           new(true),
				}))
				Expect(holder.Write(frame.NewMulti(
					keys,
					[]telem.Series{telem.NewSeriesSecondsTSV(10)},
				))).To(BeTrue())
				Expect(w.EndDomain(keys)).To(BeFalse())
				Expect(holder.Close()).To(Succeed())
				Expect(w.Close()).To(Succeed())
			},
		)
		It("Should return no end from a commit that fails", func(ctx SpecContext) {
			gw := testutil.NewNode(ctx)
			// Commits walk a map of indexes, so most commit before the one that fails.
			channels := make([]channel.Channel, 8)
			series := make([]telem.Series, len(channels))
			for i := range channels {
				channels[i] = channel.Channel{
					Name:        fmt.Sprintf("time_%d", i),
					IsIndex:     true,
					DataType:    telem.TimestampT,
					Leaseholder: 1,
				}
				series[i] = telem.NewSeriesSecondsTSV(1, 30)
			}
			keys := channel.KeysFromChannels(
				MustSucceed(gw.CreateChannels(ctx, channels)),
			)
			live := MustSucceed(gw.Framer.OpenWriter(ctx, writer.Config{
				ControlSubject: control.Subject{Key: "live", Name: "Live"},
				Keys:           keys[:1],
				Start:          10 * telem.SecondTS,
				Sync:           new(true),
			}))
			fill := MustSucceed(gw.Framer.OpenWriter(ctx, writer.Config{
				Keys:             keys,
				Start:            1 * telem.SecondTS,
				Mode:             writer.ModePersistOnly,
				EnableAutoCommit: new(false),
				Sync:             new(true),
				ControlSubject:   testSubject,
			}))
			Expect(fill.Write(frame.NewMulti(keys, series))).To(BeTrue())
			Expect(fill.Commit()).Error().To(And(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("cannot write to time range")),
				MatchError(ContainSubstring("because writer [Live]<live> holds it")),
			))
			Expect(fill.Close()).To(MatchError(validate.ErrValidation))
			Expect(live.Close()).To(Succeed())
		})
		It(
			"Should report a commit without control",
			func(ctx SpecContext) {
				host := testutil.NewNode(ctx)
				keys := channel.KeysFromChannels(
					MustSucceed(host.CreateChannels(ctx, []channel.Channel{
						{Name: "held_time", IsIndex: true, DataType: telem.TimestampT},
						{Name: "free_time", IsIndex: true, DataType: telem.TimestampT},
					})),
				)
				frameAt := func(second telem.TimeStamp) frame.Frame {
					return frame.NewMulti(keys, []telem.Series{
						telem.NewSeriesSecondsTSV(second),
						telem.NewSeriesSecondsTSV(second),
					})
				}
				w := MustSucceed(host.Framer.OpenWriter(ctx, writer.Config{
					ControlSubject:   control.Subject{Key: "low", Name: "low"},
					Keys:             keys,
					Start:            10 * telem.SecondTS,
					Authorities:      []control.Authority{1},
					EnableAutoCommit: new(false),
					Sync:             new(true),
				}))
				Expect(w.Write(frameAt(10))).To(BeTrue())
				holder := MustSucceed(host.Framer.OpenWriter(ctx, writer.Config{
					ControlSubject: control.Subject{Key: "high", Name: "high"},
					Keys:           channel.Keys{keys[0]},
					Start:          10 * telem.SecondTS,
					Authorities:    []control.Authority{control.AuthorityAbsolute},
					Sync:           new(true),
				}))
				end, authorized := MustSucceed2(w.Commit())
				Expect(authorized).To(BeFalse())
				Expect(end).To(BeZero())
				Expect(holder.Close()).To(Succeed())
				Expect(w.Write(frameAt(11))).To(BeTrue())
				Expect(MustCommit(w)).To(Equal(11*telem.SecondTS + 1))
				Expect(w.Close()).To(Succeed())
			},
		)
		It("Should report a commit that fails", func(ctx SpecContext) {
			host := testutil.NewNode(ctx)
			idx := MustSucceed(host.CreateChannels(ctx, []channel.Channel{{
				Name:        "time",
				IsIndex:     true,
				DataType:    telem.TimestampT,
				Leaseholder: 1,
			}}))[0]
			keys := channel.Keys{idx.Key()}
			live := MustSucceed(host.Framer.OpenWriter(ctx, writer.Config{
				ControlSubject: control.Subject{Key: "live", Name: "Live"},
				Keys:           keys,
				Start:          10 * telem.SecondTS,
				Sync:           new(true),
			}))
			fill := MustSucceed(host.Framer.OpenWriter(ctx, writer.Config{
				Keys:             keys,
				Start:            1 * telem.SecondTS,
				Mode:             writer.ModePersistOnly,
				EnableAutoCommit: new(false),
				Sync:             new(true),
				ControlSubject:   testSubject,
			}))
			Expect(fill.Write(frame.NewMulti(keys, []telem.Series{
				telem.NewSeriesSecondsTSV(1, 30),
			}))).To(BeTrue())
			Expect(fill.EndDomain(keys)).Error().To(And(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("cannot write to time range")),
				MatchError(ContainSubstring("because writer [Live]<live> holds it")),
			))
			Expect(fill.Close()).To(MatchError(validate.ErrValidation))
			Expect(live.Close()).To(Succeed())
		})
		It(
			"Should name the writer that holds the time range of a write that fails",
			func(ctx SpecContext) {
				host := testutil.NewNode(ctx)
				idx := MustSucceed(host.CreateChannels(ctx, []channel.Channel{{
					Name:        "time",
					IsIndex:     true,
					DataType:    telem.TimestampT,
					Leaseholder: 1,
				}}))[0]
				keys := channel.Keys{idx.Key()}
				live := MustSucceed(host.Framer.OpenWriter(ctx, writer.Config{
					ControlSubject: control.Subject{Key: "live", Name: "Live"},
					Keys:           keys,
					Start:          10 * telem.SecondTS,
					Sync:           new(true),
				}))
				fill := MustSucceed(host.Framer.OpenWriter(ctx, writer.Config{
					ControlSubject: testSubject,
					Keys:           keys,
					Start:          1 * telem.SecondTS,
					Mode:           writer.ModePersistOnly,
					Sync:           new(true),
				}))
				Expect(fill.Write(frame.NewMulti(keys, []telem.Series{
					telem.NewSeriesSecondsTSV(1, 30),
				}))).Error().To(And(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring("cannot write to time range")),
					MatchError(
						ContainSubstring("because writer [Live]<live> holds it"),
					),
				))
				Expect(fill.Close()).To(MatchError(validate.ErrValidation))
				Expect(live.Close()).To(Succeed())
			},
		)
		It("Should acknowledge a writer of free channels", func(ctx SpecContext) {
			s := freeWriterScenario(ctx)
			defer func() { Expect(s.Close()).To(Succeed()) }()
			w := MustSucceed(s.dist.Framer.OpenWriter(ctx, writer.Config{
				Keys:           s.keys,
				Start:          10 * telem.SecondTS,
				Sync:           new(true),
				ControlSubject: testSubject,
			}))
			Expect(w.EndDomain(s.keys)).To(BeTrue())
			Expect(w.Close()).To(Succeed())
		})
	})

	Describe("Several Clocks", func() {
		It(
			"Should commit no clock of a frame and break the writer when auto-commit "+
				"meets a failure in a later clock",
			func(ctx SpecContext) {
				st := MustSucceed(storage.OpenLayer(ctx, storage.LayerConfig{
					InMemory: new(true),
				}))
				DeferCleanup(
					func(ctx SpecContext) { Expect(st.Close(ctx)).To(Succeed()) },
				)
				DeferCleanup(StartRun(st.Run))
				host := testutil.NewNode(ctx, distribution.LayerConfig{Storage: st})
				create := func(ch channel.Channel) channel.Channel {
					GinkgoHelper()
					return MustSucceed(host.CreateChannels(ctx, []channel.Channel{ch}))[0]
				}
				idx1 := create(channel.Channel{
					Name:     "time_1",
					IsIndex:  true,
					DataType: telem.TimestampT,
				})
				data1 := create(channel.Channel{
					Name:       "data_1",
					DataType:   telem.Int64T,
					LocalIndex: idx1.LocalKey,
				})
				idx2 := create(channel.Channel{
					Name:     "time_2",
					IsIndex:  true,
					DataType: telem.TimestampT,
				})
				data2 := create(channel.Channel{
					Name:       "data_2",
					DataType:   telem.Int64T,
					LocalIndex: idx2.LocalKey,
				})
				keys := channel.Keys{idx1.Key(), data1.Key(), idx2.Key(), data2.Key()}
				w := MustSucceed(host.Framer.OpenWriter(ctx, writer.Config{
					Keys:             keys,
					Start:            10 * telem.SecondTS,
					EnableAutoCommit: new(true),
					Sync:             new(true),
					ControlSubject:   testSubject,
				}))
				failed := MatchError(validate.ErrValidation)
				Expect(w.Write(frame.NewMulti(keys, []telem.Series{
					telem.NewSeriesSecondsTSV(10, 11, 12),
					telem.NewSeriesV[int64](1, 2, 3),
					telem.NewSeriesSecondsTSV(10, 11),
					telem.NewSeriesV[int64](4, 5, 6),
				}))).Error().To(failed)
				fr := MustSucceed(host.Storage.TS.Read(
					ctx,
					telem.TimeRangeMax,
					uint32(data1.Key()),
					uint32(data2.Key()),
				))
				Expect(fr.Get(uint32(data1.Key())).Series).To(BeEmpty())
				Expect(fr.Get(uint32(data2.Key())).Series).To(BeEmpty())
				Expect(w.Commit()).Error().To(failed)
				Expect(w.Close()).To(failed)
			},
		)
	})

	Describe("Control", func() {
		// openLayerNode opens a node on an in-memory storage layer. A nil tsFS gives
		// the time-series engine a new memory file system.
		openLayerNode := func(
			ctx SpecContext,
			ins alamos.Instrumentation,
			tsFS xfs.FS,
		) testutil.Node {
			GinkgoHelper()
			st := MustSucceed(storage.OpenLayer(ctx, storage.LayerConfig{
				InMemory: new(true),
				TSFS:     tsFS,
				Random:   rand.NewPCG(1, 2),
			}))
			DeferCleanup(
				func(ctx SpecContext) { Expect(st.Close(ctx)).To(Succeed()) },
			)
			DeferCleanup(StartRun(st.Run))
			return testutil.NewNode(ctx, distribution.LayerConfig{
				Storage:         st,
				Instrumentation: ins,
			})
		}
		DescribeTable(
			"Should report a refused write once and keep the end of a commit with control",
			func(ctx SpecContext, sync bool) {
				host := testutil.NewNode(ctx)
				keys := channel.KeysFromChannels(
					MustSucceed(host.CreateChannels(ctx, []channel.Channel{{
						Name:     "refused_time",
						IsIndex:  true,
						DataType: telem.TimestampT,
					}})),
				)
				open := func(key string, authority control.Authority) *writer.Writer {
					GinkgoHelper()
					return MustSucceed(host.Framer.OpenWriter(ctx, writer.Config{
						ControlSubject: control.Subject{
							Key:  key,
							Name: "test_writer",
						},
						Keys:             keys,
						Start:            10 * telem.SecondTS,
						Authorities:      []control.Authority{authority},
						EnableAutoCommit: new(false),
						Sync:             new(sync),
					}))
				}
				frameAt := func(second telem.TimeStamp) frame.Frame {
					return frame.NewMulti(
						keys,
						[]telem.Series{telem.NewSeriesSecondsTSV(second)},
					)
				}
				low := open("low", 1)
				Expect(low.Write(frameAt(10))).To(BeTrue())
				Expect(MustCommit(low)).To(Equal(10*telem.SecondTS + 1))
				high := open("high", 2)
				Expect(low.Write(frameAt(11))).To(Equal(!sync))
				// A synchronous command orders the write before control returns.
				Expect(low.SetAuthority(writer.Config{
					Authorities:    []control.Authority{1},
					ControlSubject: testSubject,
				})).To(Succeed())
				Expect(high.Close()).To(Succeed())
				Expect(low.Write(frameAt(12))).To(BeTrue())
				end, authorized := MustSucceed2(low.Commit())
				Expect(authorized).To(BeFalse())
				Expect(end).To(Equal(12*telem.SecondTS + 1))
				Expect(low.Write(frameAt(13))).To(BeTrue())
				Expect(MustCommit(low)).To(Equal(13*telem.SecondTS + 1))
				Expect(low.Close()).To(Succeed())
				iter := MustSucceed(host.Framer.OpenIterator(ctx, iterator.Config{
					Keys:   keys,
					Bounds: telem.TimeRangeMax,
				}))
				Expect(iter.SeekFirst()).To(BeTrue())
				Expect(iter.Next(telem.TimeSpanMax)).To(BeTrue())
				Expect(iter.Value().Get(keys[0]).Len()).To(Equal(int64(3)))
				Expect(iter.Close()).To(Succeed())
			},
			Entry("sync", true),
			Entry("async", false),
		)
		It(
			"Should report a refused write that landed in the index of one clock once, "+
				"and authorize the later commits of another clock",
			func(ctx SpecContext) {
				host := testutil.NewNode(ctx)
				create := func(ch channel.Channel) channel.Key {
					GinkgoHelper()
					return MustSucceed(host.CreateChannels(ctx, []channel.Channel{ch}))[0].
						Key()
				}
				clock := func(name string) (index, data channel.Key) {
					GinkgoHelper()
					index = create(channel.Channel{
						Name:     name + "_time",
						IsIndex:  true,
						DataType: telem.TimestampT,
					})
					data = create(channel.Channel{
						Name:       name,
						DataType:   telem.Int64T,
						LocalIndex: index.LocalKey(),
					})
					return index, data
				}
				idx1, data1 := clock("controlled")
				idx2, data2 := clock("refused")
				open := func(
					key string,
					authority control.Authority,
					keys channel.Keys,
				) *writer.Writer {
					GinkgoHelper()
					return MustOpen(host.Framer.OpenWriter(ctx, writer.Config{
						ControlSubject:   control.Subject{Key: key, Name: key},
						Keys:             keys,
						Start:            10 * telem.SecondTS,
						Authorities:      []control.Authority{authority},
						EnableAutoCommit: new(false),
						Sync:             new(true),
					}))
				}
				w := open("clocks", 100, channel.Keys{idx1, data1, idx2, data2})
				open("values", 200, channel.Keys{data2})
				frameAt := func(index, data channel.Key, at telem.TimeStamp) frame.Frame {
					return frame.NewMulti(channel.Keys{index, data}, []telem.Series{
						telem.NewSeriesSecondsTSV(at),
						telem.NewSeriesV(int64(at)),
					})
				}
				Expect(w.Write(frameAt(idx2, data2, 10))).To(BeFalse())
				Expect(w.Write(frameAt(idx1, data1, 10))).To(BeTrue())
				_, authorized := MustSucceed2(w.Commit())
				Expect(authorized).To(BeFalse(), "reports the refused write")
				for at := telem.TimeStamp(11); at < 13; at++ {
					Expect(w.Write(frameAt(idx1, data1, at))).To(BeTrue())
					Expect(MustCommit(w)).To(Equal(at*telem.SecondTS + 1))
				}
			},
		)
		It(
			"Should hand off control to a waiting writer when a writer's context is canceled",
			func(ctx SpecContext) {
				host := testutil.NewNode(ctx)
				idx := MustSucceed(host.CreateChannels(ctx, []channel.Channel{{
					Name:     "handoff_time",
					IsIndex:  true,
					DataType: telem.TimestampT,
				}}))[0]
				data := MustSucceed(host.CreateChannels(ctx, []channel.Channel{{
					Name:       "handoff",
					DataType:   telem.Int16T,
					LocalIndex: idx.LocalKey,
				}}))[0]
				keys := channel.Keys{idx.Key(), data.Key()}
				frameAt := func(values []int16, seconds ...telem.TimeStamp) frame.Frame {
					return frame.NewMulti(keys, []telem.Series{
						telem.NewSeriesSecondsTSV(seconds...),
						telem.NewSeries(values),
					})
				}
				open := func(
					ctx context.Context,
					key string,
					authority control.Authority,
				) *writer.Writer {
					GinkgoHelper()
					return MustSucceed(host.Framer.OpenWriter(ctx, writer.Config{
						ControlSubject: control.Subject{Key: key, Name: "test_writer"},
						Keys:           keys,
						Start:          10 * telem.SecondTS,
						Authorities:    []control.Authority{authority},
						Sync:           new(true),
					}))
				}
				firstCtx, cancel := context.WithCancel(ctx)
				defer cancel()
				first := open(firstCtx, "first", control.AuthorityAbsolute-2)
				second := open(ctx, "second", control.AuthorityAbsolute-3)
				Expect(first.Write(frameAt([]int16{1, 2, 3}, 10, 11, 12))).To(BeTrue())
				cancel()
				Expect(first.Close()).To(Succeed())
				Expect(second.Write(frameAt([]int16{4, 5, 6}, 13, 14, 15))).To(BeTrue())
				Expect(MustCommit(second)).To(Equal(15*telem.SecondTS + 1))
				Expect(second.Close()).To(Succeed())
				iter := MustSucceed(host.Framer.OpenIterator(ctx, iterator.Config{
					Keys:   channel.Keys{data.Key()},
					Bounds: telem.TimeRangeMax,
				}))
				Expect(iter.SeekFirst()).To(BeTrue())
				Expect(iter.Next(telem.TimeSpanMax)).To(BeTrue())
				fr := iter.Value()
				Expect(fr.KeysSlice()).To(ConsistOf(idx.Key(), data.Key()))
				values := fr.Get(data.Key()).Series
				Expect(values).To(HaveLen(1))
				Expect(values[0].Data).To(Equal(
					telem.NewSeriesV[int16](1, 2, 3, 4, 5, 6).Data,
				))
				Expect(iter.Close()).To(Succeed())
			},
		)
		Describe("Shared clock", func() {
			var (
				host      testutil.Node
				idx, data channel.Channel
				keys      channel.Keys
			)
			// openNode opens a node with an index and one data channel that it indexes.
			// A nil tsFS gives the time-series engine a new memory file system.
			openNode := func(
				ctx SpecContext,
				ins alamos.Instrumentation,
				tsFS xfs.FS,
			) {
				GinkgoHelper()
				host = openLayerNode(ctx, ins, tsFS)
				idx = MustSucceed(host.CreateChannels(ctx, []channel.Channel{{
					Name:     "shared_time",
					IsIndex:  true,
					DataType: telem.TimestampT,
				}}))[0]
				data = MustSucceed(host.CreateChannels(ctx, []channel.Channel{{
					Name:       "shared_data",
					DataType:   telem.Int64T,
					LocalIndex: idx.LocalKey,
				}}))[0]
				keys = channel.Keys{idx.Key(), data.Key()}
			}
			open := func(
				ctx SpecContext,
				key string,
				authority control.Authority,
			) *writer.Writer {
				GinkgoHelper()
				return MustSucceed(host.Framer.OpenWriter(ctx, writer.Config{
					ControlSubject:   control.Subject{Key: key, Name: key},
					Keys:             keys,
					Start:            10 * telem.SecondTS,
					Authorities:      []control.Authority{authority},
					EnableAutoCommit: new(false),
					Sync:             new(true),
				}))
			}
			// openLazy opens a writer that commits each write and syncs at most once an
			// hour, so its commits stay in memory.
			openLazy := func(
				ctx SpecContext,
				key string,
				authority control.Authority,
			) *writer.Writer {
				GinkgoHelper()
				return MustSucceed(host.Framer.OpenWriter(ctx, writer.Config{
					ControlSubject:           control.Subject{Key: key, Name: key},
					Keys:                     keys,
					Start:                    10 * telem.SecondTS,
					Authorities:              []control.Authority{authority},
					EnableAutoCommit:         new(true),
					AutoIndexPersistInterval: telem.Hour,
					Sync:                     new(true),
				}))
			}
			write := func(w *writer.Writer, at ...telem.TimeStamp) {
				GinkgoHelper()
				Expect(w.Write(frame.NewMulti(keys, []telem.Series{
					telem.NewSeriesSecondsTSV(at...),
					telem.NewSeries(make([]int64, len(at))),
				}))).To(BeTrue())
			}
			// samples returns the number of stored samples of the index, and checks
			// that the data channel stores as many.
			samples := func(ctx SpecContext) int64 {
				GinkgoHelper()
				iter := MustSucceed(host.Framer.OpenIterator(ctx, iterator.Config{
					Keys:   keys,
					Bounds: telem.TimeRangeMax,
				}))
				var n int64
				if iter.SeekFirst() {
					Expect(iter.Next(telem.TimeSpanMax)).To(BeTrue())
					n = iter.Value().Get(idx.Key()).Len()
					Expect(iter.Value().Get(data.Key()).Len()).To(Equal(n))
				}
				Expect(iter.Close()).To(Succeed())
				return n
			}
			// segmentFiles returns the segment files of keys in tsFS, relative to the
			// directory of Cesium.
			segmentFiles := func(tsFS xfs.FS) []string {
				GinkgoHelper()
				files := make([]string, 0, len(keys))
				for _, key := range keys {
					dir := strconv.Itoa(int(key))
					for _, info := range MustSucceed(tsFS.List(path.Join("cesium", dir))) {
						if strings.HasSuffix(info.Name(), ".seg") {
							files = append(files, path.Join(dir, info.Name()))
						}
					}
				}
				Expect(files).ToNot(BeEmpty())
				return files
			}
			// stored opens Cesium on a copy of tsFS as a crash leaves it at this step,
			// and returns the number of samples of each key.
			stored := func(ctx SpecContext, tsFS xfs.FS) []int64 {
				GinkgoHelper()
				image := xfs.NewMem()
				Expect(xfs.CopyDir(tsFS, image, "")).To(Succeed())
				db := MustSucceed(cesium.Open(
					ctx,
					"cesium",
					cesium.WithFS(image),
					cesium.WithIdentity(host.Storage.TS.Identity().DB),
				))
				stop := StartRun(db.Run)
				tsKeys := make([]cesium.ChannelKey, len(keys))
				for i, key := range keys {
					tsKeys[i] = cesium.ChannelKey(key)
				}
				fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, tsKeys...))
				stop()
				Expect(db.Close(ctx)).To(Succeed())
				lengths := make([]int64, len(keys))
				for i, key := range tsKeys {
					lengths[i] = fr.Get(key).Len()
				}
				return lengths
			}
			It(
				"Should hand off a clock on the pointer log while both writers write "+
					"and commit",
				func(ctx SpecContext) {
					openNode(ctx, alamos.Instrumentation{}, nil)
					low, high := open(ctx, "low", 1), open(ctx, "high", 2)
					var (
						mu    sync.Mutex
						stamp = 10 * telem.SecondTS
						wg    sync.WaitGroup
					)
					// writeNext takes the next stamp and writes it under one lock, so
					// the stamps of the two writers rise in the order they reach the
					// clock.
					writeNext := func(w *writer.Writer) {
						GinkgoHelper()
						mu.Lock()
						defer mu.Unlock()
						stamp += telem.SecondTS
						MustSucceed(w.Write(frame.NewMulti(keys, []telem.Series{
							telem.NewSeriesV(stamp),
							telem.NewSeriesV(int64(stamp)),
						})))
					}
					// Each writer has one caller. high takes the clock after its even
					// commits and gives it back after its odd ones, so the clock moves
					// between the commits of the two writers.
					for _, w := range []*writer.Writer{low, high} {
						wg.Go(func() {
							defer GinkgoRecover()
							for i := range 50 {
								writeNext(w)
								MustSucceed2(w.Commit())
								if w != high {
									continue
								}
								authority := control.Authority(3)
								if i%2 == 1 {
									authority = 0
								}
								Expect(high.SetAuthority(writer.Config{
									Authorities: []control.Authority{authority},
								})).To(Succeed())
							}
						})
					}
					wg.Wait()
					Expect(high.Close()).To(Succeed())
					Expect(low.Close()).To(Succeed())
					iter := MustSucceed(host.Framer.OpenIterator(ctx, iterator.Config{
						Keys:   keys,
						Bounds: telem.TimeRangeMax,
					}))
					Expect(iter.SeekFirst()).To(BeTrue())
					Expect(iter.Next(telem.TimeSpanMax)).To(BeTrue())
					fr := iter.Value()
					Expect(iter.Close()).To(Succeed())
					var last telem.TimeStamp
					for _, s := range fr.Get(idx.Key()).Series {
						for _, t := range s.Unmarshal[telem.TimeStamp]() {
							Expect(t).To(BeNumerically(">", last))
							last = t
						}
					}
					Expect(fr.Get(data.Key()).Len()).To(Equal(fr.Get(idx.Key()).Len()))
				},
			)
			It(
				"Should write every data channel of a stamp when control moves while "+
					"a writer takes the clock",
				func(ctx SpecContext) {
					openNode(ctx, alamos.Instrumentation{}, nil)
					// More data channels widen the window between the reads of control
					// of the keys of the clock.
					extra := make([]channel.Channel, 31)
					for i := range extra {
						extra[i] = channel.Channel{
							Name:       "shared_data_" + strconv.Itoa(i),
							DataType:   telem.Int64T,
							LocalIndex: idx.LocalKey,
						}
					}
					keys = append(
						keys,
						channel.KeysFromChannels(
							MustSucceed(host.CreateChannels(ctx, extra)),
						)...,
					)
					low, high := open(ctx, "low", 1), open(ctx, "high", 2)
					var (
						mu    sync.Mutex
						stamp = 10 * telem.SecondTS
						wg    sync.WaitGroup
						done  = make(chan struct{})
					)
					writeNext := func(w *writer.Writer) {
						GinkgoHelper()
						mu.Lock()
						defer mu.Unlock()
						stamp += telem.SecondTS
						series := make([]telem.Series, len(keys))
						series[0] = telem.NewSeriesV(stamp)
						for i := 1; i < len(series); i++ {
							series[i] = telem.NewSeriesV(int64(stamp))
						}
						MustSucceed(w.Write(frame.NewMulti(keys, series)))
						MustSucceed2(w.Commit())
					}
					setAuthority := func(authority control.Authority) {
						GinkgoHelper()
						Expect(high.SetAuthority(writer.Config{
							Authorities: []control.Authority{authority},
						})).To(Succeed())
					}
					// low writes until high is done. high gives control to low and
					// takes it back between its writes, so control moves while low
					// takes the clock from high.
					wg.Go(func() {
						defer GinkgoRecover()
						for {
							select {
							case <-done:
								return
							default:
								writeNext(low)
							}
						}
					})
					wg.Go(func() {
						defer GinkgoRecover()
						defer close(done)
						for range 200 {
							writeNext(high)
							setAuthority(0)
							setAuthority(3)
						}
					})
					wg.Wait()
					Expect(high.Close()).To(Succeed())
					Expect(low.Close()).To(Succeed())
					iter := MustSucceed(host.Framer.OpenIterator(ctx, iterator.Config{
						Keys:   keys,
						Bounds: telem.TimeRangeMax,
					}))
					Expect(iter.SeekFirst()).To(BeTrue())
					Expect(iter.Next(telem.TimeSpanMax)).To(BeTrue())
					fr := iter.Value()
					Expect(iter.Close()).To(Succeed())
					n := fr.Get(idx.Key()).Len()
					Expect(n).To(BeNumerically(">", 0))
					for _, key := range keys[1:] {
						Expect(fr.Get(key).Len()).To(Equal(n), "channel %v", key)
					}
				},
			)
			It(
				"Should commit the samples of the last holder of a clock first, "+
					"at the first write of the next holder",
				func(ctx SpecContext) {
					core, logs := observer.New(zapcore.WarnLevel)
					logger := MustSucceed(alamos.NewLogger(alamos.LoggerConfig{
						ZapLogger: zap.New(core),
					}))
					openNode(
						ctx,
						alamos.New("test", alamos.WithLogger(logger)),
						nil,
					)
					holder := open(ctx, "holder", 100)
					write(holder, 10, 11, 12, 13)
					taker := open(ctx, "taker", 200)
					_, authorized := MustSucceed2(holder.Commit())
					Expect(authorized).To(BeFalse(), "the holder lost the clock")
					Expect(MustCommit(taker)).To(Equal(10 * telem.SecondTS))
					write(taker, 14)
					Expect(MustCommit(taker)).To(Equal(14*telem.SecondTS + 1))
					end, authorized := MustSucceed2(holder.Commit())
					Expect(authorized).To(BeTrue())
					Expect(end).To(Equal(13*telem.SecondTS + 1))
					Expect(taker.Close()).To(Succeed())
					Expect(holder.Close()).To(Succeed())
					Expect(logs.All()).To(BeEmpty())
					iter := MustSucceed(host.Framer.OpenIterator(ctx, iterator.Config{
						Keys:   keys,
						Bounds: telem.TimeRangeMax,
					}))
					Expect(iter.SeekFirst()).To(BeTrue())
					Expect(iter.Next(telem.TimeSpanMax)).To(BeTrue())
					Expect(iter.Value().Get(idx.Key()).Len()).To(Equal(int64(5)))
					Expect(iter.Value().Get(data.Key()).Len()).To(Equal(int64(5)))
					Expect(iter.Close()).To(Succeed())
				},
			)
			It(
				"Should make the samples of the last holder of a clock durable on "+
					"its index and every data channel at once, at the next sync of "+
					"the next holder",
				func(ctx SpecContext) {
					tsFS := xfs.NewMem()
					host = openLayerNode(ctx, alamos.Instrumentation{}, tsFS)
					idx = MustSucceed(host.CreateChannels(ctx, []channel.Channel{{
						Name:     "image_time",
						IsIndex:  true,
						DataType: telem.TimestampT,
					}}))[0]
					chs := MustSucceed(host.CreateChannels(ctx, []channel.Channel{
						{
							Name:       "image_a",
							DataType:   telem.Int64T,
							LocalIndex: idx.LocalKey,
						},
						{
							Name:       "image_b",
							DataType:   telem.Int64T,
							LocalIndex: idx.LocalKey,
						},
					}))
					keys = channel.Keys{idx.Key(), chs[0].Key(), chs[1].Key()}
					writeAll := func(w *writer.Writer, at ...telem.TimeStamp) {
						GinkgoHelper()
						values := make([]int64, len(at))
						Expect(w.Write(frame.NewMulti(keys, []telem.Series{
							telem.NewSeriesSecondsTSV(at...),
							telem.NewSeries(values),
							telem.NewSeries(values),
						}))).To(BeTrue())
					}
					holder := open(ctx, "holder", 100)
					writeAll(holder, 10, 11, 12, 13)
					taker := open(ctx, "taker", 200)
					Expect(stored(ctx, tsFS)).To(Equal([]int64{0, 0, 0}))
					writeAll(taker, 14)
					Expect(stored(ctx, tsFS)).To(
						Equal([]int64{0, 0, 0}),
						"the commit of the last holder waits for the next sync",
					)
					Expect(MustCommit(taker)).To(Equal(14*telem.SecondTS + 1))
					Expect(stored(ctx, tsFS)).To(Equal([]int64{5, 5, 5}))
					Expect(taker.Close()).To(Succeed())
					Expect(holder.Close()).To(Succeed())
				},
			)
			It(
				"Should sync the auto commits of the last holder of a clock at its "+
					"close, after a handoff that moved its channels to the next holder",
				func(ctx SpecContext) {
					tsFS := xfs.NewMem()
					openNode(ctx, alamos.Instrumentation{}, tsFS)
					holder := openLazy(ctx, "holder", 100)
					write(holder, 10, 11, 12, 13)
					taker := open(ctx, "taker", 200)
					write(taker, 14)
					Expect(stored(ctx, tsFS)).To(
						Equal([]int64{0, 0}),
						"the holder committed and did not sync",
					)
					Expect(holder.Close()).To(Succeed())
					Expect(stored(ctx, tsFS)).To(
						Equal([]int64{4, 4}),
						"the close of the last holder syncs its commits",
					)
					Expect(taker.Close()).To(Succeed())
				},
			)
			It(
				"Should make the samples of the last holder of a clock durable at its "+
					"own sync, before the next holder syncs",
				func(ctx SpecContext) {
					tsFS := xfs.NewMem()
					openNode(ctx, alamos.Instrumentation{}, tsFS)
					holder := open(ctx, "holder", 100)
					write(holder, 10, 11, 12, 13)
					taker := open(ctx, "taker", 200)
					write(taker, 14)
					Expect(stored(ctx, tsFS)).To(Equal([]int64{0, 0}))
					end, authorized := MustSucceed2(holder.Commit())
					Expect(authorized).To(BeTrue())
					Expect(end).To(Equal(13*telem.SecondTS + 1))
					Expect(stored(ctx, tsFS)).To(Equal([]int64{4, 4}))
					Expect(MustCommit(taker)).To(Equal(14*telem.SecondTS + 1))
					Expect(taker.Close()).To(Succeed())
					Expect(holder.Close()).To(Succeed())
				},
			)
			It(
				"Should return a failed sync of the samples that a handoff moved to "+
					"the last holder of a clock",
				func(ctx SpecContext) {
					tsFS := &segmentSyncFaultFS{
						FS:      xfs.NewMem(),
						failing: &atomic.Bool{},
					}
					openNode(ctx, alamos.Instrumentation{}, tsFS)
					holder := open(ctx, "holder", 100)
					write(holder, 10, 11, 12, 13)
					taker := open(ctx, "taker", 200)
					write(taker, 14)
					tsFS.failing.Store(true)
					Expect(taker.Commit()).Error().To(MatchError(errSegmentSyncFault))
					tsFS.failing.Store(false)
					Expect(holder.Commit()).Error().To(SatisfyAll(
						MatchError(errSegmentSyncFault),
						Satisfy(func(err error) bool {
							return errors.Is(err, cesium.ErrSamplesTakenBack)
						}),
						MatchError(ContainSubstring("durable after its transfer")),
					))
					Expect(taker.Close()).To(MatchError(errSegmentSyncFault))
					Expect(holder.Close()).To(MatchError(errSegmentSyncFault))
					Expect(stored(ctx, tsFS)).To(Equal([]int64{0, 0}))
				},
			)
			DescribeTable(
				"Should not return a write conflict of the next holder of a clock as a "+
					"loss of the samples that a handoff moved to it",
				func(ctx SpecContext, lazy bool) {
					openNode(ctx, alamos.Instrumentation{}, nil)
					cfg := writer.Config{
						ControlSubject: control.Subject{Key: "auto", Name: "auto"},
						Keys:           channel.Keys{data.Key()},
						Start:          10 * telem.SecondTS,
						Authorities:    []control.Authority{100},
						AutoIndex:      new(true),
						Sync:           new(true),
					}
					if lazy {
						cfg.EnableAutoCommit = new(true)
						cfg.AutoIndexPersistInterval = telem.Hour
					}
					auto := MustSucceed(host.Framer.OpenWriter(ctx, cfg))
					writeAuto := func(values ...int64) {
						GinkgoHelper()
						Expect(auto.Write(frame.NewUnary(
							data.Key(),
							telem.NewSeries(values),
						))).To(BeTrue())
					}
					writeAuto(1, 2, 3, 4, 5)
					if !lazy {
						MustSucceed2(auto.Commit())
					}
					// A write that no sync covered moves to the taker at the handoff.
					writeAuto(6)
					fr := MustSucceed(host.Storage.TS.Read(
						ctx,
						telem.TimeRangeMax,
						cesium.ChannelKey(idx.Key()),
					))
					stamps := SeriesAt(fr, 0).Unmarshal[telem.TimeStamp]()
					Expect(len(stamps)).To(BeNumerically(">=", 5))
					taker := open(ctx, "taker", 200)
					Expect(taker.Write(frame.NewMulti(keys, []telem.Series{
						telem.NewSeries(
							[]telem.TimeStamp{stamps[1], stamps[1] + 1, stamps[1] + 2},
						),
						telem.NewSeries([]int64{10, 20, 30}),
					}))).To(BeTrue())
					conflict := SatisfyAll(
						MatchError(validate.ErrValidation),
						MatchError(ContainSubstring("overlaps with existing data")),
					)
					Expect(taker.Commit()).Error().To(conflict)
					// The conflict ends the session of the taker, and its close covers
					// the records that the handoff moved.
					MustSucceed2(auto.Commit())
					Expect(taker.Close()).To(conflict)
					writeAuto(7, 8)
					MustSucceed2(auto.Commit())
					Expect(auto.Close()).To(Succeed())
					values := MustSucceed(host.Storage.TS.Read(
						ctx,
						telem.TimeRangeMax,
						cesium.ChannelKey(data.Key()),
					))
					read := telem.Series{
						DataType: telem.Int64T,
						Data:     DataOf(values.Get(cesium.ChannelKey(data.Key()))),
					}
					Expect(
						read.Unmarshal[int64](),
					).To(Equal([]int64{1, 2, 3, 4, 5, 6, 7, 8}))
				},
				Entry("of a writer that syncs at each commit", false),
				Entry("of a writer that commits each write and syncs later", true),
			)
			DescribeTable(
				"Should not sync the writer of a clock",
				func(
					ctx SpecContext,
					before func(ctx SpecContext, taker *writer.Writer),
					step func(holder, taker *writer.Writer),
				) {
					tsFS := xfs.NewMem()
					openNode(ctx, alamos.Instrumentation{}, tsFS)
					holder := open(ctx, "holder", 100)
					write(holder, 10, 11, 12, 13)
					taker := open(ctx, "taker", 200)
					before(ctx, taker)
					// The log of Cesium syncs on its own after a sync returns, so the
					// spec checks what a sync would make durable, not the syncs. Each
					// entry leaves a commit that no sync covers.
					durable := stored(ctx, tsFS)
					step(holder, taker)
					Expect(stored(ctx, tsFS)).To(Equal(durable))
					Expect(taker.Close()).To(Succeed())
					Expect(holder.Close()).To(Succeed())
				},
				Entry(
					"at the first write of its next holder",
					func(SpecContext, *writer.Writer) {},
					func(_, taker *writer.Writer) { write(taker, 14) },
				),
				Entry(
					"at the sync of its last holder, once the next holder synced",
					func(ctx SpecContext, taker *writer.Writer) {
						write(taker, 14)
						Expect(MustCommit(taker)).To(Equal(14*telem.SecondTS + 1))
						// A third holder leaves a commit that no sync made durable.
						third := openLazy(ctx, "third", 250)
						DeferClose(third)
						write(third, 15)
					},
					func(holder, _ *writer.Writer) {
						Expect(MustCommit(holder)).To(Equal(13*telem.SecondTS + 1))
					},
				),
			)
			It(
				"Should make the commits of the owner of a clock's writer durable "+
					"when it leaves the clock",
				func(ctx SpecContext) {
					tsFS := xfs.NewMem()
					openNode(ctx, alamos.Instrumentation{}, tsFS)
					owner := openLazy(ctx, "owner", 100)
					write(owner, 10, 11, 12, 13)
					taker := open(ctx, "taker", 200)
					Expect(stored(ctx, tsFS)).To(Equal([]int64{0, 0}))
					Expect(owner.Close()).To(Succeed())
					Expect(stored(ctx, tsFS)).To(Equal([]int64{4, 4}))
					Expect(taker.Close()).To(Succeed())
				},
			)
			DescribeTable(
				"Should drop with no warning the uncommitted samples of a session that "+
					"leaves a clock while it holds it, and store the samples of the "+
					"next holder",
				func(ctx SpecContext, returned bool) {
					core, logs := observer.New(zapcore.WarnLevel)
					logger := MustSucceed(alamos.NewLogger(alamos.LoggerConfig{
						ZapLogger: zap.New(core),
					}))
					openNode(
						ctx,
						alamos.New("test", alamos.WithLogger(logger)),
						nil,
					)
					holder := open(ctx, "holder", 100)
					write(holder, 10, 11, 12, 13)
					next := open(ctx, "next", 50)
					if returned {
						Expect(open(ctx, "taker", 200).Close()).To(Succeed())
					}
					Expect(holder.Close()).To(Succeed())
					write(next, 14)
					Expect(MustCommit(next)).To(Equal(14*telem.SecondTS + 1))
					Expect(next.Close()).To(Succeed())
					Expect(logs.All()).To(BeEmpty())
					iter := MustSucceed(host.Framer.OpenIterator(ctx, iterator.Config{
						Keys:   keys,
						Bounds: telem.TimeRangeMax,
					}))
					Expect(iter.SeekFirst()).To(BeTrue())
					Expect(iter.Next(telem.TimeSpanMax)).To(BeTrue())
					Expect(iter.Value().Get(idx.Key()).Len()).To(Equal(int64(1)))
					Expect(iter.Value().Get(data.Key()).Len()).To(Equal(int64(1)))
					Expect(iter.Close()).To(Succeed())
				},
				Entry("at its close", false),
				Entry("after control comes back to it before its close", true),
			)
			It(
				"Should store each write of the last holder of a clock before the "+
					"transfer and none after it, while it races the next holder",
				func(ctx SpecContext) {
					openNode(ctx, alamos.Instrumentation{}, nil)
					holder := open(ctx, "holder", 100)
					write(holder, 10)
					var (
						wg         sync.WaitGroup
						authorized []bool
						writing    = make(chan struct{})
					)
					// The holder writes until its tenth refusal, so its writes race the
					// transfer and the first write of the taker.
					wg.Go(func() {
						defer GinkgoRecover()
						refused := 0
						for i := 0; refused < 10 && i < 10_000; i++ {
							if i == 5 {
								close(writing)
							}
							ok := MustSucceed(holder.Write(frame.NewMulti(
								keys,
								[]telem.Series{
									telem.NewSeriesSecondsTSV(telem.TimeStamp(11 + i)),
									telem.NewSeriesV[int64](0),
								},
							)))
							authorized = append(authorized, ok)
							if !ok {
								refused++
							}
						}
					})
					Eventually(ctx, writing).Should(BeClosed())
					taker := open(ctx, "taker", 200)
					for i := range 50 {
						write(taker, telem.TimeStamp(100_000+i))
					}
					wg.Wait()
					Expect(MustCommit(taker)).To(Equal(100_049*telem.SecondTS + 1))
					Expect(taker.Close()).To(Succeed())
					Expect(holder.Close()).To(Succeed())
					kept := slices.Index(authorized, false)
					Expect(kept).ToNot(Equal(-1))
					Expect(authorized[kept:]).ToNot(ContainElement(true))
					want := make([]telem.TimeStamp, 0, kept+51)
					for i := range kept + 1 {
						want = append(want, telem.TimeStamp(10+i)*telem.SecondTS)
					}
					for i := range 50 {
						want = append(want, telem.TimeStamp(100_000+i)*telem.SecondTS)
					}
					iter := MustSucceed(host.Framer.OpenIterator(ctx, iterator.Config{
						Keys:   keys,
						Bounds: telem.TimeRangeMax,
					}))
					Expect(iter.SeekFirst()).To(BeTrue())
					Expect(iter.Next(telem.TimeSpanMax)).To(BeTrue())
					fr := iter.Value()
					Expect(iter.Close()).To(Succeed())
					stamps := make([]telem.TimeStamp, 0, fr.Get(idx.Key()).Len())
					for _, s := range fr.Get(idx.Key()).Series {
						stamps = append(stamps, s.Unmarshal[telem.TimeStamp]()...)
					}
					Expect(stamps).To(Equal(want))
					Expect(fr.Get(data.Key()).Len()).To(Equal(int64(len(want))))
				},
			)
			DescribeTable(
				"Should commit the samples of the last holder of a clock that closes "+
					"before the next holder writes",
				func(ctx SpecContext, refused bool) {
					core, logs := observer.New(zapcore.WarnLevel)
					logger := MustSucceed(alamos.NewLogger(alamos.LoggerConfig{
						ZapLogger: zap.New(core),
					}))
					openNode(
						ctx,
						alamos.New("test", alamos.WithLogger(logger)),
						nil,
					)
					holder := open(ctx, "holder", 100)
					write(holder, 10, 11, 12, 13)
					taker := open(ctx, "taker", 200)
					if refused {
						_, authorized := MustSucceed2(holder.Commit())
						Expect(authorized).To(BeFalse(), "the holder lost the clock")
					}
					Expect(holder.Close()).To(Succeed())
					write(taker, 14)
					Expect(MustCommit(taker)).To(Equal(14*telem.SecondTS + 1))
					Expect(taker.Close()).To(Succeed())
					Expect(logs.All()).To(BeEmpty())
					Expect(samples(ctx)).To(Equal(int64(5)))
				},
				Entry("after a commit that control refused", true),
				Entry("with no commit", false),
			)
			It(
				"Should open the next writer of a clock after the samples that the "+
					"last holder committed at its close, when the writer closed while "+
					"a session that does not share it led",
				func(ctx SpecContext) {
					openNode(ctx, alamos.Instrumentation{}, nil)
					holder := open(ctx, "holder", 100)
					write(holder, 10, 11, 12, 13)
					taker := open(ctx, "taker", 200)
					Expect(holder.Close()).To(Succeed())
					streamer := MustSucceed(host.Framer.OpenWriter(ctx, writer.Config{
						ControlSubject: control.Subject{
							Key:  "streamer",
							Name: "streamer",
						},
						Keys:        keys,
						Start:       20 * telem.SecondTS,
						Authorities: []control.Authority{255},
						Mode:        writer.ModeStreamOnly,
					}))
					Expect(streamer.Close()).To(Succeed())
					write(taker, 14)
					Expect(MustCommit(taker)).To(Equal(14*telem.SecondTS + 1))
					Expect(taker.Close()).To(Succeed())
					Expect(samples(ctx)).To(Equal(int64(5)))
				},
			)
			It(
				"Should report no loss to the last holder of a clock that synced its "+
					"samples before the handoff, when the first sync of the next "+
					"holder fails",
				func(ctx SpecContext) {
					tsFS := WrapFaultyFS(xfs.NewMem())
					openNode(ctx, alamos.Instrumentation{}, tsFS)
					holder := open(ctx, "holder", 100)
					write(holder, 10, 11, 12, 13)
					Expect(MustCommit(holder)).To(Equal(13*telem.SecondTS + 1))
					taker := open(ctx, "taker", 200)
					write(taker, 14)
					tsFS.SetOptions(WithFailSync(segmentFiles(tsFS)...))
					Expect(taker.Commit()).Error().To(MatchError(ErrFault))
					tsFS.SetOptions()
					Expect(taker.Close()).To(MatchError(ErrFault))
					Expect(holder.Close()).To(Succeed())
					Expect(samples(ctx)).To(Equal(int64(4)))
				},
			)
			DescribeTable(
				"Should take back the samples of both holders of a clock when the "+
					"first sync after a handoff fails, report their range, and report "+
					"their loss to the last holder",
				func(ctx SpecContext, lazy bool) {
					tsFS := WrapFaultyFS(xfs.NewMem())
					openNode(ctx, alamos.Instrumentation{}, tsFS)
					var (
						mu      sync.Mutex
						changes []framer.HistoryChange
					)
					DeferCleanup(host.Framer.OnHistoryChange(
						func(_ context.Context, c framer.HistoryChange) {
							mu.Lock()
							defer mu.Unlock()
							changes = append(changes, c)
						},
					))
					openHolder := open
					if lazy {
						openHolder = openLazy
					}
					holder := openHolder(ctx, "holder", 100)
					write(holder, 10, 11, 12, 13)
					taker := open(ctx, "taker", 200)
					write(taker, 14)
					// The segment syncs fail and the log syncs do not, so the engine
					// takes the samples back and keeps running.
					tsFS.SetOptions(WithFailSync(segmentFiles(tsFS)...))
					Expect(taker.Commit()).Error().To(MatchError(ErrFault))
					tsFS.SetOptions()
					tr := (10 * telem.SecondTS).Range(14*telem.SecondTS + 1)
					Eventually(ctx, func() []framer.HistoryChange {
						mu.Lock()
						defer mu.Unlock()
						return slices.Clone(changes)
					}).Should(ConsistOf(
						framer.HistoryChange{Key: idx.Key(), TimeRange: tr},
						framer.HistoryChange{Key: data.Key(), TimeRange: tr},
					))
					Expect(taker.Close()).To(MatchError(ErrFault))
					lost := SatisfyAll(
						MatchError(ErrFault),
						MatchError(
							ContainSubstring("failed to make the samples of clock"),
						),
					)
					if lazy {
						Expect(holder.Commit()).Error().To(lost)
					}
					Expect(holder.Close()).To(lost)
					iter := MustSucceed(host.Framer.OpenIterator(ctx, iterator.Config{
						Keys:   keys,
						Bounds: telem.TimeRangeMax,
					}))
					Expect(iter.SeekFirst()).To(BeFalse())
					Expect(iter.Close()).To(Succeed())
				},
				Entry("at its close", false),
				Entry("at its next commit, before its next sync", true),
			)
			It(
				"Should refuse the end of domain of a session that does not control "+
					"the clock",
				func(ctx SpecContext) {
					openNode(ctx, alamos.Instrumentation{}, nil)
					low, high := open(ctx, "low", 1), open(ctx, "high", 2)
					write(high, 10, 11)
					Expect(low.EndDomain(channel.Keys{idx.Key()})).To(BeFalse())
					Expect(MustCommit(high)).To(Equal(11*telem.SecondTS + 1))
					Expect(high.Close()).To(Succeed())
					Expect(low.Close()).To(Succeed())
				},
			)
			It(
				"Should end the domain of a session that took a clock before its "+
					"first write, and keep the samples of the last holder",
				func(ctx SpecContext) {
					openNode(ctx, alamos.Instrumentation{}, nil)
					holder := open(ctx, "holder", 100)
					write(holder, 10, 11, 12, 13)
					taker := open(ctx, "taker", 200)
					Expect(taker.EndDomain(channel.Keys{idx.Key()})).To(BeTrue())
					write(taker, 14)
					Expect(MustCommit(taker)).To(Equal(14*telem.SecondTS + 1))
					Expect(taker.Close()).To(Succeed())
					Expect(holder.Close()).To(Succeed())
					iter := MustSucceed(host.Framer.OpenIterator(ctx, iterator.Config{
						Keys:   keys,
						Bounds: telem.TimeRangeMax,
					}))
					Expect(iter.SeekFirst()).To(BeTrue())
					Expect(iter.Next(telem.TimeSpanMax)).To(BeTrue())
					Expect(iter.Value().Get(data.Key()).Len()).To(Equal(int64(5)))
					Expect(iter.Close()).To(Succeed())
				},
			)
			It(
				"Should start the next holder of a clock after the samples that an end "+
					"of domain committed, and leave the old holder nothing to commit",
				func(ctx SpecContext) {
					openNode(ctx, alamos.Instrumentation{}, nil)
					holder := open(ctx, "holder", 100)
					write(holder, 10, 11, 12, 13)
					Expect(holder.EndDomain(channel.Keys{idx.Key()})).To(BeTrue())
					taker := open(ctx, "taker", 200)
					write(taker, 14)
					Expect(MustCommit(taker)).To(Equal(14*telem.SecondTS + 1))
					_, authorized := MustSucceed2(holder.Commit())
					Expect(authorized).To(BeTrue())
					Expect(taker.Close()).To(Succeed())
					Expect(holder.Close()).To(Succeed())
				},
			)
			It(
				"Should keep the samples of a holder of a clock that another session "+
					"took and gave back before it wrote",
				func(ctx SpecContext) {
					openNode(ctx, alamos.Instrumentation{}, nil)
					holder := open(ctx, "holder", 100)
					write(holder, 10, 11, 12, 13)
					taker := open(ctx, "taker", 200)
					Expect(taker.Close()).To(Succeed())
					Expect(holder.EndDomain(channel.Keys{idx.Key()})).To(BeTrue())
					write(holder, 14)
					Expect(MustCommit(holder)).To(Equal(14*telem.SecondTS + 1))
					Expect(holder.Close()).To(Succeed())
					iter := MustSucceed(host.Framer.OpenIterator(ctx, iterator.Config{
						Keys:   keys,
						Bounds: telem.TimeRangeMax,
					}))
					Expect(iter.SeekFirst()).To(BeTrue())
					Expect(iter.Next(telem.TimeSpanMax)).To(BeTrue())
					Expect(iter.Value().Get(data.Key()).Len()).To(Equal(int64(5)))
					Expect(iter.Close()).To(Succeed())
				},
			)
			DescribeTable(
				"Should start the next holder after the commits of the old one, across "+
					"a stretch in which a stream-only session leads",
				func(ctx SpecContext, oldCloses bool) {
					openNode(ctx, alamos.Instrumentation{}, nil)
					old := open(ctx, "old", 100)
					write(old, 10, 11, 12, 13)
					Expect(MustCommit(old)).To(Equal(13*telem.SecondTS + 1))
					streamer := MustSucceed(host.Framer.OpenWriter(ctx, writer.Config{
						ControlSubject: control.Subject{
							Key:  "streamer",
							Name: "streamer",
						},
						Keys:        keys,
						Authorities: []control.Authority{200},
						Mode:        writer.ModeStreamOnly,
					}))
					next := open(ctx, "next", 150)
					if oldCloses {
						Expect(old.Close()).To(Succeed())
					}
					Expect(streamer.Close()).To(Succeed())
					write(next, 14)
					Expect(MustCommit(next)).To(Equal(14*telem.SecondTS + 1))
					Expect(next.Close()).To(Succeed())
					if !oldCloses {
						Expect(old.Close()).To(Succeed())
					}
				},
				Entry("when the old holder closes in the stretch", true),
				Entry("when the old holder stays open", false),
			)
		})
		Describe("Lost control of the index", func() {
			var (
				host        testutil.Node
				keys        channel.Keys
				both, index frameBuilder
			)
			JustBeforeEach(func(ctx SpecContext) {
				host = openLayerNode(ctx, alamos.Instrumentation{}, nil)
				idx := MustSucceed(host.CreateChannels(ctx, []channel.Channel{{
					Name:     "pending_time",
					IsIndex:  true,
					DataType: telem.TimestampT,
				}}))[0]
				data := MustSucceed(host.CreateChannels(ctx, []channel.Channel{{
					Name:       "pending",
					DataType:   telem.Int64T,
					LocalIndex: idx.LocalKey,
				}}))[0]
				keys = channel.Keys{idx.Key(), data.Key()}
				both = func(values []int64, at ...telem.TimeStamp) frame.Frame {
					return frame.NewMulti(keys, []telem.Series{
						telem.NewSeriesSecondsTSV(at...),
						telem.NewSeries(values),
					})
				}
				index = func(_ []int64, at ...telem.TimeStamp) frame.Frame {
					return frame.NewUnary(keys[0], telem.NewSeriesSecondsTSV(at...))
				}
			})
			open := func(
				ctx SpecContext,
				key string,
				authority control.Authority,
				keys channel.Keys,
			) *writer.Writer {
				GinkgoHelper()
				return MustSucceed(host.Framer.OpenWriter(ctx, writer.Config{
					ControlSubject:   control.Subject{Key: key, Name: key},
					Keys:             keys,
					Start:            10 * telem.SecondTS,
					Authorities:      []control.Authority{authority},
					EnableAutoCommit: new(false),
					Sync:             new(true),
				}))
			}
			// openFirst opens the first writer and writes four samples with control.
			openFirst := func(ctx SpecContext) *writer.Writer {
				GinkgoHelper()
				w := open(ctx, "first", 100, keys)
				Expect(w.Write(both([]int64{1, 2, 3, 4}, 10, 11, 12, 13))).To(BeTrue())
				return w
			}
			expectLengths := func(ctx SpecContext, idxLen, dataLen int64) {
				GinkgoHelper()
				lengths := map[channel.Key]int64{}
				iter := MustSucceed(host.Framer.OpenIterator(ctx, iterator.Config{
					Keys:   keys,
					Bounds: telem.TimeRangeMax,
				}))
				for ok := iter.SeekFirst(); ok && iter.Next(telem.TimeSpanMax); {
					for _, key := range keys {
						lengths[key] += iter.Value().Get(key).Len()
					}
				}
				Expect(iter.Close()).To(Succeed())
				Expect(lengths[keys[0]]).To(Equal(idxLen))
				Expect(lengths[keys[1]]).To(Equal(dataLen))
			}
			// refusedCommit declares the table of a writer that lost control of its
			// index, for the layout of the enclosing container.
			refusedCommit := func() {
				DescribeTable(
					"Should keep data and its index consistent after a refused commit",
					func(
						ctx SpecContext,
						after func(w1, w2 *writer.Writer, both, index frameBuilder),
						idxLen, dataLen int64,
					) {
						w1 := openFirst(ctx)
						w2 := open(ctx, "second", 200, channel.Keys{keys[0]})
						_, authorized := MustSucceed2(w1.Commit())
						Expect(authorized).To(BeFalse())
						after(w1, w2, both, index)
						expectLengths(ctx, idxLen, dataLen)
					},
					Entry(
						"commit the index and the data after control comes back",
						func(w1, w2 *writer.Writer, _, _ frameBuilder) {
							Expect(w2.Close()).To(Succeed())
							_, authorized := MustSucceed2(w1.Commit())
							Expect(authorized).To(BeTrue())
							Expect(w1.Close()).To(Succeed())
						},
						int64(4), int64(4),
					),
					Entry(
						"commit the index and the data on the second commit after a "+
							"refused write",
						func(w1, w2 *writer.Writer, both, _ frameBuilder) {
							Expect(w1.Write(both([]int64{5}, 14))).To(BeFalse())
							Expect(w2.Close()).To(Succeed())
							_, authorized := MustSucceed2(w1.Commit())
							Expect(
								authorized,
							).To(BeFalse(), "reports the refused write")
							_, authorized = MustSucceed2(w1.Commit())
							Expect(authorized).To(BeTrue())
							Expect(w1.Close()).To(Succeed())
						},
						int64(4), int64(4),
					),
					Entry(
						"commit the data on the second retry after a refused write",
						func(w1, w2 *writer.Writer, both, index frameBuilder) {
							Expect(w1.Write(both([]int64{5}, 20))).To(BeFalse())
							Expect(w2.Write(index(nil, 14))).To(BeTrue())
							MustSucceed2(w2.Commit())
							Expect(w2.Close()).To(Succeed())
							_, authorized := MustSucceed2(w1.Commit())
							Expect(
								authorized,
							).To(BeFalse(), "reports the refused write")
							_, authorized = MustSucceed2(w1.Commit())
							Expect(authorized).To(BeTrue())
							Expect(w1.Close()).To(Succeed())
						},
						int64(5), int64(4),
					),
					Entry(
						"commit the data on a retry after another writer commits the "+
							"index",
						func(w1, w2 *writer.Writer, _, index frameBuilder) {
							Expect(w2.Write(index(nil, 14))).To(BeTrue())
							MustSucceed2(w2.Commit())
							Expect(w2.Close()).To(Succeed())
							_, authorized := MustSucceed2(w1.Commit())
							Expect(authorized).To(BeTrue())
							Expect(w1.Close()).To(Succeed())
						},
						int64(5),
						int64(4),
					),
					Entry(
						"commit the data with a later write",
						func(w1, w2 *writer.Writer, both, index frameBuilder) {
							Expect(w2.Write(index(nil, 14))).To(BeTrue())
							MustSucceed2(w2.Commit())
							Expect(w2.Close()).To(Succeed())
							Expect(w1.Write(both([]int64{5}, 15))).To(BeTrue())
							MustSucceed2(w1.Commit())
							Expect(w1.Close()).To(Succeed())
						},
						int64(6), int64(5),
					),
				)
			}
			refusedCommit()
			It(
				"Should keep the samples of a writer while a stream-only writer holds "+
					"its clock",
				func(ctx SpecContext) {
					w1 := openFirst(ctx)
					streamer := MustSucceed(host.Framer.OpenWriter(ctx, writer.Config{
						ControlSubject: control.Subject{
							Key:  "streamer",
							Name: "streamer",
						},
						Keys:        keys,
						Start:       10 * telem.SecondTS,
						Authorities: []control.Authority{200},
						Mode:        writer.ModeStreamOnly,
					}))
					_, authorized := MustSucceed2(w1.Commit())
					Expect(authorized).To(BeFalse())
					Expect(streamer.Close()).To(Succeed())
					_, authorized = MustSucceed2(w1.Commit())
					Expect(authorized).To(BeTrue())
					Expect(w1.Close()).To(Succeed())
					expectLengths(ctx, 4, 4)
				},
			)
			It(
				"Should store nothing on the commit after a refused write and store "+
					"the data written before it on the next commit",
				func(ctx SpecContext) {
					w1 := openFirst(ctx)
					w2 := open(ctx, "second", 200, channel.Keys{keys[0]})
					Expect(w1.Write(both([]int64{5}, 14))).To(BeFalse())
					Expect(w2.Close()).To(Succeed())
					_, authorized := MustSucceed2(w1.Commit())
					Expect(authorized).To(BeFalse(), "reports the refused write")
					expectLengths(ctx, 0, 0)
					_, authorized = MustSucceed2(w1.Commit())
					Expect(authorized).To(BeTrue())
					Expect(w1.Close()).To(Succeed())
					expectLengths(ctx, 4, 4)
				},
			)
			It(
				"Should commit the stamps of a writer that does not control its data, so "+
					"a writer of the data alone stores its samples at them",
				func(ctx SpecContext) {
					clock := open(ctx, "clock", 100, keys)
					values := open(ctx, "values", 200, channel.Keys{keys[1]})
					Expect(clock.Write(both([]int64{1, 2}, 10, 11))).To(BeFalse())
					Expect(values.Write(frame.NewUnary(
						keys[1],
						telem.NewSeriesV[int64](100, 110),
					))).To(BeTrue())
					end, authorized := MustSucceed2(clock.Commit())
					Expect(authorized).To(BeFalse(), "reports the refused write")
					Expect(end).To(Equal(11*telem.SecondTS + 1))
					expectLengths(ctx, 2, 0)
					Expect(MustCommit(values)).To(Equal(11*telem.SecondTS + 1))
					Expect(values.Close()).To(Succeed())
					Expect(clock.Close()).To(Succeed())
					fr := MustSucceed(host.Storage.TS.Read(
						ctx,
						telem.TimeRangeMax,
						uint32(keys[1]),
					))
					Expect(fr.Get(uint32(keys[1])).Series).To(HaveLen(1))
					series := fr.Get(uint32(keys[1])).Series[0]
					Expect(series).To(MatchSeriesDataV[int64](100, 110))
					Expect(series.TimeRange).To(Equal(telem.TimeRange{
						Start: 10 * telem.SecondTS,
						End:   11*telem.SecondTS + 1,
					}))
				},
			)
		})
		Describe("Lost control of every channel of a writer of data alone", func() {
			var (
				host testutil.Node
				data channel.Key
			)
			BeforeEach(func(ctx SpecContext) {
				host = testutil.NewNode(ctx)
				idx := MustSucceed(host.CreateChannels(ctx, []channel.Channel{{
					Name:     "lost_data_time",
					IsIndex:  true,
					DataType: telem.TimestampT,
				}}))[0]
				data = MustSucceed(host.CreateChannels(ctx, []channel.Channel{{
					Name:       "lost_data",
					DataType:   telem.Int64T,
					LocalIndex: idx.LocalKey,
				}}))[0].Key()
				iw := MustSucceed(host.Framer.OpenWriter(ctx, writer.Config{
					ControlSubject: control.Subject{Key: "index", Name: "index"},
					Keys:           channel.Keys{idx.Key()},
					Start:          10 * telem.SecondTS,
				}))
				Expect(iw.Write(frame.NewUnary(
					idx.Key(),
					telem.NewSeriesSecondsTSV(10, 11, 12, 13, 14),
				))).To(BeTrue())
				Expect(MustCommit(iw)).To(Equal(14*telem.SecondTS + 1))
				Expect(iw.Close()).To(Succeed())
			})
			open := func(
				ctx SpecContext,
				key string,
				authority control.Authority,
			) *writer.Writer {
				GinkgoHelper()
				return MustSucceed(host.Framer.OpenWriter(ctx, writer.Config{
					ControlSubject:   control.Subject{Key: key, Name: key},
					Keys:             channel.Keys{data},
					Start:            10 * telem.SecondTS,
					Authorities:      []control.Authority{authority},
					EnableAutoCommit: new(false),
					Sync:             new(true),
				}))
			}
			stored := func(ctx SpecContext) []byte {
				GinkgoHelper()
				iter := MustSucceed(host.Framer.OpenIterator(ctx, iterator.Config{
					Keys:   channel.Keys{data},
					Bounds: telem.TimeRangeMax,
				}))
				var out []byte
				for ok := iter.SeekFirst(); ok && iter.Next(telem.TimeSpanMax); {
					out = append(out, DataOf(iter.Value().Get(data))...)
				}
				Expect(iter.Close()).To(Succeed())
				return out
			}
			It(
				"Should store nothing on the commit after a refused write and store "+
					"the data written before it on the next commit",
				func(ctx SpecContext) {
					w1 := open(ctx, "first", 100)
					Expect(w1.Write(frame.NewUnary(
						data,
						telem.NewSeriesV[int64](1, 2, 3, 4),
					))).To(BeTrue())
					w2 := open(ctx, "second", 200)
					Expect(w1.Write(frame.NewUnary(
						data,
						telem.NewSeriesV[int64](5),
					))).To(BeFalse())
					Expect(w2.Close()).To(Succeed())
					_, authorized := MustSucceed2(w1.Commit())
					Expect(authorized).To(BeFalse(), "reports the refused write")
					Expect(stored(ctx)).To(BeEmpty())
					end, authorized := MustSucceed2(w1.Commit())
					Expect(authorized).To(BeTrue())
					Expect(end).To(Equal(13*telem.SecondTS + 1))
					Expect(w1.Close()).To(Succeed())
					Expect(stored(ctx)).
						To(Equal(telem.NewSeriesV[int64](1, 2, 3, 4).Data))
				},
			)
		})
	})

	Describe("Persist Only", func() {
		It(
			"Should commit a writer of stored and free channels that is not sync",
			func(ctx SpecContext) {
				host := testutil.NewNode(ctx)
				stored := MustSucceed(host.CreateChannels(ctx, []channel.Channel{{
					Name:     "persist_only_stored",
					Virtual:  true,
					DataType: telem.Int64T,
				}}))[0]
				free := MustSucceed(host.CreateChannels(ctx, []channel.Channel{{
					Name:        "persist_only_free",
					Virtual:     true,
					Leaseholder: node.KeyFree,
					DataType:    telem.Int64T,
				}}))[0]
				keys := channel.Keys{stored.Key(), free.Key()}
				w := MustSucceed(host.Framer.OpenWriter(ctx, writer.Config{
					Keys:             keys,
					Start:            10 * telem.SecondTS,
					Mode:             writer.ModePersistOnly,
					EnableAutoCommit: new(false),
					ControlSubject:   testSubject,
				}))
				Expect(w.Write(frame.NewMulti(keys, []telem.Series{
					telem.NewSeriesV[int64](1, 2, 3),
					telem.NewSeriesV[int64](4, 5, 6),
				}))).To(BeTrue())
				committed := make(chan struct{})
				go func() {
					defer GinkgoRecover()
					defer close(committed)
					MustCommit(w)
				}()
				Eventually(ctx, committed).Should(BeClosed())
				Expect(w.Close()).To(Succeed())
			},
		)
		It(
			"Should return a storage write error from a writer that is not sync",
			func(ctx SpecContext) {
				host := testutil.NewNode(ctx)
				idx := MustSucceed(host.CreateChannels(ctx, []channel.Channel{{
					Name:        "persist_only_error_time",
					IsIndex:     true,
					DataType:    telem.TimestampT,
					Leaseholder: 1,
				}}))[0]
				free := MustSucceed(host.CreateChannels(ctx, []channel.Channel{{
					Name:        "persist_only_error_free",
					Virtual:     true,
					Leaseholder: node.KeyFree,
					DataType:    telem.Int64T,
				}}))[0]
				keys := channel.Keys{idx.Key(), free.Key()}
				w := MustSucceed(host.Framer.OpenWriter(ctx, writer.Config{
					Keys:             keys,
					Start:            10 * telem.SecondTS,
					Mode:             writer.ModePersistOnly,
					EnableAutoCommit: new(false),
					ControlSubject:   testSubject,
				}))
				Expect(w.Write(frame.NewMulti(keys, []telem.Series{
					telem.NewSeriesSecondsTSV(13, 12, 11),
					telem.NewSeriesV[int64](4, 5, 6),
				}))).To(BeTrue())
				committed := make(chan struct{})
				go func() {
					defer GinkgoRecover()
					defer close(committed)
					Expect(w.Commit()).Error().To(
						MatchError(ContainSubstring("index out of order")),
					)
				}()
				Eventually(ctx, committed).Should(BeClosed())
				Expect(w.Close()).To(MatchError(ContainSubstring("index out of order")))
			},
		)
		DescribeTable(
			"Should not stream the writes of a persist-only writer",
			func(ctx SpecContext, open func(context.Context) scenario) {
				s := DeferClose(open(ctx))
				streamer := MustSucceed(s.dist.Framer.NewStreamer(framer.StreamerConfig{
					Keys:        s.keys,
					SendOpenAck: new(true),
				}))
				_, out := confluencetestutil.Attach(streamer, 10)
				sCtx, cancel := signal.WithCancel(ctx)
				defer cancel()
				streamer.Flow(sCtx)
				Eventually(ctx, out.Outlet()).Should(Receive())
				w := MustOpen(s.dist.Framer.OpenWriter(ctx, writer.Config{
					Keys:           s.keys,
					Start:          10 * telem.SecondTS,
					Mode:           writer.ModePersistOnly,
					Sync:           new(true),
					ControlSubject: testSubject,
				}))
				Expect(w.Write(frame.NewMulti(
					s.keys,
					[]telem.Series{
						telem.NewSeriesV[int64](1, 2, 3),
						telem.NewSeriesV[int64](3, 4, 5),
						telem.NewSeriesV[int64](5, 6, 7),
					},
				))).To(BeTrue())
				Consistently(out.Outlet()).ShouldNot(Receive())
			},
			Entry("Storage", storageScenario),
			Entry("Free", freeWriterScenario),
		)
	})

	Describe("Stream Only", func() {
		var (
			host      testutil.Node
			idx, data channel.Channel
		)
		BeforeEach(func(ctx SpecContext) {
			host = testutil.NewNode(ctx)
			idx = MustSucceed(host.CreateChannels(ctx, []channel.Channel{{
				Name:     "stream_only_time",
				IsIndex:  true,
				DataType: telem.TimestampT,
			}}))[0]
			data = MustSucceed(host.CreateChannels(ctx, []channel.Channel{{
				Name:       "stream_only_data",
				DataType:   telem.Int64T,
				LocalIndex: idx.LocalKey,
			}}))[0]
		})
		// stream returns the frames that a streamer of idx and data receives.
		stream := func(ctx SpecContext) <-chan framer.StreamerResponse {
			GinkgoHelper()
			streamer := MustSucceed(host.Framer.NewStreamer(framer.StreamerConfig{
				Keys:        channel.Keys{idx.Key(), data.Key()},
				SendOpenAck: new(true),
			}))
			_, out := confluencetestutil.Attach(streamer, 10)
			sCtx, cancel := signal.WithCancel(ctx)
			DeferCleanup(cancel)
			streamer.Flow(sCtx)
			Eventually(ctx, out.Outlet()).Should(Receive())
			return out.Outlet()
		}
		It(
			"Should stream the stored channels of a stream-only writer without persisting them",
			func(ctx SpecContext) {
				frames := stream(ctx)
				keys := channel.Keys{idx.Key(), data.Key()}
				w := MustSucceed(host.Framer.OpenWriter(ctx, writer.Config{
					ControlSubject: testSubject,
					Keys:           keys,
					Start:          10 * telem.SecondTS,
					Mode:           writer.ModeStreamOnly,
				}))
				Expect(w.Write(frame.NewMulti(keys, []telem.Series{
					telem.NewSeriesSecondsTSV(10, 11, 12),
					telem.NewSeriesV[int64](1, 2, 3),
				}))).To(BeTrue())
				var res framer.StreamerResponse
				Eventually(ctx, frames).Should(Receive(&res))
				stamps := res.Frame.Get(idx.Key()).Series[0]
				Expect(res.Frame.Get(data.Key()).Series[0].Alignment).To(
					Equal(stamps.Alignment),
				)
				Expect(w.Close()).To(Succeed())
				iter := MustSucceed(host.Framer.OpenIterator(ctx, iterator.Config{
					Keys:   keys,
					Bounds: telem.TimeRangeMax,
				}))
				Expect(iter.SeekFirst()).To(BeFalse())
				Expect(iter.Close()).To(Succeed())
			},
		)
		It(
			"Should give each stored series the time range of its index series",
			func(ctx SpecContext) {
				frames := stream(ctx)
				keys := channel.Keys{idx.Key(), data.Key()}
				w := MustSucceed(host.Framer.OpenWriter(ctx, writer.Config{
					ControlSubject: testSubject,
					Keys:           keys,
					Start:          10 * telem.SecondTS,
					Mode:           writer.ModeStreamOnly,
				}))
				Expect(w.Write(frame.NewMulti(keys, []telem.Series{
					telem.NewSeriesSecondsTSV(10, 11, 12),
					telem.NewSeriesV[int64](1, 2, 3),
				}))).To(BeTrue())
				var res framer.StreamerResponse
				Eventually(ctx, frames).Should(Receive(&res))
				want := (10 * telem.SecondTS).Range(12*telem.SecondTS + 1)
				Expect(res.Frame.Get(idx.Key()).Series[0].TimeRange).To(Equal(want))
				Expect(res.Frame.Get(data.Key()).Series[0].TimeRange).To(Equal(want))
				Expect(w.Close()).To(Succeed())
			},
		)
		It(
			"Should stamp the index that a stream-only writer with auto index omits",
			func(ctx SpecContext) {
				frames := stream(ctx)
				w := MustSucceed(host.Framer.OpenWriter(ctx, writer.Config{
					ControlSubject: testSubject,
					Keys:           channel.Keys{data.Key()},
					Start:          10 * telem.SecondTS,
					Mode:           writer.ModeStreamOnly,
					AutoIndex:      new(true),
				}))
				Expect(w.Write(frame.NewUnary(
					data.Key(),
					telem.NewSeriesV[int64](1, 2, 3),
				))).To(BeTrue())
				var res framer.StreamerResponse
				Eventually(ctx, frames).Should(Receive(&res))
				stamps := res.Frame.Get(idx.Key()).Series[0]
				Expect(stamps.Len()).To(Equal(int64(3)))
				Expect(res.Frame.Get(data.Key()).Series[0].Alignment).To(
					Equal(stamps.Alignment),
				)
				Expect(w.Close()).To(Succeed())
			},
		)
	})

	Describe("Auto-Index", func() {
		It(
			"Should stamp the index of a data channel",
			func(ctx SpecContext) {
				host := testutil.NewNode(ctx)
				idx := channel.Channel{
					Name:     "auto_index_time",
					IsIndex:  true,
					DataType: telem.TimestampT,
				}
				idx = MustSucceed(host.CreateChannels(ctx, []channel.Channel{idx}))[0]
				data := channel.Channel{
					Name:       "auto_index_data",
					DataType:   telem.Float64T,
					LocalIndex: idx.LocalKey,
				}
				data = MustSucceed(host.CreateChannels(ctx, []channel.Channel{data}))[0]

				before := telem.Now()
				w := MustSucceed(host.Framer.OpenWriter(ctx, writer.Config{
					Keys:           []channel.Key{data.Key()},
					Sync:           new(true),
					AutoIndex:      new(true),
					Start:          1 * telem.SecondTS,
					ControlSubject: testSubject,
				}))
				Expect(w.Write(frame.NewUnary(
					data.Key(),
					telem.NewSeriesV(1.1, 2.2, 3.3),
				))).To(BeTrue())
				MustCommit(w)
				Expect(w.Close()).To(Succeed())
				after := telem.Now()

				iter := MustSucceed(host.Framer.OpenIterator(ctx, iterator.Config{
					Keys:   []channel.Key{idx.Key()},
					Bounds: telem.TimeRangeMax,
				}))
				Expect(iter.SeekFirst()).To(BeTrue())
				Expect(iter.Next(telem.TimeSpanMax)).To(BeTrue())
				ts := SeriesAt(iter.Value(), 0).Unmarshal[telem.TimeStamp]()
				Expect(iter.Close()).To(Succeed())

				Expect(ts).To(HaveLen(3))
				Expect(ts[0]).To(BeNumerically(">=", before))
				Expect(ts[2]).To(BeNumerically("<=", after+telem.TimeStamp(3)))
				Expect(ts[1]).To(Equal(ts[0] + 1))
				Expect(ts[2]).To(Equal(ts[0] + 2))
			},
		)
	})

	Describe("Free Write Alignment", Ordered, func() {
		It(
			"Should correctly set alignments on indexed free channels",
			func(ctx SpecContext) {
				s := DeferClose(storageScenario(ctx))
				var (
					idxCh = channel.Channel{
						Name:        "free_time",
						IsIndex:     true,
						DataType:    telem.TimestampT,
						Leaseholder: node.KeyFree,
						Virtual:     true,
					}
					dataCh = channel.Channel{
						Name:        "free",
						DataType:    telem.Float32T,
						Leaseholder: node.KeyFree,
						Virtual:     true,
					}
				)
				idxCh = MustSucceed(
					s.dist.CreateChannels(ctx, []channel.Channel{idxCh}),
				)[0]
				dataCh.LocalIndex = idxCh.LocalKey
				dataCh = MustSucceed(
					s.dist.CreateChannels(ctx, []channel.Channel{dataCh}),
				)[0]

				keys := []channel.Key{idxCh.Key(), dataCh.Key()}
				streamer := MustSucceed(s.dist.Framer.NewStreamer(framer.StreamerConfig{
					Keys:        keys,
					SendOpenAck: new(true),
				}))
				_, out := confluencetestutil.Attach(streamer, 10)
				sCtx, cancel := signal.WithCancel(ctx)
				defer cancel()
				streamer.Flow(sCtx)
				var res framer.StreamerResponse
				Eventually(ctx, out.Outlet()).Should(Receive(&res))
				s.dist.Framer.SetChannelResolver(indexResolver{
					idxCh.Key():  idxCh.Key(),
					dataCh.Key(): idxCh.Key(),
				})
				writer := MustOpen(s.dist.Framer.OpenWriter(ctx, writer.Config{
					Keys:           keys,
					Start:          10 * telem.SecondTS,
					Sync:           new(true),
					ControlSubject: testSubject,
				}))
				data := telem.NewSeriesV[float32](1, 2)
				idx := telem.NewSeriesSecondsTSV(10*telem.SecondTS, 11*telem.SecondTS)
				Expect(writer.Write(frame.NewMulti(
					keys,
					[]telem.Series{idx, data},
				))).To(BeTrue())
				Eventually(ctx, out.Outlet()).Should(Receive(&res))
				Expect(res.Frame.KeysSlice()).To(Equal(keys))
				writtenData := res.Frame.Get(dataCh.Key()).Series[0]
				Expect(writtenData).To(MatchSeriesData(data))
				writtenIdx := res.Frame.Get(idxCh.Key()).Series[0]
				Expect(writtenIdx).To(MatchSeriesData(idx))
				groupDomain := writtenData.Alignment.DomainIndex()
				Expect(groupDomain).To(BeNumerically(
					">=",
					MustSucceed(
						telem.NewAlignmentCounter(telem.LeadingDomain).Next(),
					).DomainIndex(),
				))
				Expect(writtenData.Alignment.SampleIndex()).To(BeEquivalentTo(0))
				Expect(writtenIdx.Alignment).To(Equal(writtenData.Alignment))
				Expect(writtenData.TimeRange).To(Equal(telem.TimeRangeZero))
				data = telem.NewSeriesV[float32](3, 4)
				idx = telem.NewSeriesSecondsTSV(12*telem.SecondTS, 13*telem.SecondTS)
				Expect(writer.Write(frame.NewMulti(
					keys,
					[]telem.Series{idx, data},
				))).To(BeTrue())
				Eventually(ctx, out.Outlet()).Should(Receive(&res))
				Expect(res.Frame.KeysSlice()).To(Equal(keys))
				writtenData = res.Frame.Get(dataCh.Key()).Series[0]
				Expect(writtenData).To(MatchSeriesData(data))
				writtenIdx = res.Frame.Get(idxCh.Key()).Series[0]
				Expect(writtenIdx).To(MatchSeriesData(idx))
				Expect(writtenData.Alignment.DomainIndex()).To(Equal(groupDomain))
				Expect(writtenData.Alignment.SampleIndex()).To(BeEquivalentTo(2))
				Expect(writtenIdx.Alignment).To(Equal(writtenData.Alignment))
			},
		)

		It("Should align each series of a free index in one frame after the series "+
			"before it", func(ctx SpecContext) {
			s := DeferClose(storageScenario(ctx))
			idxCh := MustSucceed(s.dist.CreateChannels(ctx, []channel.Channel{{
				Name:        "split_time",
				IsIndex:     true,
				DataType:    telem.TimestampT,
				Leaseholder: node.KeyFree,
				Virtual:     true,
			}}))[0]
			dataCh := MustSucceed(s.dist.CreateChannels(ctx, []channel.Channel{{
				Name:        "split",
				DataType:    telem.Float32T,
				Leaseholder: node.KeyFree,
				Virtual:     true,
				LocalIndex:  idxCh.LocalKey,
			}}))[0]
			idx, data := idxCh.Key(), dataCh.Key()
			keys := []channel.Key{idx, data}
			streamer := MustSucceed(s.dist.Framer.NewStreamer(framer.StreamerConfig{
				Keys:        keys,
				SendOpenAck: new(true),
			}))
			_, out := confluencetestutil.Attach(streamer, 10)
			sCtx, cancel := signal.WithCancel(ctx)
			defer cancel()
			streamer.Flow(sCtx)
			var res framer.StreamerResponse
			Eventually(ctx, out.Outlet()).Should(Receive(&res))
			s.dist.Framer.SetChannelResolver(indexResolver{idx: idx, data: idx})
			writer := MustOpen(s.dist.Framer.OpenWriter(ctx, writer.Config{
				Keys:           keys,
				Start:          10 * telem.SecondTS,
				Sync:           new(true),
				ControlSubject: testSubject,
			}))
			for range 2 {
				Expect(writer.Write(frame.NewMulti(
					[]channel.Key{idx, data, idx, data},
					[]telem.Series{
						telem.NewSeriesSecondsTSV(10, 11),
						telem.NewSeriesV[float32](1, 2),
						telem.NewSeriesSecondsTSV(12, 13, 14),
						telem.NewSeriesV[float32](3, 4, 5),
					},
				))).To(BeTrue())
				Eventually(ctx, out.Outlet()).Should(Receive(&res))
			}
			stamps, values := res.Frame.Get(idx).Series, res.Frame.Get(data).Series
			Expect(stamps).To(HaveLen(2))
			Expect(values).To(HaveLen(2))
			Expect(stamps[0].Alignment.SampleIndex()).To(BeEquivalentTo(5))
			Expect(stamps[1].Alignment).To(Equal(stamps[0].Alignment.AddSamples(2)))
			Expect(values[0].Alignment).To(Equal(stamps[0].Alignment))
			Expect(values[1].Alignment).To(Equal(stamps[1].Alignment))
		})

		It(
			"Should keep the alignments that an aligned writer sets on free channels",
			func(ctx SpecContext) {
				s := DeferClose(storageScenario(ctx))
				idxCh := MustSucceed(s.dist.CreateChannels(ctx, []channel.Channel{{
					Name:        "aligned_time",
					IsIndex:     true,
					DataType:    telem.TimestampT,
					Leaseholder: node.KeyFree,
					Virtual:     true,
				}}))[0]
				dataCh := MustSucceed(s.dist.CreateChannels(ctx, []channel.Channel{{
					Name:        "aligned",
					DataType:    telem.Float32T,
					Leaseholder: node.KeyFree,
					Virtual:     true,
					LocalIndex:  idxCh.LocalKey,
				}}))[0]
				keys := []channel.Key{idxCh.Key(), dataCh.Key()}
				streamer := MustSucceed(s.dist.Framer.NewStreamer(framer.StreamerConfig{
					Keys:        keys,
					SendOpenAck: new(true),
				}))
				_, out := confluencetestutil.Attach(streamer, 10)
				sCtx, cancel := signal.WithCancel(ctx)
				defer cancel()
				streamer.Flow(sCtx)
				var res framer.StreamerResponse
				Eventually(ctx, out.Outlet()).Should(Receive(&res))
				s.dist.Framer.SetChannelResolver(indexResolver{
					idxCh.Key():  idxCh.Key(),
					dataCh.Key(): idxCh.Key(),
				})
				writer := MustOpen(s.dist.Framer.OpenWriter(ctx, writer.Config{
					Keys:           keys,
					Start:          10 * telem.SecondTS,
					Sync:           new(true),
					ControlSubject: testSubject,
					Aligned:        new(true),
				}))
				for _, at := range []telem.Alignment{
					telem.NewAlignment(7, 3),
					telem.NewAlignment(7, 9),
				} {
					data := telem.NewSeriesV[float32](1, 2)
					data.Alignment = at
					idx := telem.NewSeriesSecondsTSV(
						10*telem.SecondTS,
						11*telem.SecondTS,
					)
					idx.Alignment = at
					Expect(writer.Write(frame.NewMulti(
						keys,
						[]telem.Series{idx, data},
					))).To(BeTrue())
					Eventually(ctx, out.Outlet()).Should(Receive(&res))
					Expect(
						res.Frame.Get(dataCh.Key()).Series[0].Alignment,
					).To(Equal(at))
					Expect(res.Frame.Get(idxCh.Key()).Series[0].Alignment).To(Equal(at))
				}
			},
		)

		It("Should relay the time of an aligned write only beside a series that names "+
			"its clock", func(ctx SpecContext) {
			s := DeferClose(storageScenario(ctx))
			chs := MustSucceed(s.dist.CreateChannels(ctx, []channel.Channel{
				{
					Name:     "stored_time",
					IsIndex:  true,
					DataType: telem.TimestampT,
				},
				{
					Name:        "calculated",
					DataType:    telem.Float32T,
					Leaseholder: node.KeyFree,
					Virtual:     true,
				},
			}))
			index, calculated := chs[0].Key(), chs[1].Key()
			sCtx, cancel := signal.WithCancel(ctx)
			defer cancel()
			stream := func(keys ...channel.Key) <-chan framer.StreamerResponse {
				GinkgoHelper()
				st := MustSucceed(s.dist.Framer.NewStreamer(framer.StreamerConfig{
					Keys:        keys,
					SendOpenAck: new(true),
				}))
				_, out := confluencetestutil.Attach(st, 10)
				st.Flow(sCtx)
				Eventually(ctx, out.Outlet()).Should(Receive())
				return out.Outlet()
			}
			both, timeOnly := stream(index, calculated), stream(index)
			s.dist.Framer.SetChannelResolver(indexResolver{})
			writer := MustOpen(s.dist.Framer.OpenWriter(ctx, writer.Config{
				Keys:           channel.Keys{calculated},
				Start:          10 * telem.SecondTS,
				Sync:           new(true),
				ControlSubject: testSubject,
				Aligned:        new(true),
			}))
			at := telem.NewAlignment(7, 3)
			data := telem.NewSeriesV[float32](1, 2)
			data.Alignment, data.Clock = at, uint32(index)
			stamps := telem.NewSeriesSecondsTSV(10, 11)
			stamps.Alignment, stamps.Clock = at, uint32(index)
			Expect(writer.Write(frame.NewMulti(
				channel.Keys{calculated, index},
				[]telem.Series{data, stamps},
			))).To(BeTrue())
			var res framer.StreamerResponse
			Eventually(ctx, both).Should(Receive(&res))
			Expect(res.Frame.Get(calculated).Series).To(HaveLen(1))
			Expect(res.Frame.Get(index).Series).To(HaveLen(1))
			Consistently(timeOnly).ShouldNot(Receive())
		})

		It("Should relay the time of an aligned write to a streamer that got the same "+
			"time after its data", func(ctx SpecContext) {
			s := DeferClose(storageScenario(ctx))
			chs := MustSucceed(s.dist.CreateChannels(ctx, []channel.Channel{
				{
					Name:     "stored_time",
					IsIndex:  true,
					DataType: telem.TimestampT,
				},
				{
					Name:        "first",
					DataType:    telem.Float32T,
					Leaseholder: node.KeyFree,
					Virtual:     true,
				},
				{
					Name:        "second",
					DataType:    telem.Float32T,
					Leaseholder: node.KeyFree,
					Virtual:     true,
				},
			}))
			index, first, second := chs[0].Key(), chs[1].Key(), chs[2].Key()
			sCtx, cancel := signal.WithCancel(ctx)
			defer cancel()
			st := MustSucceed(s.dist.Framer.NewStreamer(framer.StreamerConfig{
				Keys:        channel.Keys{first, second},
				SendOpenAck: new(true),
			}))
			_, out := confluencetestutil.Attach(st, 10)
			st.Flow(sCtx)
			Eventually(ctx, out.Outlet()).Should(Receive())
			s.dist.Framer.SetChannelResolver(indexResolver{})
			writer := MustOpen(s.dist.Framer.OpenWriter(ctx, writer.Config{
				Keys:           channel.Keys{first, second},
				Start:          10 * telem.SecondTS,
				Sync:           new(true),
				ControlSubject: testSubject,
				Aligned:        new(true),
			}))
			at := telem.NewAlignment(7, 3)
			data := telem.NewSeriesV[float32](1, 2)
			data.Alignment, data.Clock = at, uint32(index)
			stamps := telem.NewSeriesSecondsTSV(10, 11)
			stamps.Alignment, stamps.Clock = at, uint32(index)
			relayed := func(fr frame.Frame) []channel.Key {
				GinkgoHelper()
				Expect(writer.Write(fr)).To(BeTrue())
				var res framer.StreamerResponse
				Eventually(ctx, out.Outlet()).Should(Receive(&res))
				return res.Frame.KeysSlice()
			}
			Expect(relayed(frame.NewUnary(first, data))).
				To(Equal([]channel.Key{first}))
			Expect(relayed(frame.NewUnary(index, stamps))).
				To(Equal([]channel.Key{index}))
			Expect(relayed(frame.NewMulti(
				channel.Keys{second, index},
				[]telem.Series{data, stamps},
			))).To(ConsistOf(second, index))
		})

		It(
			"Should stamp index-less free channels with the host's clock",
			func(ctx SpecContext) {
				s := DeferClose(storageScenario(ctx))
				ch := channel.Channel{
					Name:        "free_unindexed",
					DataType:    telem.Int64T,
					Leaseholder: node.KeyFree,
					Virtual:     true,
				}
				ch = MustSucceed(s.dist.CreateChannels(ctx, []channel.Channel{ch}))[0]
				keys := channel.Keys{ch.Key()}
				streamer := MustSucceed(s.dist.Framer.NewStreamer(framer.StreamerConfig{
					Keys:        keys,
					SendOpenAck: new(true),
				}))
				_, out := confluencetestutil.Attach(streamer, 10)
				sCtx, cancel := signal.WithCancel(ctx)
				defer cancel()
				streamer.Flow(sCtx)
				var res framer.StreamerResponse
				Eventually(ctx, out.Outlet()).Should(Receive(&res))
				s.dist.Framer.SetChannelResolver(indexResolver{})
				writer := MustOpen(s.dist.Framer.OpenWriter(ctx, writer.Config{
					Keys:           keys,
					Start:          10 * telem.SecondTS,
					Sync:           new(true),
					ControlSubject: testSubject,
				}))
				data := telem.NewSeriesV[int64](1, 2)
				data.TimeRange = telem.TimeRange{
					Start: 1 * telem.SecondTS,
					End:   2 * telem.SecondTS,
				}
				before := telem.Now()
				Expect(writer.Write(frame.NewUnary(ch.Key(), data))).To(BeTrue())
				Eventually(ctx, out.Outlet()).Should(Receive(&res))
				after := telem.Now()
				written := res.Frame.Get(ch.Key()).Series[0]
				Expect(written).To(MatchSeriesData(data))
				Expect(written.TimeRange.Span()).To(Equal(2 * telem.Nanosecond))
				Expect(written.TimeRange.Start).To(BeNumerically(">=", before))
				Expect(written.TimeRange.Start).To(BeNumerically("<=", after))
			},
		)

		It(
			"Should give the samples of an index-less free channel distinct alignments",
			func(ctx SpecContext) {
				s := DeferClose(storageScenario(ctx))
				ch := channel.Channel{
					Name:        "free_unindexed_aligned",
					DataType:    telem.Int64T,
					Leaseholder: node.KeyFree,
					Virtual:     true,
				}
				ch = MustSucceed(s.dist.CreateChannels(ctx, []channel.Channel{ch}))[0]
				keys := channel.Keys{ch.Key()}
				streamer := MustSucceed(s.dist.Framer.NewStreamer(framer.StreamerConfig{
					Keys:        keys,
					SendOpenAck: new(true),
				}))
				_, out := confluencetestutil.Attach(streamer, 10)
				sCtx, cancel := signal.WithCancel(ctx)
				defer cancel()
				streamer.Flow(sCtx)
				var res framer.StreamerResponse
				Eventually(ctx, out.Outlet()).Should(Receive(&res))
				s.dist.Framer.SetChannelResolver(indexResolver{})
				writer := MustOpen(s.dist.Framer.OpenWriter(ctx, writer.Config{
					Keys:           keys,
					Start:          10 * telem.SecondTS,
					Sync:           new(true),
					ControlSubject: testSubject,
				}))
				Expect(writer.Write(frame.NewMulti(
					channel.Keys{ch.Key(), ch.Key()},
					[]telem.Series{
						telem.NewSeriesV[int64](1, 2),
						telem.NewSeriesV[int64](3),
					},
				))).To(BeTrue())
				Eventually(ctx, out.Outlet()).Should(Receive(&res))
				series := res.Frame.Get(ch.Key()).Series
				Expect(series).To(HaveLen(2))
				Expect(series[1].Alignment).To(Equal(series[0].Alignment.AddSamples(2)))
				Expect(writer.Write(frame.NewUnary(
					ch.Key(),
					telem.NewSeriesV[int64](4),
				))).To(BeTrue())
				Eventually(ctx, out.Outlet()).Should(Receive(&res))
				next := res.Frame.Get(ch.Key()).Series[0]
				Expect(next.Alignment).To(Equal(series[1].Alignment.AddSamples(1)))
			},
		)

		It(
			"Should return an error when no channel resolver is configured",
			func(ctx SpecContext) {
				s := DeferClose(storageScenario(ctx))
				ch := channel.Channel{
					Name:        "free_unresolved",
					DataType:    telem.Int64T,
					Leaseholder: node.KeyFree,
					Virtual:     true,
				}
				ch = MustSucceed(s.dist.CreateChannels(ctx, []channel.Channel{ch}))[0]
				s.dist.Framer.SetChannelResolver(nil)
				Expect(s.dist.Framer.OpenWriter(ctx, writer.Config{
					Keys:           channel.Keys{ch.Key()},
					Start:          10 * telem.SecondTS,
					ControlSubject: testSubject,
				})).Error().To(MatchError(
					ContainSubstring("no channel resolver configured"),
				))
			},
		)
	})

	Describe("Virtual Write Stamps", func() {
		// writeAndReceive writes the series to the keys in one frame and returns the
		// series streamed for each key with the instants that bound the write.
		writeAndReceive := func(
			ctx SpecContext,
			s scenario,
			keys channel.Keys,
			series ...telem.Series,
		) (map[channel.Key][]telem.Series, telem.TimeStamp, telem.TimeStamp) {
			GinkgoHelper()
			unique := keys.Unique()
			out := confluence.NewStream[framer.StreamerResponse](10)
			sCtx, cancel := signal.WithCancel(ctx)
			DeferCleanup(cancel)
			streamer := MustSucceed(s.dist.Framer.NewStreamer(framer.StreamerConfig{
				Keys:        unique,
				SendOpenAck: new(true),
			}))
			streamer.InFrom(confluence.NewStream[framer.StreamerRequest](1))
			streamer.OutTo(out)
			streamer.Flow(sCtx)
			var res framer.StreamerResponse
			Eventually(ctx, out.Outlet()).Should(Receive(&res))
			w := MustOpen(s.dist.Framer.OpenWriter(ctx, writer.Config{
				Keys:           unique,
				Start:          10 * telem.SecondTS,
				Sync:           new(true),
				ControlSubject: testSubject,
			}))
			for i := range series {
				series[i].TimeRange = telem.TimeRange{
					Start: 1 * telem.SecondTS,
					End:   2 * telem.SecondTS,
				}
			}
			before := telem.Now()
			Expect(w.Write(frame.NewMulti(keys, series))).To(BeTrue())
			received := make(map[channel.Key][]telem.Series, len(unique))
			for n := 0; n < len(series); {
				Eventually(ctx, out.Outlet()).Should(Receive(&res))
				for _, k := range unique {
					got := res.Frame.Get(k).Series
					received[k] = append(received[k], got...)
					n += len(got)
				}
			}
			return received, before, telem.Now()
		}

		pairs := func(keys channel.Keys) []telem.Series {
			series := make([]telem.Series, len(keys))
			for i := range series {
				series[i] = telem.NewSeriesV[int64](1, 2)
			}
			return series
		}

		DescribeTable(
			"Should stamp each sample of a virtual series 1ns after the one before",
			func(ctx SpecContext, open func(context.Context) scenario) {
				s := DeferClose(open(ctx))
				received, before, after := writeAndReceive(
					ctx,
					s,
					s.keys,
					pairs(s.keys)...,
				)
				for _, k := range s.keys {
					Expect(received[k]).To(HaveLen(1))
					written := received[k][0]
					Expect(
						written,
					).To(MatchSeriesData(telem.NewSeriesV[int64](1, 2)))
					Expect(written.TimeRange.Span()).To(Equal(2 * telem.Nanosecond))
					Expect(written.TimeRange.Start).To(BeNumerically(">=", before))
					Expect(written.TimeRange.Start).To(BeNumerically("<=", after))
				}
			},
			Entry("Storage", storageScenario),
			Entry("Free", freeWriterScenario),
		)

		DescribeTable(
			"Should span a virtual series 1ns for each sample",
			func(ctx SpecContext, length int) {
				s := DeferClose(storageScenario(ctx))
				series := make([]telem.Series, len(s.keys))
				for i := range series {
					series[i] = telem.NewSeries(make([]int64, length))
				}
				received, _, _ := writeAndReceive(ctx, s, s.keys, series...)
				for _, k := range s.keys {
					Expect(
						received[k][0].TimeRange.Span(),
					).To(Equal(telem.TimeSpan(length) * telem.Nanosecond))
				}
			},
			Entry("One sample", 1),
			Entry("Three samples", 3),
			Entry("A thousand samples", 1000),
		)

		It(
			"Should span a variable-length virtual series 1ns for each sample",
			func(ctx SpecContext) {
				s := DeferClose(storageScenario(ctx))
				ch := MustSucceed(s.dist.CreateChannels(ctx, []channel.Channel{{
					Name:     "strings",
					Virtual:  true,
					DataType: telem.StringT,
				}}))[0]
				keys := channel.Keys{ch.Key()}
				received, _, _ := writeAndReceive(
					ctx,
					s,
					keys,
					telem.NewSeriesV("a", "bcdef"),
				)
				Expect(
					received[ch.Key()][0].TimeRange.Span(),
				).To(Equal(2 * telem.Nanosecond))
			},
		)

		It(
			"Should start every virtual series in one write at one instant",
			func(ctx SpecContext) {
				s := DeferClose(storageScenario(ctx))
				received, _, _ := writeAndReceive(
					ctx,
					s,
					s.keys,
					telem.NewSeriesV[int64](1),
					telem.NewSeriesV[int64](1, 2),
					telem.NewSeriesV[int64](1, 2, 3),
				)
				start := received[s.keys[0]][0].TimeRange.Start
				for i, k := range s.keys {
					Expect(received[k][0].TimeRange).To(Equal(
						start.SpanRange(telem.TimeSpan(i+1) * telem.Nanosecond),
					))
				}
			},
		)

		DescribeTable(
			"Should stamp a channel's series in one frame 1ns for each sample, in order",
			func(ctx SpecContext, open func(context.Context) scenario) {
				s := DeferClose(open(ctx))
				k := s.keys[0]
				received, _, _ := writeAndReceive(
					ctx,
					s,
					channel.Keys{k, k},
					telem.NewSeriesV[int64](1, 2),
					telem.NewSeriesV[int64](3),
				)
				Expect(received[k]).To(HaveLen(2))
				first, second := received[k][0].TimeRange, received[k][1].TimeRange
				Expect(first.Span()).To(Equal(2 * telem.Nanosecond))
				Expect(second).To(Equal(first.End.SpanRange(telem.Nanosecond)))
			},
			Entry("Storage", storageScenario),
			Entry("Free", freeWriterScenario),
		)

		It(
			"Should align indexed free channels and stamp index-less ones in one frame",
			func(ctx SpecContext) {
				s := DeferClose(storageScenario(ctx))
				idx := MustSucceed(s.dist.CreateChannels(ctx, []channel.Channel{{
					Name:        "mixed_time",
					IsIndex:     true,
					DataType:    telem.TimestampT,
					Leaseholder: node.KeyFree,
					Virtual:     true,
				}}))[0]
				created := MustSucceed(s.dist.CreateChannels(ctx, []channel.Channel{
					{
						Name:        "mixed_data",
						DataType:    telem.Float32T,
						Leaseholder: node.KeyFree,
						Virtual:     true,
						LocalIndex:  idx.LocalKey,
					},
					{
						Name:        "mixed_unindexed",
						DataType:    telem.Int64T,
						Leaseholder: node.KeyFree,
						Virtual:     true,
					},
				}))
				data, unindexed := created[0], created[1]
				s.dist.Framer.SetChannelResolver(indexResolver{
					idx.Key():  idx.Key(),
					data.Key(): idx.Key(),
				})
				received, _, _ := writeAndReceive(
					ctx,
					s,
					channel.Keys{
						idx.Key(),
						data.Key(),
						unindexed.Key(),
						unindexed.Key(),
					},
					telem.NewSeriesSecondsTSV(10*telem.SecondTS, 11*telem.SecondTS),
					telem.NewSeriesV[float32](1, 2),
					telem.NewSeriesV[int64](1, 2),
					telem.NewSeriesV[int64](3),
				)
				client := telem.TimeRange{
					Start: 1 * telem.SecondTS,
					End:   2 * telem.SecondTS,
				}
				writtenIdx, writtenData := received[idx.Key()][0], received[data.Key()][0]
				Expect(writtenIdx.TimeRange).To(Equal(client))
				Expect(writtenData.TimeRange).To(Equal(client))
				Expect(writtenData.Alignment).To(Equal(writtenIdx.Alignment))
				Expect(received[unindexed.Key()]).To(HaveLen(2))
				first := received[unindexed.Key()][0].TimeRange
				second := received[unindexed.Key()][1].TimeRange
				Expect(first.Span()).To(Equal(2 * telem.Nanosecond))
				Expect(second).To(Equal(first.End.SpanRange(telem.Nanosecond)))
			},
		)
	})
})

// indexResolver resolves the records of free channels from a fixed key-to-index map.
type indexResolver map[channel.Key]channel.Key

func (r indexResolver) Resolve(
	_ context.Context,
	keys channel.Keys,
) (map[channel.Key]channel.Channel, error) {
	records := make(map[channel.Key]channel.Channel, len(keys))
	for _, k := range keys {
		if idx, ok := r[k]; ok {
			records[k] = channel.Channel{
				Leaseholder: k.Lease(),
				LocalKey:    k.LocalKey(),
				LocalIndex:  idx.LocalKey(),
			}
		} else if k.Free() {
			records[k] = channel.Channel{
				Leaseholder: k.Lease(),
				LocalKey:    k.LocalKey(),
				Virtual:     true,
			}
		}
	}
	return records, nil
}

type scenario struct {
	dist   testutil.Node
	closer io.Closer
	name   string
	keys   channel.Keys
}

func (s scenario) Close() error { return s.closer.Close() }

func newChannelSet() []channel.Channel {
	return []channel.Channel{
		{
			Name:     "test1",
			Virtual:  true,
			DataType: telem.Int64T,
		},
		{
			Name:     "test2",
			Virtual:  true,
			DataType: telem.Int64T,
		},
		{
			Name:     "test3",
			Virtual:  true,
			DataType: telem.Int64T,
		},
	}
}

func storageScenario(ctx context.Context) scenario {
	GinkgoHelper()
	channels := newChannelSet()
	node := testutil.OpenNode(GinkgoT().Context())
	channels = MustSucceed(node.CreateChannels(ctx, channels))
	keys := channel.KeysFromChannels(channels)
	return scenario{
		name:   "Storage",
		keys:   keys,
		dist:   node,
		closer: node,
	}
}

func freeWriterScenario(ctx context.Context) scenario {
	GinkgoHelper()
	channels := newChannelSet()
	dist := testutil.OpenNode(GinkgoT().Context())
	for i, ch := range channels {
		ch.Leaseholder = node.KeyFree
		ch.Virtual = true
		channels[i] = ch
	}
	channels = MustSucceed(dist.CreateChannels(ctx, channels))
	keys := channel.KeysFromChannels(channels)
	return scenario{name: "Free Writes", keys: keys, dist: dist, closer: dist}
}

// frameBuilder builds a frame of the given data values at the given seconds.
type frameBuilder = func(values []int64, seconds ...telem.TimeStamp) frame.Frame
