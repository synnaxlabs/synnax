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

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/gorp"
	distchannel "github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/node"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/framer/writer"
	"github.com/synnaxlabs/x/confluence"
	confluencetestutil "github.com/synnaxlabs/x/confluence/testutil"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

func malformedVariableSeries() telem.Series {
	s := telem.NewSeriesV("ok")
	s.Data = append(s.Data, 0xFF, 0xFF)
	return s
}

var _ = Describe("Writer", func() {
	createIndexed := func(
		ctx SpecContext, dataType telem.DataType,
	) (channel.Channel, channel.Channel) {
		GinkgoHelper()
		idxCh := channel.Channel{
			Name:     UniqueChannelName(),
			DataType: telem.TimestampT,
			IsIndex:  true,
		}
		Expect(mockNode.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return channelSvc.NewWriter(tx).Create(ctx, &idxCh)
		})).To(Succeed())
		dataCh := channel.Channel{
			Name:       UniqueChannelName(),
			DataType:   dataType,
			LocalIndex: idxCh.LocalKey,
		}
		Expect(mockNode.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return channelSvc.NewWriter(tx).Create(ctx, &dataCh)
		})).To(Succeed())
		return idxCh, dataCh
	}

	// openStreamer streams keys until the spec ends and returns its responses after the
	// open acknowledgement.
	openStreamer := func(
		ctx SpecContext,
		keys channel.Keys,
	) confluence.Outlet[framer.StreamerResponse] {
		GinkgoHelper()
		streamer := MustSucceed(mockNode.Framer.NewStreamer(framer.StreamerConfig{
			Keys:        keys,
			SendOpenAck: new(true),
		}))
		_, out := confluencetestutil.Attach(streamer, 10)
		sCtx, cancel := signal.WithCancel(ctx)
		DeferCleanup(cancel)
		streamer.Flow(sCtx)
		Eventually(out.Outlet()).Should(Receive())
		return out
	}

	createVirtual := func(ctx SpecContext) channel.Channel {
		GinkgoHelper()
		ch := channel.Channel{
			Name:     UniqueChannelName(),
			DataType: telem.Int64T,
			Virtual:  true,
		}
		Expect(mockNode.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return channelSvc.NewWriter(tx).Create(ctx, &ch)
		})).To(Succeed())
		return ch
	}

	It("Should return no end from a commit that fails", func(ctx SpecContext) {
		// Commits walk a map of indexes, so most commit before the one that fails.
		keys := make(channel.Keys, 8)
		series := make([]telem.Series, len(keys))
		for i := range keys {
			ch := channel.Channel{
				Name:     UniqueChannelName(),
				DataType: telem.TimestampT,
				IsIndex:  true,
			}
			Expect(mockNode.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).Create(ctx, &ch)
			})).To(Succeed())
			keys[i] = ch.Key()
			series[i] = telem.NewSeriesSecondsTSV(1, 30)
		}
		live := MustSucceed(writerSvc.Open(ctx, writer.Config{
			ControlSubject: control.Subject{Key: "live", Name: "Live"},
			Keys:           keys[:1],
			Start:          10 * telem.SecondTS,
			Sync:           new(true),
		}))
		fill := MustSucceed(writerSvc.Open(ctx, writer.Config{
			ControlSubject:   testSubject,
			Keys:             keys,
			Start:            1 * telem.SecondTS,
			Mode:             writer.ModePersistOnly,
			EnableAutoCommit: new(false),
			Sync:             new(true),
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

	It("Should go on after late samples when it is not sync", func(ctx SpecContext) {
		idxCh, dataCh := createIndexed(ctx, telem.Int64T)
		keys := channel.Keys{idxCh.Key(), dataCh.Key()}
		w := MustSucceed(writerSvc.Open(ctx, writer.Config{
			ControlSubject: testSubject,
			Keys:           keys,
			Start:          10 * telem.SecondTS,
			SkipsLate:      new(true),
		}))
		write := func(stamp telem.TimeStamp) {
			GinkgoHelper()
			Expect(w.Write(frame.NewMulti(keys, []telem.Series{
				telem.NewSeriesSecondsTSV(stamp),
				telem.NewSeriesV(int64(stamp)),
			}))).To(BeTrue())
		}
		write(10)
		// The writer reads a response or sends a request at random, so one late write
		// does not try both.
		for range 50 {
			write(10)
		}
		write(11)
		Expect(MustCommit(w)).To(Equal(11*telem.SecondTS + 1))
		Expect(w.Close()).To(Succeed())
	})

	DescribeTable("Should return ErrClosed when a canceled context ends the pipeline",
		func(ctx SpecContext, exec func(*writer.Writer, frame.Frame)) {
			idxCh, dataCh := createIndexed(ctx, telem.Float64T)
			keys := channel.Keys{idxCh.Key(), dataCh.Key()}
			cfg := writer.Config{
				ControlSubject:    testSubject,
				Keys:              keys,
				Start:             telem.SecondTS,
				Authorities:       []control.Authority{control.AuthorityAbsolute},
				ErrOnUnauthorized: new(true),
				Sync:              new(true),
			}
			cCtx, cancel := context.WithCancel(ctx)
			defer cancel()
			w := MustSucceed(writerSvc.Open(cCtx, cfg))
			cancel()
			Eventually(func() error {
				next, err := writerSvc.Open(ctx, cfg)
				if err != nil {
					return err
				}
				return next.Close()
			}).Should(Succeed())
			exec(w, frame.NewMulti(keys, []telem.Series{
				telem.NewSeriesSecondsTSV(1),
				telem.NewSeriesV(1.0),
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

	It(
		"Should report a commit without control",
		func(ctx SpecContext) {
			ch := channel.Channel{
				Name:     UniqueChannelName(),
				DataType: telem.TimestampT,
				IsIndex:  true,
			}
			Expect(mockNode.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).Create(ctx, &ch)
			})).To(Succeed())
			keys := channel.Keys{ch.Key()}
			w := MustSucceed(writerSvc.Open(ctx, writer.Config{
				ControlSubject:   control.Subject{Key: "low", Name: "low"},
				Keys:             keys,
				Start:            10 * telem.SecondTS,
				Authorities:      []control.Authority{1},
				EnableAutoCommit: new(false),
				Sync:             new(true),
			}))
			Expect(w.Write(frame.NewUnary(
				ch.Key(),
				telem.NewSeriesSecondsTSV(10),
			))).To(BeTrue())
			holder := MustSucceed(writerSvc.Open(ctx, writer.Config{
				ControlSubject: control.Subject{Key: "high", Name: "high"},
				Keys:           keys,
				Start:          10 * telem.SecondTS,
				Authorities:    []control.Authority{control.AuthorityAbsolute},
				Sync:           new(true),
			}))
			end, authorized := MustSucceed2(w.Commit())
			Expect(authorized).To(BeFalse())
			Expect(end).To(BeZero())
			Expect(holder.Close()).To(Succeed())
			Expect(w.Write(frame.NewUnary(
				ch.Key(),
				telem.NewSeriesSecondsTSV(11),
			))).To(BeTrue())
			Expect(MustCommit(w)).To(Equal(11*telem.SecondTS + 1))
			Expect(w.Close()).To(Succeed())
		},
	)

	Describe("Open Errors", func() {
		It(
			"Should return a validation error when opening with no keys",
			func(ctx SpecContext) {
				Expect(writerSvc.Open(ctx, writer.Config{Start: telem.SecondTS})).
					Error().To(MatchError(ContainSubstring("keys: must be non-empty")))
			},
		)
		It(
			"Should return a validation error when opening a stream with no keys",
			func(ctx SpecContext) {
				Expect(writerSvc.NewStream(ctx, writer.Config{Start: telem.SecondTS})).
					Error().To(MatchError(ContainSubstring("keys: must be non-empty")))
			},
		)
		It(
			"Should return an error when opening with a nonexistent channel",
			func(ctx SpecContext) {
				Expect(writerSvc.Open(ctx, writer.Config{
					ControlSubject: testSubject,
					Keys: channel.Keys{
						distchannel.NewKey(mockNode.Identity.HostKey, 9999),
					},
					Start: telem.SecondTS,
				})).Error().To(MatchError(query.ErrNotFound))
			},
		)
		It(
			"Should return an error when opening a stream with a nonexistent channel",
			func(ctx SpecContext) {
				Expect(writerSvc.NewStream(ctx, writer.Config{
					ControlSubject: testSubject,
					Keys: channel.Keys{
						distchannel.NewKey(mockNode.Identity.HostKey, 9999),
					},
					Start: telem.SecondTS,
				})).Error().To(MatchError(query.ErrNotFound))
			},
		)
		It(
			"Should return an error when opening with a nonexistent free channel",
			func(ctx SpecContext) {
				Expect(writerSvc.Open(ctx, writer.Config{
					ControlSubject: testSubject,
					Keys: channel.Keys{
						distchannel.NewKey(node.KeyFree, 9999),
					},
					Start: telem.SecondTS,
				})).Error().To(MatchError(query.ErrNotFound))
			},
		)
		It(
			"Should return an error when a nonexistent free channel is mixed with valid keys",
			func(ctx SpecContext) {
				ch := createVirtual(ctx)
				Expect(writerSvc.NewStream(ctx, writer.Config{
					ControlSubject: testSubject,
					Keys: channel.Keys{
						ch.Key(),
						distchannel.NewKey(node.KeyFree, 9999),
					},
					Start: telem.SecondTS,
				})).Error().To(MatchError(query.ErrNotFound))
			},
		)
	})

	Describe("Reserved Channels", func() {
		It("Should refuse a writer on a reserved channel", func(ctx SpecContext) {
			ch := createVirtual(ctx)
			svc := MustSucceed(writer.NewService(writer.ServiceConfig{
				Framer:   mockNode.Framer,
				Channel:  channelSvc,
				DB:       mockNode.DB,
				Reserved: func(k channel.Key) bool { return k == ch.Key() },
			}))
			Expect(svc.NewStream(ctx, writer.Config{
				ControlSubject: testSubject,
				Keys:           channel.Keys{ch.Key()},
				Start:          telem.SecondTS,
			})).Error().To(MatchError(fmt.Sprintf(
				"channel %d holds changes that only the Core writes: validation error",
				ch.Key(),
			)))
		})
	})

	Describe("Frame Errors", func() {
		It(
			"Should return an error when a frame key is not in the writer's key set",
			func(ctx SpecContext) {
				ch, other := createVirtual(ctx), createVirtual(ctx)
				w := MustSucceed(writerSvc.Open(ctx, writer.Config{
					ControlSubject: testSubject,
					Keys:           channel.Keys{ch.Key()},
					Start:          10 * telem.SecondTS,
					Sync:           new(true),
				}))
				Expect(w.Write(frame.NewMulti(
					[]channel.Key{ch.Key(), other.Key()},
					[]telem.Series{
						telem.NewSeriesV[int64](1, 2, 3),
						telem.NewSeriesV[int64](4, 5, 6),
					},
				))).Error().To(And(
					MatchError(validate.ErrValidation),
					MatchError(fmt.Sprintf(
						"channel <%d>: not opened by the writer: validation error",
						other.Key(),
					)),
				))
				Expect(w.Close()).To(MatchError(validate.ErrValidation))
			},
		)
		It("Should reject an out-of-bounds command", func(ctx SpecContext) {
			ch := createVirtual(ctx)
			s := MustSucceed(writerSvc.NewStream(ctx, writer.Config{
				ControlSubject: testSubject,
				Keys:           channel.Keys{ch.Key()},
				Start:          10 * telem.SecondTS,
			}))
			sCtx, cancel := signal.WithCancel(ctx)
			defer cancel()
			inlet, outlet := confluencetestutil.Attach(s)
			s.Flow(
				sCtx,
				confluence.CloseOutputInletsOnExit(),
				confluence.CancelOnFail(),
			)
			inlet.Inlet() <- writer.Request{Command: writer.CommandEndDomain + 1}
			Eventually(outlet.Outlet()).Should(BeClosed())
			Expect(sCtx.Wait()).To(MatchError(validate.ErrValidation))
		})
	})

	Describe("The clock of a written channel", func() {
		// open opens a node, an index and a data channel on it, and a writer of the
		// data channel alone. The config of the writer names the index as a clock when
		// named is true.
		open := func(
			ctx SpecContext,
			named bool,
		) (testutil.Node, channel.Channel, channel.Channel, *writer.Writer) {
			GinkgoHelper()
			n, channels, writers := openServices(ctx)
			idx := channel.Channel{
				Name:     UniqueChannelName(),
				DataType: telem.TimestampT,
				IsIndex:  true,
			}
			Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return channels.NewWriter(tx).Create(ctx, &idx)
			})).To(Succeed())
			data := channel.Channel{
				Name:       UniqueChannelName(),
				DataType:   telem.Int64T,
				LocalIndex: idx.LocalKey,
			}
			Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return channels.NewWriter(tx).Create(ctx, &data)
			})).To(Succeed())
			var clocks channel.Keys
			if named {
				clocks = channel.Keys{idx.Key()}
			}
			w := MustSucceed(writers.Open(ctx, writer.Config{
				ControlSubject:   testSubject,
				Keys:             channel.Keys{data.Key()},
				Clocks:           clocks,
				Start:            10 * telem.SecondTS,
				EnableAutoCommit: new(false),
				Sync:             new(true),
			}))
			return n, idx, data, w
		}
		stamped := func(idx, data channel.Channel) frame.Frame {
			return frame.NewMulti(
				[]channel.Key{idx.Key(), data.Key()},
				[]telem.Series{
					telem.NewSeriesSecondsTSV(10, 11),
					telem.NewSeriesV[int64](1, 2),
				},
			)
		}
		It("Should write the clock of a written channel on the pointer log",
			func(ctx SpecContext) {
				n, idx, data, w := open(ctx, true)
				Expect(w.Write(stamped(idx, data))).To(BeTrue())
				MustCommit(w)
				Expect(w.Close()).To(Succeed())
				stored := MustSucceed(n.Storage.TS.Read(
					ctx,
					telem.TimeRangeMax,
					cesium.ChannelKey(idx.Key()),
				))
				Expect(DataOf(stored.Get(cesium.ChannelKey(idx.Key())))).
					To(Equal(telem.NewSeriesSecondsTSV(10, 11).Data))
			},
		)
		It("Should store a channel with no index on the clock that storage picked",
			func(ctx SpecContext) {
				n, channels, writers := openServices(ctx)
				free := channel.Channel{
					Name:     UniqueChannelName(),
					DataType: telem.Int64T,
				}
				Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
					return channels.NewWriter(tx).Create(ctx, &free)
				})).To(Succeed())
				w := MustSucceed(writers.Open(ctx, writer.Config{
					ControlSubject:   testSubject,
					Keys:             channel.Keys{free.Key()},
					Start:            10 * telem.SecondTS,
					EnableAutoCommit: new(false),
					Sync:             new(true),
				}))
				Expect(w.Clocks()).To(Equal(writer.PickedClocks{
					free.Key(): channel.Key(freeClock),
				}))
				Expect(w.Write(frame.NewMulti(
					[]channel.Key{channel.Key(freeClock), free.Key()},
					[]telem.Series{
						telem.NewSeriesSecondsTSV(10, 11),
						telem.NewSeriesV[int64](1, 2),
					},
				))).To(BeTrue())
				MustCommit(w)
				Expect(w.Close()).To(Succeed())
				stored := MustSucceed(n.Storage.TS.Read(
					ctx,
					telem.TimeRangeMax,
					cesium.ChannelKey(free.Key()),
				)).Get(cesium.ChannelKey(free.Key()))
				Expect(DataOf(stored)).To(Equal(telem.NewSeriesV[int64](1, 2).Data))
				Expect(stored.Series[0].Clock).To(Equal(freeClock))
			},
		)
		It("Should return from NewTimedStream the clock that storage picked for a "+
			"channel with no index", func(ctx SpecContext) {
			n, channels, writers := openServices(ctx)
			free := channel.Channel{
				Name:     UniqueChannelName(),
				DataType: telem.Int64T,
			}
			Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return channels.NewWriter(tx).Create(ctx, &free)
			})).To(Succeed())
			s, picked := MustSucceed2(writers.NewTimedStream(ctx, writer.Config{
				ControlSubject: testSubject,
				Keys:           channel.Keys{free.Key()},
				Start:          10 * telem.SecondTS,
			}))
			Expect(picked).To(Equal(writer.PickedClocks{
				free.Key(): channel.Key(freeClock),
			}))
			sCtx, cancel := signal.Isolated()
			defer cancel()
			in, _ := confluencetestutil.Attach(s, 1)
			s.Flow(sCtx, confluence.CloseOutputInletsOnExit())
			in.Close()
			Expect(sCtx.Wait()).To(Succeed())
		})
		It("Should end the domain of the clock that storage picked for a channel with "+
			"no index, so that late data lands", func(ctx SpecContext) {
			n, channels, writers := openServices(ctx)
			free := channel.Channel{
				Name:     UniqueChannelName(),
				DataType: telem.Int64T,
			}
			Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return channels.NewWriter(tx).Create(ctx, &free)
			})).To(Succeed())
			// write writes a sample to free on clock at each of two seconds.
			write := func(w *writer.Writer, clock channel.Key, first telem.TimeStamp) {
				GinkgoHelper()
				Expect(w.Write(frame.NewMulti(
					[]channel.Key{clock, free.Key()},
					[]telem.Series{
						telem.NewSeriesSecondsTSV(first, first+1),
						telem.NewSeriesV(int64(first), int64(first+1)),
					},
				))).To(BeTrue())
				MustCommit(w)
			}
			w := MustSucceed(writers.Open(ctx, writer.Config{
				ControlSubject: testSubject,
				Keys:           channel.Keys{free.Key()},
				Start:          10 * telem.SecondTS,
				Sync:           new(true),
			}))
			clock := channel.Key(freeClock)
			write(w, clock, 10)
			Expect(w.EndDomain(channel.Keys{clock})).To(BeTrue())
			write(w, clock, 20)
			fill := MustSucceed(writers.Open(ctx, writer.Config{
				ControlSubject: testSubject,
				Keys:           channel.Keys{free.Key()},
				Start:          12 * telem.SecondTS,
				Mode:           writer.ModePersistOnly,
				Sync:           new(true),
			}))
			write(fill, clock+1, 12)
			Expect(fill.Close()).To(Succeed())
			Expect(w.Close()).To(Succeed())
			stored := MustSucceed(n.Storage.TS.Read(
				ctx,
				telem.TimeRangeMax,
				cesium.ChannelKey(free.Key()),
			)).Get(cesium.ChannelKey(free.Key()))
			Expect(DataOf(stored)).
				To(Equal(telem.NewSeriesV[int64](10, 11, 12, 13, 20, 21).Data))
		})
		It("Should return no clocks from NewTimedStream for a key with no channel",
			func(ctx SpecContext) {
				_, _, writers := openServices(ctx)
				Expect(writers.NewTimedStream(ctx, writer.Config{
					ControlSubject: testSubject,
					Keys:           channel.Keys{distchannel.NewKey(1, 9999)},
					Start:          10 * telem.SecondTS,
				})).Error().To(MatchError(query.ErrNotFound))
			},
		)
		It("Should refuse a series of the clock of the wrong data type on the "+
			"pointer log", func(ctx SpecContext) {
			_, idx, data, w := open(ctx, true)
			Expect(w.Write(frame.NewMulti(
				[]channel.Key{idx.Key(), data.Key()},
				[]telem.Series{telem.NewSeriesV(10.0), telem.NewSeriesV[int64](1)},
			))).Error().To(MatchError(fmt.Sprintf(
				"channel <%d>: expected data type timestamp, got float64: "+
					"validation error",
				idx.Key(),
			)))
			Expect(w.Close()).To(MatchError(validate.ErrValidation))
		})
		It("Should end the domain of the clock of a written channel before the "+
			"writer takes the clock on the pointer log", func(ctx SpecContext) {
			n, idx, data, w := open(ctx, true)
			Expect(w.EndDomain(channel.Keys{idx.Key()})).To(BeTrue())
			Expect(w.Write(stamped(idx, data))).To(BeTrue())
			MustCommit(w)
			Expect(w.Close()).To(Succeed())
			stored := MustSucceed(n.Storage.TS.Read(
				ctx,
				telem.TimeRangeMax,
				cesium.ChannelKey(idx.Key()),
			))
			Expect(DataOf(stored.Get(cesium.ChannelKey(idx.Key())))).
				To(Equal(telem.NewSeriesSecondsTSV(10, 11).Data))
		})
		DescribeTable("Should refuse the index of a virtual channel of the writer on "+
			"the pointer log",
			func(
				ctx SpecContext,
				call func(w *writer.Writer, idx, data channel.Channel) (bool, error),
			) {
				n, channels, writers := openServices(ctx)
				idx := channel.Channel{
					Name:        UniqueChannelName(),
					DataType:    telem.TimestampT,
					IsIndex:     true,
					Leaseholder: node.KeyFree,
					Virtual:     true,
				}
				Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
					return channels.NewWriter(tx).Create(ctx, &idx)
				})).To(Succeed())
				data := channel.Channel{
					Name:        UniqueChannelName(),
					DataType:    telem.Int64T,
					Leaseholder: node.KeyFree,
					Virtual:     true,
					LocalIndex:  idx.LocalKey,
				}
				Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
					return channels.NewWriter(tx).Create(ctx, &data)
				})).To(Succeed())
				w := MustSucceed(writers.Open(ctx, writer.Config{
					ControlSubject: testSubject,
					Keys:           channel.Keys{data.Key()},
					Clocks:         channel.Keys{idx.Key()},
					Start:          10 * telem.SecondTS,
					Sync:           new(true),
				}))
				Expect(call(w, idx, data)).Error().To(MatchError(fmt.Sprintf(
					"channel <%d>: not opened by the writer: validation error",
					idx.Key(),
				)))
				Expect(w.Close()).To(MatchError(validate.ErrValidation))
			},
			Entry("in a write", func(w *writer.Writer, idx, data channel.Channel) (
				bool,
				error,
			) {
				return w.Write(stamped(idx, data))
			}),
			Entry("in an end of its domain", func(
				w *writer.Writer,
				idx, _ channel.Channel,
			) (bool, error) {
				return w.EndDomain(channel.Keys{idx.Key()})
			}),
		)
		DescribeTable(
			"Should stop a writer at the clock of a written channel that its "+
				"config does not name on the pointer log",
			func(
				ctx SpecContext,
				call func(w *writer.Writer, idx, data channel.Channel) (bool, error),
			) {
				_, idx, data, w := open(ctx, false)
				Expect(call(w, idx, data)).Error().To(SatisfyAll(
					MatchError(access.ErrDenied),
					MatchError(fmt.Sprintf(
						"channel <%d>: writer may not write the index: %s",
						idx.Key(),
						access.ErrDenied,
					)),
				))
				Expect(w.Close()).To(MatchError(access.ErrDenied))
			},
			Entry("in a write", func(w *writer.Writer, idx, data channel.Channel) (
				bool,
				error,
			) {
				return w.Write(stamped(idx, data))
			}),
			Entry("in an end of its domain", func(
				w *writer.Writer,
				idx, _ channel.Channel,
			) (bool, error) {
				return w.EndDomain(channel.Keys{idx.Key()})
			}),
		)
	})

	Describe("End Domain", func() {
		frameAt := func(keys channel.Keys, seconds ...telem.TimeStamp) frame.Frame {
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
		openWriter := func(ctx SpecContext, keys channel.Keys) *writer.Writer {
			GinkgoHelper()
			return MustSucceed(writerSvc.Open(ctx, writer.Config{
				ControlSubject: testSubject,
				Keys:           keys,
				Start:          10 * telem.SecondTS,
				Sync:           new(true),
			}))
		}
		It("Should free the time between two domains", func(ctx SpecContext) {
			idx, data := createIndexed(ctx, telem.Int64T)
			keys := channel.Keys{idx.Key(), data.Key()}
			w := openWriter(ctx, keys)
			Expect(w.Write(frameAt(keys, 10, 11))).To(BeTrue())
			MustCommit(w)
			Expect(w.EndDomain(channel.Keys{idx.Key()})).To(BeTrue())
			Expect(w.Write(frameAt(keys, 20, 21))).To(BeTrue())
			MustCommit(w)
			fill := MustSucceed(writerSvc.Open(ctx, writer.Config{
				ControlSubject: testSubject,
				Keys:           keys,
				Start:          12 * telem.SecondTS,
				Mode:           writer.ModePersistOnly,
				Sync:           new(true),
			}))
			Expect(fill.Write(frameAt(keys, 12, 13))).To(BeTrue())
			MustCommit(fill)
			Expect(fill.Close()).To(Succeed())
			Expect(w.Close()).To(Succeed())
		})
		It("Should report an index it does not control", func(ctx SpecContext) {
			idx, data := createIndexed(ctx, telem.Int64T)
			keys := channel.Keys{idx.Key(), data.Key()}
			holder := openWriter(ctx, keys)
			other := openWriter(ctx, keys)
			Expect(holder.Write(frameAt(keys, 10, 11))).To(BeTrue())
			MustCommit(holder)
			Expect(other.EndDomain(channel.Keys{idx.Key()})).To(BeFalse())
			Expect(other.Close()).To(Succeed())
			Expect(holder.Close()).To(Succeed())
		})
		It("Should report a commit that fails", func(ctx SpecContext) {
			idx, data := createIndexed(ctx, telem.Int64T)
			keys := channel.Keys{idx.Key(), data.Key()}
			live := openWriter(ctx, keys)
			fill := MustSucceed(writerSvc.Open(ctx, writer.Config{
				ControlSubject:   testSubject,
				Keys:             keys,
				Start:            1 * telem.SecondTS,
				Mode:             writer.ModePersistOnly,
				EnableAutoCommit: new(false),
				Sync:             new(true),
			}))
			Expect(fill.Write(frameAt(keys, 1, 30))).To(BeTrue())
			Expect(fill.EndDomain(channel.Keys{idx.Key()})).Error().To(And(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("cannot write to time range")),
				MatchError(ContainSubstring("because writer ")),
			))
			Expect(fill.Close()).To(MatchError(validate.ErrValidation))
			Expect(live.Close()).To(Succeed())
		})
		DescribeTable(
			"Should fail for keys that are not indexes of the writer",
			func(
				ctx SpecContext,
				indexes func(data, other channel.Channel) channel.Keys,
				message func(data, other channel.Channel) string,
			) {
				idx, data := createIndexed(ctx, telem.Int64T)
				other, _ := createIndexed(ctx, telem.Int64T)
				w := openWriter(ctx, channel.Keys{idx.Key(), data.Key()})
				Expect(w.EndDomain(indexes(data, other))).Error().To(And(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(message(data, other))),
				))
				Expect(w.Close()).To(MatchError(validate.ErrValidation))
			},
			Entry(
				"a data channel",
				func(data, _ channel.Channel) channel.Keys {
					return channel.Keys{data.Key()}
				},
				func(data, _ channel.Channel) string {
					return fmt.Sprintf(
						"channel <%d>: not an index: validation error",
						data.Key(),
					)
				},
			),
			Entry(
				"a key the writer was not opened with",
				func(_, other channel.Channel) channel.Keys {
					return channel.Keys{other.Key()}
				},
				func(_, other channel.Channel) string {
					return fmt.Sprintf(
						"channel <%d>: not opened by the writer: validation error",
						other.Key(),
					)
				},
			),
			Entry(
				"no keys",
				func(_, _ channel.Channel) channel.Keys { return nil },
				func(_, _ channel.Channel) string { return "no indexes" },
			),
		)
	})

	Describe("Series Validation", func() {
		It("Should name the channel of a series with the wrong data type by its key",
			func(ctx SpecContext) {
				idxCh, dataCh := createIndexed(ctx, telem.Int64T)
				w := MustSucceed(writerSvc.Open(ctx, writer.Config{
					ControlSubject: testSubject,
					Keys:           channel.Keys{idxCh.Key(), dataCh.Key()},
					Start:          10 * telem.SecondTS,
					Sync:           new(true),
				}))
				Expect(w.Write(frame.NewMulti(
					[]channel.Key{idxCh.Key(), dataCh.Key()},
					[]telem.Series{
						telem.NewSeriesSecondsTSV(10),
						telem.NewSeriesV(1.0),
					},
				))).Error().To(MatchError(fmt.Sprintf(
					"channel <%d>: expected data type int64, got float64: "+
						"validation error",
					dataCh.Key(),
				)))
				Expect(MustBeOk(errors.AsType[distchannel.Error](w.Close())).Key).
					To(Equal(dataCh.Key()))
			},
		)

		It("Should refuse a series of the channel's data type when the writer "+
			"names another",
			func(ctx SpecContext) {
				idxCh, dataCh := createIndexed(ctx, telem.Int64T)
				w := MustSucceed(writerSvc.Open(ctx, writer.Config{
					ControlSubject: testSubject,
					Keys:           channel.Keys{idxCh.Key(), dataCh.Key()},
					Start:          10 * telem.SecondTS,
					Sync:           new(true),
					DataTypes: map[channel.Key]telem.DataType{
						dataCh.Key(): telem.Float64T,
					},
				}))
				Expect(w.Write(frame.NewMulti(
					[]channel.Key{idxCh.Key(), dataCh.Key()},
					[]telem.Series{
						telem.NewSeriesSecondsTSV(10),
						telem.NewSeriesV[int64](1),
					},
				))).Error().To(MatchError(fmt.Sprintf(
					"channel <%d>: expected data type float64, got int64: "+
						"validation error",
					dataCh.Key(),
				)))
				Expect(w.Close()).To(MatchError(validate.ErrValidation))
			},
		)

		It("Should keep the data type that it opened with after the data type of its "+
			"channel changes",
			func(ctx SpecContext) {
				idxCh, dataCh := createIndexed(ctx, telem.Float32T)
				keys := channel.Keys{idxCh.Key(), dataCh.Key()}
				open := func(start telem.TimeStamp) *writer.Writer {
					GinkgoHelper()
					return MustSucceed(writerSvc.Open(ctx, writer.Config{
						ControlSubject: testSubject,
						Keys:           keys,
						Start:          start,
						Sync:           new(true),
					}))
				}
				w := open(10 * telem.SecondTS)
				Expect(mockNode.DB.WithTx(ctx, func(tx gorp.Tx) error {
					_, err := channelSvc.NewWriter(tx).Apply(
						ctx,
						dataCh.Key(),
						channel.NewSetAction(channel.SetPayload{
							Path:  []string{"data_type"},
							Value: telem.Float64T,
						}),
					)
					return err
				})).To(Succeed())
				Expect(w.Write(frame.NewMulti(keys, []telem.Series{
					telem.NewSeriesSecondsTSV(10),
					telem.NewSeriesV[float32](1),
				}))).To(BeTrue())
				Expect(w.Close()).To(Succeed())
				w = open(20 * telem.SecondTS)
				Expect(w.Write(frame.NewMulti(keys, []telem.Series{
					telem.NewSeriesSecondsTSV(20),
					telem.NewSeriesV[float64](2),
				}))).To(BeTrue())
				Expect(w.Close()).To(Succeed())
			},
		)

		DescribeTable("Should reject series that are invalid for their channel",
			func(ctx SpecContext, dataType telem.DataType, series telem.Series) {
				idxCh, dataCh := createIndexed(ctx, dataType)
				w := MustSucceed(writerSvc.Open(ctx, writer.Config{
					ControlSubject: testSubject,
					Keys:           channel.Keys{idxCh.Key(), dataCh.Key()},
					Start:          10 * telem.SecondTS,
					Sync:           new(true),
				}))
				Expect(w.Write(frame.NewMulti(
					[]channel.Key{idxCh.Key(), dataCh.Key()},
					[]telem.Series{telem.NewSeriesSecondsTSV(10), series},
				))).Error().To(MatchError(validate.ErrValidation))
				Expect(w.Close()).To(MatchError(validate.ErrValidation))
			},
			Entry(
				"misaligned density",
				telem.Int64T,
				telem.Series{DataType: telem.Int64T, Data: make([]byte, 7)},
			),
			Entry("wrong data type", telem.Int64T, telem.NewSeriesV(1.0)),
			Entry(
				"invalid JSON",
				telem.JSONT,
				telem.Series{
					DataType: telem.JSONT,
					Data:     telem.MarshalVariableSample([]byte(`{not json}`)),
				},
			),
			Entry(
				"invalid UTF-8",
				telem.StringT,
				telem.Series{
					DataType: telem.StringT,
					Data:     telem.MarshalVariableSample([]byte{0xFF, 0xFE}),
				},
			),
			Entry(
				"malformed variable-length prefix",
				telem.StringT,
				malformedVariableSeries(),
			),
		)

		It("Should refuse a video sample with no valid header", func(ctx SpecContext) {
			ch := channel.Channel{
				Name:     UniqueChannelName(),
				DataType: telem.VideoT,
				Virtual:  true,
			}
			Create(ctx, mockNode.DB, channelSvc, &ch)
			w := MustSucceed(writerSvc.Open(ctx, writer.Config{
				ControlSubject: testSubject,
				Keys:           channel.Keys{ch.Key()},
				Start:          10 * telem.SecondTS,
				Sync:           new(true),
			}))
			video := func(sample ...byte) frame.Frame {
				return frame.NewUnary(ch.Key(), telem.Series{
					DataType: telem.VideoT,
					Data:     telem.MarshalVariableSample(sample),
				})
			}
			Expect(w.Write(video(1, 1, 0, 0, 0, 1, 0x67))).Error().ToNot(HaveOccurred())
			Expect(w.Write(video(1, 9, 0))).Error().To(MatchError(fmt.Sprintf(
				"channel <%d>: a video sample has unknown codec 9: validation error",
				ch.Key(),
			)))
			Expect(w.Close()).To(MatchError(validate.ErrValidation))
		})

		It(
			"Should treat int64 and timestamp series as equivalent",
			func(ctx SpecContext) {
				idxCh, dataCh := createIndexed(ctx, telem.Int64T)
				w := MustOpen(writerSvc.Open(ctx, writer.Config{
					ControlSubject: testSubject,
					Keys:           channel.Keys{idxCh.Key(), dataCh.Key()},
					Start:          10 * telem.SecondTS,
					Sync:           new(true),
				}))
				Expect(w.Write(frame.NewMulti(
					[]channel.Key{idxCh.Key(), dataCh.Key()},
					[]telem.Series{
						telem.NewSeriesV(
							int64(10*telem.SecondTS),
							int64(11*telem.SecondTS),
						),
						telem.NewSeriesSecondsTSV(1, 2),
					},
				))).To(BeTrue())
			},
		)
	})

	It("Should set the clock of each written series to its channel's index", func(
		ctx SpecContext,
	) {
		idxCh, dataCh := createIndexed(ctx, telem.Float32T)
		virtualCh := createVirtual(ctx)
		keys := channel.Keys{idxCh.Key(), dataCh.Key(), virtualCh.Key()}
		out := openStreamer(ctx, keys)
		var res framer.StreamerResponse
		w := MustOpen(writerSvc.Open(ctx, writer.Config{
			ControlSubject: testSubject,
			Keys:           keys,
			Start:          10 * telem.SecondTS,
		}))
		Expect(w.Write(frame.NewMulti(keys, []telem.Series{
			telem.NewSeriesSecondsTSV(10, 11),
			telem.NewSeriesV[float32](1, 2),
			telem.NewSeriesV[int64](3, 4),
		}))).To(BeTrue())
		// The session relays the stored channels and the leased virtual channel in one
		// frame.
		Eventually(out.Outlet()).Should(Receive(&res))
		written := res.Frame
		Expect(written.Count()).To(Equal(len(keys)))
		clock := uint32(idxCh.Key())
		Expect(written.Get(idxCh.Key()).Series[0].Clock).To(Equal(clock))
		Expect(written.Get(dataCh.Key()).Series[0].Clock).To(Equal(clock))
		Expect(written.Get(virtualCh.Key()).Series[0].Clock).To(BeZero())
	})

	It("Should replace a clock that a written series brings with its channel's index",
		func(ctx SpecContext) {
			idxCh, dataCh := createIndexed(ctx, telem.Float32T)
			keys := channel.Keys{idxCh.Key(), dataCh.Key()}
			out := openStreamer(ctx, keys)
			var res framer.StreamerResponse
			w := MustOpen(writerSvc.Open(ctx, writer.Config{
				ControlSubject: testSubject,
				Keys:           keys,
				Start:          10 * telem.SecondTS,
			}))
			stamps := telem.NewSeriesSecondsTSV(10, 11)
			stamps.Clock = 999
			values := telem.NewSeriesV[float32](1, 2)
			values.Clock = 999
			Expect(w.Write(frame.NewMulti(keys, []telem.Series{stamps, values}))).
				To(BeTrue())
			Eventually(out.Outlet()).Should(Receive(&res))
			clock := uint32(idxCh.Key())
			Expect(res.Frame.Get(idxCh.Key()).Series[0].Clock).To(Equal(clock))
			Expect(res.Frame.Get(dataCh.Key()).Series[0].Clock).To(Equal(clock))
		},
	)

	Describe("Free Channel Writes", func() {
		It(
			"Should stamp alignments on free writes and stream them through the relay",
			func(ctx SpecContext) {
				idxCh := channel.Channel{
					Name:        UniqueChannelName(),
					IsIndex:     true,
					DataType:    telem.TimestampT,
					Leaseholder: node.KeyFree,
					Virtual:     true,
				}
				Expect(mockNode.DB.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Create(ctx, &idxCh)
				})).To(Succeed())
				dataCh := channel.Channel{
					Name:        UniqueChannelName(),
					DataType:    telem.Float32T,
					Leaseholder: node.KeyFree,
					Virtual:     true,
					LocalIndex:  idxCh.LocalKey,
				}
				Expect(mockNode.DB.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Create(ctx, &dataCh)
				})).To(Succeed())
				keys := channel.Keys{idxCh.Key(), dataCh.Key()}

				out := openStreamer(ctx, keys)
				var res framer.StreamerResponse

				w := MustOpen(writerSvc.Open(ctx, writer.Config{
					ControlSubject: testSubject,
					Keys:           keys,
					Start:          10 * telem.SecondTS,
					Sync:           new(true),
				}))
				data := telem.NewSeriesV[float32](1, 2)
				idx := telem.NewSeriesSecondsTSV(10, 11)
				Expect(
					w.Write(frame.NewMulti(keys, []telem.Series{idx, data})),
				).To(BeTrue())
				Eventually(out.Outlet()).Should(Receive(&res))
				writtenData := res.Frame.Get(dataCh.Key()).Series[0]
				Expect(writtenData).To(MatchSeriesData(data))
				writtenIdx := res.Frame.Get(idxCh.Key()).Series[0]
				Expect(writtenIdx).To(MatchSeriesData(idx))
				firstAlignment := writtenData.Alignment
				groupDomain := firstAlignment.DomainIndex()
				Expect(groupDomain).To(BeNumerically(
					">=",
					MustSucceed(
						telem.NewAlignmentCounter(telem.LeadingDomain).Next(),
					).DomainIndex(),
				))
				Expect(firstAlignment.SampleIndex()).To(BeEquivalentTo(0))
				Expect(writtenIdx.Alignment).To(Equal(firstAlignment))

				data = telem.NewSeriesV[float32](3, 4)
				idx = telem.NewSeriesSecondsTSV(12, 13)
				Expect(
					w.Write(frame.NewMulti(keys, []telem.Series{idx, data})),
				).To(BeTrue())
				Eventually(out.Outlet()).Should(Receive(&res))
				writtenData = res.Frame.Get(dataCh.Key()).Series[0]
				Expect(writtenData).To(MatchSeriesData(data))
				writtenIdx = res.Frame.Get(idxCh.Key()).Series[0]
				Expect(writtenIdx).To(MatchSeriesData(idx))
				Expect(writtenData.Alignment.DomainIndex()).To(Equal(groupDomain))
				Expect(writtenData.Alignment.SampleIndex()).To(BeEquivalentTo(2))
				Expect(writtenData.Alignment).To(BeNumerically(">", firstAlignment))
				Expect(writtenIdx.Alignment).To(Equal(writtenData.Alignment))
			},
		)
	})

	Describe("Calculation Sessions", func() {
		// open creates a stored index and a free output with no index, and opens a
		// calculation session on the output.
		open := func(
			ctx SpecContext,
		) (channel.Channel, channel.Channel, *writer.Writer) {
			GinkgoHelper()
			idxCh, _ := createIndexed(ctx, telem.Float32T)
			outCh := channel.Channel{
				Name:        UniqueChannelName(),
				DataType:    telem.Float32T,
				Leaseholder: node.KeyFree,
				Virtual:     true,
			}
			Expect(mockNode.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).Create(ctx, &outCh)
			})).To(Succeed())
			w := MustSucceed(writerSvc.Open(ctx, writer.Config{
				ControlSubject: testSubject,
				Keys:           channel.Keys{outCh.Key()},
				Start:          10 * telem.SecondTS,
				Aligned:        new(true),
				Sync:           new(true),
			}))
			return idxCh, outCh, w
		}
		// clockedBy returns s with the clock key and the alignment at.
		clockedBy := func(
			s telem.Series,
			key channel.Key,
			at telem.Alignment,
		) telem.Series {
			s.Clock, s.Alignment = uint32(key), at
			return s
		}

		It("Should relay the clock, the alignment, and the time of each output, and "+
			"store no time under the clock", func(ctx SpecContext) {
			idxCh, outCh, w := open(ctx)
			out := openStreamer(ctx, channel.Keys{outCh.Key(), idxCh.Key()})
			at := telem.NewAlignment(7, 3)
			stamps := telem.NewSeriesSecondsTSV(10, 11)
			values := telem.NewSeriesV[float32](1, 2)
			Expect(w.Write(frame.NewMulti(
				[]channel.Key{outCh.Key(), idxCh.Key()},
				[]telem.Series{
					clockedBy(values, idxCh.Key(), at),
					clockedBy(stamps, idxCh.Key(), at),
				},
			))).To(BeTrue())
			var res framer.StreamerResponse
			Eventually(out.Outlet()).Should(Receive(&res))
			for k, want := range map[channel.Key]telem.Series{
				outCh.Key(): values,
				idxCh.Key(): stamps,
			} {
				got := res.Frame.Get(k).Series[0]
				Expect(got).To(MatchSeriesData(want))
				Expect(got.Clock).To(Equal(uint32(idxCh.Key())))
				Expect(got.Alignment).To(Equal(at))
			}
			Expect(w.Close()).To(Succeed())
			Expect(MustSucceed(mockNode.Storage.TS.Read(
				ctx,
				telem.TimeRangeMax,
				cesium.ChannelKey(idxCh.Key()),
			)).Get(cesium.ChannelKey(idxCh.Key())).Len()).To(BeZero())
		})

		It("Should refuse a series of a key outside the writer that is not a time "+
			"series of its own clock", func(ctx SpecContext) {
			idxCh, outCh, w := open(ctx)
			other := createVirtual(ctx)
			Expect(w.Write(frame.NewMulti(
				[]channel.Key{outCh.Key(), idxCh.Key()},
				[]telem.Series{
					clockedBy(telem.NewSeriesV[float32](1), idxCh.Key(), 0),
					clockedBy(telem.NewSeriesSecondsTSV(10), other.Key(), 0),
				},
			))).Error().To(MatchError(fmt.Sprintf(
				"channel <%d>: not opened by the writer: validation error",
				idxCh.Key(),
			)))
			Expect(w.Close()).To(MatchError(validate.ErrValidation))
		})
	})
})
