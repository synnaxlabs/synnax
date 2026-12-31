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
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/gorp"
	distchannel "github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/node"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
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
	createStored := func(ctx SpecContext, dataType telem.DataType) channel.Channel {
		GinkgoHelper()
		ch := channel.Channel{Handle: UniqueChannelName(), DataType: dataType}
		Create(ctx, mockNode.DB, channelSvc, &ch)
		return ch
	}

	// timed returns the clock that storage picked for key in w, then key.
	timed := func(w *writer.Writer, key channel.Key) channel.Keys {
		GinkgoHelper()
		clock := w.Clocks()[key]
		Expect(clock).ToNot(BeZero())
		return channel.Keys{clock, key}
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
			Handle:   UniqueChannelName(),
			DataType: telem.Int64T,
			Virtual:  true,
		}
		Create(ctx, mockNode.DB, channelSvc, &ch)
		return ch
	}

	It("Should return no end from a commit that fails", func(ctx SpecContext) {
		// Commits walk a map of clocks, so most commit before the one that fails.
		var (
			keys   = make(channel.Keys, 8)
			groups = make([]channel.Keys, len(keys))
			series = make([]telem.Series, 0, 2*len(keys))
		)
		for i := range keys {
			keys[i] = createStored(ctx, telem.Int64T).Key()
			groups[i] = channel.Keys{keys[i]}
			series = append(
				series,
				telem.NewSeriesSecondsTSV(1, 30),
				telem.NewSeriesV[int64](1, 30),
			)
		}
		live := MustSucceed(writerSvc.Open(ctx, writer.Config{
			ControlSubject: control.Subject{Name: "Live"},
			Keys:           keys[:1],
			Start:          10 * telem.SecondTS,
			Sync:           new(true),
		}))
		fill := MustSucceed(writerSvc.Open(ctx, writer.Config{
			ControlSubject:   testSubject,
			Keys:             keys,
			TimeGroups:       groups,
			Start:            1 * telem.SecondTS,
			Mode:             writer.ModePersistOnly,
			EnableAutoCommit: new(false),
			Sync:             new(true),
		}))
		written := make(channel.Keys, 0, 2*len(keys))
		for _, key := range keys {
			written = append(written, timed(fill, key)...)
		}
		Expect(fill.Write(frame.NewMulti(written, series))).To(BeTrue())
		Expect(fill.Commit()).Error().To(And(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("cannot write to time range")),
			MatchError(MatchRegexp("because writer \\[Live\\]<.+> holds it")),
		))
		Expect(fill.Close()).To(MatchError(validate.ErrValidation))
		Expect(live.Close()).To(Succeed())
	})

	It("Should go on after late samples when it is not sync", func(ctx SpecContext) {
		key := createStored(ctx, telem.Int64T).Key()
		w := MustSucceed(writerSvc.Open(ctx, writer.Config{
			ControlSubject: testSubject,
			Keys:           channel.Keys{key},
			Start:          10 * telem.SecondTS,
			SkipsLate:      new(true),
		}))
		keys := timed(w, key)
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

	Describe("The key of the control subject", func() {
		task := &control.Reference{Type: "task", Key: uuid.New().String()}
		// open opens a writer that names source, and returns its subject key.
		open := func(
			ctx SpecContext,
			key channel.Key,
			mode writer.Mode,
			source *control.Reference,
		) (string, error) {
			GinkgoHelper()
			s, opened, err := writerSvc.NewTimedStream(ctx, writer.Config{
				ControlSubject: control.Subject{
					Key:    "picked by the caller",
					Name:   "rig",
					Source: source,
				},
				Keys:  channel.Keys{key},
				Start: 10 * telem.SecondTS,
				Mode:  mode,
			})
			if err != nil {
				return "", err
			}
			sCtx, cancel := signal.Isolated()
			in, _ := confluencetestutil.Attach(s, 1)
			s.Flow(sCtx, confluence.CloseOutputInletsOnExit())
			DeferCleanup(func() {
				defer cancel()
				in.Close()
				Expect(sCtx.Wait()).To(Succeed())
			})
			return opened.SubjectKey, nil
		}

		DescribeTable("Should be new for each writer",
			func(ctx SpecContext, mode writer.Mode, source *control.Reference) {
				a := createStored(ctx, telem.Int64T).Key()
				b := createStored(ctx, telem.Int64T).Key()
				first := MustSucceed(open(ctx, a, mode, source))
				second := MustSucceed(open(ctx, b, mode, source))
				MustSucceed(uuid.Parse(first))
				MustSucceed(uuid.Parse(second))
				Expect(first).ToNot(Equal(second))
				Expect(first).ToNot(Equal(task.Key))
			},
			Entry("with no source", writer.ModePersistStream, nil),
			Entry(
				"of a schematic",
				writer.ModePersistStream,
				&control.Reference{Type: "schematic", Key: uuid.New().String()},
			),
			Entry("of a task that only persists", writer.ModePersistOnly, task),
		)

		It("Should be the key of the task that opens the writer", func(
			ctx SpecContext,
		) {
			a := createStored(ctx, telem.Int64T).Key()
			b := createStored(ctx, telem.Int64T).Key()
			Expect(open(ctx, a, writer.ModePersistStream, task)).To(Equal(task.Key))
			Expect(open(ctx, b, writer.ModeStreamOnly, task)).To(Equal(task.Key))
		})

		It("Should refuse a second writer of a task on a channel", func(
			ctx SpecContext,
		) {
			key := createStored(ctx, telem.Int64T).Key()
			MustSucceed(open(ctx, key, writer.ModePersistStream, task))
			Expect(open(ctx, key, writer.ModePersistStream, task)).Error().
				To(MatchError(control.ErrSubjectTaken))
		})

		It("Should name a writer that only persists, not the live writer of its task, "+
			"when it holds the time of a write", func(ctx SpecContext) {
			key := createStored(ctx, telem.Int64T).Key()
			cfg := writer.Config{
				ControlSubject: control.Subject{Name: "fill", Source: task},
				Keys:           channel.Keys{key},
				Start:          10 * telem.SecondTS,
				Mode:           writer.ModePersistOnly,
				Sync:           new(true),
			}
			fill := MustSucceed(writerSvc.Open(ctx, cfg))
			cfg.ControlSubject.Name = "live"
			cfg.Mode = writer.ModePersistStream
			live := MustSucceed(writerSvc.Open(ctx, cfg))
			Expect(live.Write(frame.NewMulti(timed(live, key), []telem.Series{
				telem.NewSeriesSecondsTSV(10),
				telem.NewSeriesV[int64](10),
			}))).Error().To(SatisfyAll(
				MatchError(MatchRegexp(`because writer \[fill\]<.+> holds it`)),
				Not(MatchError(ContainSubstring(task.Key))),
			))
			Expect(fill.Close()).To(Succeed())
			Expect(live.Close()).To(MatchError(validate.ErrValidation))
		})

		It("Should let two writers of a schematic open on a channel", func(
			ctx SpecContext,
		) {
			key := createStored(ctx, telem.Int64T).Key()
			sheet := &control.Reference{Type: "schematic", Key: uuid.New().String()}
			MustSucceed(open(ctx, key, writer.ModePersistStream, sheet))
			MustSucceed(open(ctx, key, writer.ModePersistStream, sheet))
		})
	})

	DescribeTable("Should return ErrClosed when a canceled context ends the pipeline",
		func(ctx SpecContext, exec func(*writer.Writer, frame.Frame)) {
			key := createStored(ctx, telem.Float64T).Key()
			cfg := writer.Config{
				ControlSubject:    testSubject,
				Keys:              channel.Keys{key},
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
			exec(w, frame.NewMulti(timed(w, key), []telem.Series{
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
			key := createStored(ctx, telem.Int64T).Key()
			keys := channel.Keys{key}
			w := MustSucceed(writerSvc.Open(ctx, writer.Config{
				ControlSubject:   control.Subject{Name: "low"},
				Keys:             keys,
				Start:            10 * telem.SecondTS,
				Authorities:      []control.Authority{1},
				EnableAutoCommit: new(false),
				Sync:             new(true),
			}))
			Expect(w.Write(frame.NewMulti(timed(w, key), []telem.Series{
				telem.NewSeriesSecondsTSV(10),
				telem.NewSeriesV[int64](1),
			}))).To(BeTrue())
			holder := MustSucceed(writerSvc.Open(ctx, writer.Config{
				ControlSubject: control.Subject{Name: "high"},
				Keys:           keys,
				Start:          10 * telem.SecondTS,
				Authorities:    []control.Authority{control.AuthorityAbsolute},
				Sync:           new(true),
			}))
			end, authorized := MustSucceed2(w.Commit())
			Expect(authorized).To(BeFalse())
			Expect(end).To(BeZero())
			Expect(holder.Close()).To(Succeed())
			Expect(w.Write(frame.NewMulti(timed(w, key), []telem.Series{
				telem.NewSeriesSecondsTSV(11),
				telem.NewSeriesV[int64](2),
			}))).To(BeTrue())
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
		DescribeTable(
			"Should reject a request with a command that it does not take",
			func(
				ctx SpecContext, command writer.Command,
			) {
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
				inlet.Inlet() <- writer.Request{Command: command}
				Eventually(outlet.Outlet()).Should(BeClosed())
				Expect(sCtx.Wait()).To(MatchError(validate.ErrValidation))
			},
			Entry("an open of an open writer", writer.CommandOpen),
			Entry("an unknown command", writer.CommandEndDomain+1),
		)
	})

	Describe("The clock of a written channel", func() {
		// open opens a node, a data channel on it, and a writer of the channel. It
		// also returns the clock that storage picked for the channel.
		open := func(ctx SpecContext) (
			testutil.Node,
			channel.Key,
			channel.Key,
			*writer.Writer,
		) {
			GinkgoHelper()
			n, channels, writers := openServices(ctx)
			data := channel.Channel{Handle: UniqueChannelName(), DataType: telem.Int64T}
			Create(ctx, n.DB, channels, &data)
			w := MustSucceed(writers.Open(ctx, writer.Config{
				ControlSubject:   testSubject,
				Keys:             channel.Keys{data.Key()},
				Start:            10 * telem.SecondTS,
				EnableAutoCommit: new(false),
				Sync:             new(true),
			}))
			return n, w.Clocks()[data.Key()], data.Key(), w
		}
		stamped := func(clock, data channel.Key) frame.Frame {
			return frame.NewMulti(
				[]channel.Key{clock, data},
				[]telem.Series{
					telem.NewSeriesSecondsTSV(10, 11),
					telem.NewSeriesV[int64](1, 2),
				},
			)
		}
		It("Should store a channel on the clock that storage picked",
			func(ctx SpecContext) {
				n, channels, writers := openServices(ctx)
				free := channel.Channel{
					Handle:   UniqueChannelName(),
					DataType: telem.Int64T,
				}
				Create(ctx, n.DB, channels, &free)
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
			"channel", func(ctx SpecContext) {
			n, channels, writers := openServices(ctx)
			free := channel.Channel{
				Handle:   UniqueChannelName(),
				DataType: telem.Int64T,
			}
			Create(ctx, n.DB, channels, &free)
			s, opened := MustSucceed2(writers.NewTimedStream(ctx, writer.Config{
				ControlSubject: testSubject,
				Keys:           channel.Keys{free.Key()},
				Start:          10 * telem.SecondTS,
			}))
			Expect(opened.Clocks).To(Equal(writer.PickedClocks{
				free.Key(): channel.Key(freeClock),
			}))
			sCtx, cancel := signal.Isolated()
			defer cancel()
			in, _ := confluencetestutil.Attach(s, 1)
			s.Flow(sCtx, confluence.CloseOutputInletsOnExit())
			in.Close()
			Expect(sCtx.Wait()).To(Succeed())
		})
		DescribeTable("Should end the domain of the clock that storage picked for a "+
			"channel, so that late data lands", func(ctx SpecContext, autoCommit bool) {
			n, channels, writers := openServices(ctx)
			free := channel.Channel{
				Handle:   UniqueChannelName(),
				DataType: telem.Int64T,
			}
			Create(ctx, n.DB, channels, &free)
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
				ControlSubject:   testSubject,
				Keys:             channel.Keys{free.Key()},
				Start:            10 * telem.SecondTS,
				EnableAutoCommit: &autoCommit,
				Sync:             new(true),
			}))
			clock := channel.Key(freeClock)
			write(w, clock, 10)
			Expect(w.EndDomain(channel.Keys{clock})).To(BeTrue())
			write(w, clock, 20)
			fill := MustSucceed(writers.Open(ctx, writer.Config{
				ControlSubject: control.Subject{Name: "late"},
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
		},
			Entry("in a session that commits by itself", true),
			Entry("in a session that commits on request", false),
		)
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
		It("Should refuse a series of the clock of the wrong data type", func(
			ctx SpecContext,
		) {
			_, clock, data, w := open(ctx)
			Expect(w.Write(frame.NewMulti(
				[]channel.Key{clock, data},
				[]telem.Series{telem.NewSeriesV(10.0), telem.NewSeriesV[int64](1)},
			))).Error().To(MatchError(fmt.Sprintf(
				"channel <%d>: expected data type timestamp, got float64: "+
					"validation error",
				clock,
			)))
			Expect(w.Close()).To(MatchError(validate.ErrValidation))
		})
		It("Should end the domain of the clock before the first write", func(
			ctx SpecContext,
		) {
			n, clock, data, w := open(ctx)
			Expect(w.EndDomain(channel.Keys{clock})).To(BeTrue())
			Expect(w.Write(stamped(clock, data))).To(BeTrue())
			MustCommit(w)
			Expect(w.Close()).To(Succeed())
			stored := MustSucceed(n.Storage.TS.Read(
				ctx,
				telem.TimeRangeMax,
				cesium.ChannelKey(data),
			)).Get(cesium.ChannelKey(data))
			Expect(DataOf(stored)).To(Equal(telem.NewSeriesV[int64](1, 2).Data))
		})
		It("Should refuse the end of the domain of a channel that is no clock", func(
			ctx SpecContext,
		) {
			_, _, data, w := open(ctx)
			Expect(w.EndDomain(channel.Keys{data})).Error().To(MatchError(fmt.Sprintf(
				"channel <%d>: not a clock of the writer: validation error",
				data,
			)))
			Expect(w.Close()).To(MatchError(validate.ErrValidation))
		})
		DescribeTable(
			"Should refuse the index that a channel of the writer had in v0.62",
			func(
				ctx SpecContext,
				virtual bool,
				call func(w *writer.Writer, idx, data channel.Key) (bool, error),
			) {
				n, channels, writers := openServices(ctx)
				idx := channel.Channel{
					Handle:   UniqueChannelName(),
					DataType: telem.TimestampT,
					Virtual:  virtual,
				}
				data := channel.Channel{
					Handle:   UniqueChannelName(),
					DataType: telem.Int64T,
					Virtual:  virtual,
				}
				if virtual {
					idx.RawKey, data.RawKey = channel.FreeKey, channel.FreeKey
				}
				Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
					if err := channels.NewWriter(tx).Create(ctx, &idx); err != nil {
						return err
					}
					return channels.NewWriter(tx).Create(ctx, &data)
				})).To(Succeed())
				w := MustSucceed(writers.Open(ctx, writer.Config{
					ControlSubject: testSubject,
					Keys:           channel.Keys{data.Key()},
					Start:          10 * telem.SecondTS,
					Sync:           new(true),
				}))
				Expect(
					call(w, idx.Key(), data.Key()),
				).Error().
					To(MatchError(fmt.Sprintf(
						"channel <%d>: not opened by the writer: validation error",
						idx.Key(),
					)))
				Expect(w.Close()).To(MatchError(validate.ErrValidation))
			},
			Entry(
				"in a write of a stored channel",
				false,
				func(w *writer.Writer, idx, data channel.Key) (bool, error) {
					return w.Write(stamped(idx, data))
				},
			),
			Entry(
				"in an end of its domain beside a stored channel",
				false,
				func(w *writer.Writer, idx, _ channel.Key) (bool, error) {
					return w.EndDomain(channel.Keys{idx})
				},
			),
			Entry(
				"in a write of a virtual channel",
				true,
				func(w *writer.Writer, idx, data channel.Key) (bool, error) {
					return w.Write(stamped(idx, data))
				},
			),
			Entry(
				"in an end of its domain beside a virtual channel",
				true,
				func(w *writer.Writer, idx, _ channel.Key) (bool, error) {
					return w.EndDomain(channel.Keys{idx})
				},
			),
		)
	})

	Describe("End Domain", func() {
		frameAt := func(
			w *writer.Writer,
			key channel.Key,
			seconds ...telem.TimeStamp,
		) frame.Frame {
			GinkgoHelper()
			stamps := make([]telem.TimeStamp, len(seconds))
			values := make([]int64, len(seconds))
			for i, s := range seconds {
				stamps[i] = s * telem.SecondTS
				values[i] = int64(s)
			}
			return frame.NewMulti(timed(w, key), []telem.Series{
				telem.NewSeries(stamps),
				telem.NewSeries(values),
			})
		}
		openWriter := func(ctx SpecContext, key channel.Key) *writer.Writer {
			GinkgoHelper()
			return MustSucceed(writerSvc.Open(ctx, writer.Config{
				ControlSubject: testSubject,
				Keys:           channel.Keys{key},
				Start:          10 * telem.SecondTS,
				Sync:           new(true),
			}))
		}
		It("Should free the time between two domains", func(ctx SpecContext) {
			key := createStored(ctx, telem.Int64T).Key()
			w := openWriter(ctx, key)
			Expect(w.Write(frameAt(w, key, 10, 11))).To(BeTrue())
			MustCommit(w)
			Expect(w.EndDomain(timed(w, key)[:1])).To(BeTrue())
			Expect(w.Write(frameAt(w, key, 20, 21))).To(BeTrue())
			MustCommit(w)
			fill := MustSucceed(writerSvc.Open(ctx, writer.Config{
				ControlSubject: testSubject,
				Keys:           channel.Keys{key},
				Start:          12 * telem.SecondTS,
				Mode:           writer.ModePersistOnly,
				Sync:           new(true),
			}))
			Expect(fill.Write(frameAt(fill, key, 12, 13))).To(BeTrue())
			MustCommit(fill)
			Expect(fill.Close()).To(Succeed())
			Expect(w.Close()).To(Succeed())
		})
		It(
			"Should report a clock whose channel it does not control",
			func(ctx SpecContext) {
				key := createStored(ctx, telem.Int64T).Key()
				holder := openWriter(ctx, key)
				other := openWriter(ctx, key)
				Expect(holder.Write(frameAt(holder, key, 10, 11))).To(BeTrue())
				MustCommit(holder)
				Expect(other.EndDomain(timed(other, key)[:1])).To(BeFalse())
				Expect(other.Close()).To(Succeed())
				Expect(holder.Close()).To(Succeed())
			},
		)
		It("Should report a commit that fails", func(ctx SpecContext) {
			key := createStored(ctx, telem.Int64T).Key()
			live := openWriter(ctx, key)
			fill := MustSucceed(writerSvc.Open(ctx, writer.Config{
				ControlSubject:   testSubject,
				Keys:             channel.Keys{key},
				Start:            1 * telem.SecondTS,
				Mode:             writer.ModePersistOnly,
				EnableAutoCommit: new(false),
				Sync:             new(true),
			}))
			Expect(fill.Write(frameAt(fill, key, 1, 30))).To(BeTrue())
			Expect(fill.EndDomain(timed(fill, key)[:1])).Error().To(And(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("cannot write to time range")),
				MatchError(ContainSubstring("because writer ")),
			))
			Expect(fill.Close()).To(MatchError(validate.ErrValidation))
			Expect(live.Close()).To(Succeed())
		})
		DescribeTable(
			"Should fail for keys that are not clocks of the writer",
			func(
				ctx SpecContext,
				clocks func(data, other channel.Channel) channel.Keys,
				message func(data, other channel.Channel) string,
			) {
				data := createStored(ctx, telem.Int64T)
				other := createStored(ctx, telem.Int64T)
				w := openWriter(ctx, data.Key())
				Expect(w.EndDomain(clocks(data, other))).Error().To(And(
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
						"channel <%d>: not a clock of the writer: validation error",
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
				func(_, _ channel.Channel) string { return "no clocks" },
			),
		)
	})

	Describe("Series Validation", func() {
		It("Should name the channel of a series with the wrong data type by its key",
			func(ctx SpecContext) {
				dataCh := createStored(ctx, telem.Int64T)
				w := MustSucceed(writerSvc.Open(ctx, writer.Config{
					ControlSubject: testSubject,
					Keys:           channel.Keys{dataCh.Key()},
					Start:          10 * telem.SecondTS,
					Sync:           new(true),
				}))
				Expect(w.Write(frame.NewMulti(
					timed(w, dataCh.Key()),
					[]telem.Series{
						telem.NewSeriesSecondsTSV(10),
						telem.NewSeriesV(1.0),
					},
				))).Error().To(MatchError(fmt.Sprintf(
					"channel <%d>: expected data type int64, got float64: "+
						"validation error",
					dataCh.Key(),
				)))
				Expect(MustBeOK(errors.AsType[distchannel.Error](w.Close())).Key).
					To(Equal(dataCh.Key()))
			},
		)

		It("Should refuse a series of the channel's data type when the writer "+
			"names another",
			func(ctx SpecContext) {
				dataCh := createStored(ctx, telem.Int64T)
				w := MustSucceed(writerSvc.Open(ctx, writer.Config{
					ControlSubject: testSubject,
					Keys:           channel.Keys{dataCh.Key()},
					Start:          10 * telem.SecondTS,
					Sync:           new(true),
					DataTypes: map[channel.Key]telem.DataType{
						dataCh.Key(): telem.Float64T,
					},
				}))
				Expect(w.Write(frame.NewMulti(
					timed(w, dataCh.Key()),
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

		Describe("Named data types of virtual channels", func() {
			open := func(
				ctx SpecContext,
				ch channel.Channel,
				dt telem.DataType,
			) (*writer.Writer, error) {
				return writerSvc.Open(ctx, writer.Config{
					ControlSubject: testSubject,
					Keys:           channel.Keys{ch.Key()},
					Start:          10 * telem.SecondTS,
					Sync:           new(true),
					DataTypes:      map[channel.Key]telem.DataType{ch.Key(): dt},
				})
			}
			declare := func(ctx SpecContext, dt telem.DataType) channel.Channel {
				GinkgoHelper()
				ch := channel.Channel{
					Handle:     UniqueChannelName(),
					DataType: dt,
					Virtual:  true,
				}
				Expect(mockNode.DB.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Declare(ctx, &ch)
				})).To(Succeed())
				return ch
			}

			It("Should refuse another data type for a built-in channel", func(
				ctx SpecContext,
			) {
				ch := declare(ctx, telem.JSONT)
				Expect(open(ctx, ch, telem.Float64T)).Error().To(And(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring("data_types: ")),
					MatchError(ContainSubstring(
						"built-in channel %q holds json, not float64",
						ch.Handle,
					)),
				))
			})

			DescribeTable("Should say what is wrong with a name for a built-in channel",
				func(ctx SpecContext, dt telem.DataType, message string) {
					ch := declare(ctx, telem.JSONT)
					Expect(open(ctx, ch, dt)).Error().To(And(
						MatchError(validate.ErrValidation),
						MatchError(ContainSubstring(message)),
					))
				},
				Entry("empty", telem.DataType(""), "has an empty data type"),
				Entry(
					"unknown",
					telem.DataType("float"),
					`has an unknown data type "float"`,
				),
			)

			It("Should open with the data type of a built-in channel", func(
				ctx SpecContext,
			) {
				w := MustSucceed(
					open(ctx, declare(ctx, telem.Float64T), telem.Float64T),
				)
				Expect(w.Close()).To(Succeed())
			})

			It("Should open with another data type for any other channel", func(
				ctx SpecContext,
			) {
				ch := createVirtual(ctx)
				w := MustSucceed(open(ctx, ch, telem.Float64T))
				Expect(w.Write(frame.NewUnary(ch.Key(), telem.NewSeriesV(1.5)))).
					To(BeTrue())
				Expect(w.Close()).To(Succeed())
			})
		})

		It("Should keep the data type that it opened with after the data type of its "+
			"channel changes",
			func(ctx SpecContext) {
				dataCh := createStored(ctx, telem.Float32T)
				open := func(start telem.TimeStamp) *writer.Writer {
					GinkgoHelper()
					return MustSucceed(writerSvc.Open(ctx, writer.Config{
						ControlSubject: testSubject,
						Keys:           channel.Keys{dataCh.Key()},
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
				Expect(w.Write(frame.NewMulti(timed(w, dataCh.Key()), []telem.Series{
					telem.NewSeriesSecondsTSV(10),
					telem.NewSeriesV[float32](1),
				}))).To(BeTrue())
				Expect(w.Close()).To(Succeed())
				w = open(20 * telem.SecondTS)
				Expect(w.Write(frame.NewMulti(timed(w, dataCh.Key()), []telem.Series{
					telem.NewSeriesSecondsTSV(20),
					telem.NewSeriesV[float64](2),
				}))).To(BeTrue())
				Expect(w.Close()).To(Succeed())
			},
		)

		DescribeTable("Should reject series that are invalid for their channel",
			func(ctx SpecContext, dataType telem.DataType, series telem.Series) {
				dataCh := createStored(ctx, dataType)
				w := MustSucceed(writerSvc.Open(ctx, writer.Config{
					ControlSubject: testSubject,
					Keys:           channel.Keys{dataCh.Key()},
					Start:          10 * telem.SecondTS,
					Sync:           new(true),
				}))
				Expect(w.Write(frame.NewMulti(
					timed(w, dataCh.Key()),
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
				Handle:   UniqueChannelName(),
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
				dataCh := createStored(ctx, telem.Int64T)
				w := MustOpen(writerSvc.Open(ctx, writer.Config{
					ControlSubject: testSubject,
					Keys:           channel.Keys{dataCh.Key()},
					Start:          10 * telem.SecondTS,
					Sync:           new(true),
				}))
				Expect(w.Write(frame.NewMulti(
					timed(w, dataCh.Key()),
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

	It("Should set the clock of each written series to the clock of its channel", func(
		ctx SpecContext,
	) {
		dataCh := createStored(ctx, telem.Float32T)
		virtualCh := createVirtual(ctx)
		keys := channel.Keys{dataCh.Key(), virtualCh.Key()}
		out := openStreamer(ctx, keys)
		var res framer.StreamerResponse
		w := MustOpen(writerSvc.Open(ctx, writer.Config{
			ControlSubject: testSubject,
			Keys:           keys,
			Start:          10 * telem.SecondTS,
		}))
		written := append(timed(w, dataCh.Key()), virtualCh.Key())
		Expect(w.Write(frame.NewMulti(written, []telem.Series{
			telem.NewSeriesSecondsTSV(10, 11),
			telem.NewSeriesV[float32](1, 2),
			telem.NewSeriesV[int64](3, 4),
		}))).To(BeTrue())
		// The session relays the stored channels and the leased virtual channel in one
		// frame.
		Eventually(out.Outlet()).Should(Receive(&res))
		// The time leaves the relay as the time of its clock, beside no key of its own.
		clock := uint32(written[0])
		Expect(res.Frame.Get(dataCh.Key()).Series[0].Clock).To(Equal(clock))
		Expect(res.Frame.Get(virtualCh.Key()).Series[0].Clock).To(BeZero())
	})

	It("Should replace the clock that a written series brings",
		func(ctx SpecContext) {
			dataCh := createStored(ctx, telem.Float32T)
			out := openStreamer(ctx, channel.Keys{dataCh.Key()})
			var res framer.StreamerResponse
			w := MustOpen(writerSvc.Open(ctx, writer.Config{
				ControlSubject: testSubject,
				Keys:           channel.Keys{dataCh.Key()},
				Start:          10 * telem.SecondTS,
			}))
			stamps := telem.NewSeriesSecondsTSV(10, 11)
			stamps.Clock = 999
			values := telem.NewSeriesV[float32](1, 2)
			values.Clock = 999
			keys := timed(w, dataCh.Key())
			Expect(w.Write(frame.NewMulti(keys, []telem.Series{stamps, values}))).
				To(BeTrue())
			Eventually(out.Outlet()).Should(Receive(&res))
			clock := uint32(keys[0])
			Expect(res.Frame.Get(dataCh.Key()).Series[0].Clock).To(Equal(clock))
		},
	)

	Describe("Free Channel Writes", func() {
		It(
			"Should stamp alignments on free writes and stream them through the relay",
			func(ctx SpecContext) {
				dataCh := channel.Channel{
					Handle:   UniqueChannelName(),
					DataType: telem.Float32T,
					RawKey:   channel.FreeKey,
					Virtual:  true,
				}
				Create(ctx, mockNode.DB, channelSvc, &dataCh)
				keys := channel.Keys{dataCh.Key()}

				out := openStreamer(ctx, keys)
				var res framer.StreamerResponse

				w := MustOpen(writerSvc.Open(ctx, writer.Config{
					ControlSubject: testSubject,
					Keys:           keys,
					Start:          10 * telem.SecondTS,
					Sync:           new(true),
				}))
				data := telem.NewSeriesV[float32](1, 2)
				Expect(w.Write(frame.NewUnary(keys[0], data))).To(BeTrue())
				Eventually(out.Outlet()).Should(Receive(&res))
				writtenData := res.Frame.Get(dataCh.Key()).Series[0]
				Expect(writtenData).To(MatchSeriesData(data))
				firstAlignment := writtenData.Alignment
				groupDomain := firstAlignment.DomainIndex()
				Expect(groupDomain).To(BeNumerically(
					">=",
					MustSucceed(
						telem.NewAlignmentCounter(telem.LeadingDomain).Next(),
					).DomainIndex(),
				))
				Expect(firstAlignment.SampleIndex()).To(BeEquivalentTo(0))

				data = telem.NewSeriesV[float32](3, 4)
				Expect(w.Write(frame.NewUnary(keys[0], data))).To(BeTrue())
				Eventually(out.Outlet()).Should(Receive(&res))
				writtenData = res.Frame.Get(dataCh.Key()).Series[0]
				Expect(writtenData).To(MatchSeriesData(data))
				Expect(writtenData.Alignment.DomainIndex()).To(Equal(groupDomain))
				Expect(writtenData.Alignment.SampleIndex()).To(BeEquivalentTo(2))
				Expect(writtenData.Alignment).To(BeNumerically(">", firstAlignment))
			},
		)
	})

	Describe("Calculation Sessions", func() {
		// open creates a stored timestamp channel and a free output, and opens a
		// calculation session on the output.
		open := func(
			ctx SpecContext,
		) (channel.Channel, channel.Channel, *writer.Writer) {
			GinkgoHelper()
			idxCh := createStored(ctx, telem.TimestampT)
			outCh := channel.Channel{
				Handle:   UniqueChannelName(),
				DataType: telem.Float32T,
				RawKey:   channel.FreeKey,
				Virtual:  true,
			}
			Create(ctx, mockNode.DB, channelSvc, &outCh)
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
