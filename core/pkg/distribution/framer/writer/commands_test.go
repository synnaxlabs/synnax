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
	"strconv"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	cesiumtestutil "github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/relay"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/x/confluence"
	confluencetestutil "github.com/synnaxlabs/x/confluence/testutil"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	xtime "github.com/synnaxlabs/x/time"
)

// commander is an open stream writer of commands.
type commander struct {
	// clock is the clock that storage picked for the channels of the writer.
	clock channel.Key
	// write writes a frame, and returns the frame that the writer sends and the late
	// samples of the response.
	write func(frame.Frame) (frame.Frame, []writer.Late)
}

var _ = Describe("Old commands", func() {
	const (
		s  = telem.SecondTS
		ms = telem.MillisecondTS
	)
	var (
		db           *testDB
		valve, other channel.Key
		automation   = control.Subject{Key: "automation", Name: "automation"}
		person       = control.Subject{Key: "person", Name: "person"}
		script       = control.Subject{Key: "script", Name: "script"}
	)
	BeforeEach(func(ctx SpecContext) {
		db = mustOpenLogDBOnFS(ctx, fs.NewMem())
		valve = channel.Key(db.createStored(ctx, telem.Uint8T))
		other = channel.Key(db.createStored(ctx, telem.Uint8T))
	})
	// commands returns a frame with one command of valve at each of stamps, the time on
	// clock, whose value is its place in stamps.
	commands := func(clock channel.Key, stamps ...telem.TimeStamp) frame.Frame {
		values := make([]uint8, len(stamps))
		for i := range values {
			values[i] = uint8(i)
		}
		return frame.NewMulti(channel.Keys{clock, valve}, []telem.Series{
			telem.NewSeriesV(stamps...), telem.NewSeriesV(values...),
		})
	}
	stampsIn := func(fr frame.Frame, clock channel.Key) (stamps []telem.TimeStamp) {
		for _, series := range fr.Get(clock).Series {
			stamps = append(stamps, series.Unmarshal[telem.TimeStamp]()...)
		}
		return stamps
	}
	valuesIn := func(fr frame.Frame) (values []uint8) {
		for _, series := range fr.Get(valve).Series {
			values = append(values, series.Unmarshal[uint8]()...)
		}
		return values
	}
	// streamed returns the next frame that a writer sent to the relay.
	streamed := func(ctx SpecContext) frame.Frame {
		GinkgoHelper()
		var res relay.Response
		Eventually(ctx, db.writes.Outlet()).Should(Receive(&res))
		return res.Frame
	}
	// command writes one command of valve at each of stamps as subject, in a writer
	// that it closes, and checks that the writer sends them.
	command := func(ctx SpecContext, subject control.Subject, stamps ...telem.TimeStamp) {
		GinkgoHelper()
		w := MustSucceed(db.svc.Open(context.WithoutCancel(ctx), writer.Config{
			ControlSubject: subject,
			Keys:           channel.Keys{valve},
			Start:          stamps[0],
		}))
		clock := w.Clocks[valve]
		Expect(w.Write(commands(clock, stamps...))).To(BeTrue())
		Expect(w.Close()).To(Succeed())
		Expect(stampsIn(streamed(ctx), clock)).To(Equal(stamps))
	}
	// openWith opens a writer with cfg that skips late samples.
	openWith := func(ctx SpecContext, cfg writer.Config) commander {
		GinkgoHelper()
		cfg.Authorities = []control.Authority{100}
		cfg.Sync, cfg.SkipsLate = new(true), new(true)
		w, clocks := MustSucceed2(db.svc.NewTimedStream(ctx, cfg))
		sCtx, cancel := signal.Isolated()
		in, out := confluencetestutil.Attach(w, 1)
		w.Flow(sCtx, confluence.CloseOutputInletsOnExit())
		DeferCleanup(func() {
			in.Close()
			Expect(sCtx.Wait()).To(Succeed())
			cancel()
		})
		write := func(fr frame.Frame) (frame.Frame, []writer.Late) {
			GinkgoHelper()
			in.Inlet() <- writer.Request{Command: writer.CommandWrite, Frame: fr}
			sent := streamed(ctx)
			var res writer.Response
			Eventually(ctx, out.Outlet()).Should(Receive(&res))
			Expect(res.Err).ToNot(HaveOccurred())
			return sent, res.Late
		}
		return commander{clock: clocks[valve], write: write}
	}
	// openIn opens a writer of keys in mode that skips late samples as subject.
	openIn := func(
		ctx SpecContext,
		mode writer.Mode,
		subject control.Subject,
		keys ...channel.Key,
	) commander {
		GinkgoHelper()
		return openWith(ctx, writer.Config{
			ControlSubject: subject,
			Keys:           keys,
			Mode:           mode,
		})
	}
	// openAs opens as openIn does, in the mode of an automation that stores.
	openAs := func(
		ctx SpecContext,
		subject control.Subject,
		keys ...channel.Key,
	) commander {
		GinkgoHelper()
		return openIn(ctx, writer.ModePersistStream, subject, keys...)
	}
	old := func(
		c commander,
		samples int64,
		stamp, last telem.TimeStamp,
	) writer.Late {
		return writer.Late{
			Clock:   c.clock,
			Keys:    channel.Keys{valve},
			Samples: samples,
			Stamp:   stamp,
			Last:    last,
			Outcome: writer.LateOutcomeOld,
		}
	}
	stored := func(ctx SpecContext) []telem.TimeStamp {
		GinkgoHelper()
		return db.stamps(ctx, uint32(valve))
	}

	It("Should store and not send the commands of a hang with a click in it", func(
		ctx SpecContext,
	) {
		auto := openAs(ctx, automation, valve)
		sent, late := auto.write(commands(auto.clock, 10*s))
		Expect(stampsIn(sent, auto.clock)).To(Equal([]telem.TimeStamp{10 * s}))
		Expect(late).To(BeEmpty())
		command(ctx, person, 13*s)
		for _, stamp := range []telem.TimeStamp{11 * s, 12*s - 1} {
			sent, late = auto.write(commands(auto.clock, stamp))
			Expect(stampsIn(sent, auto.clock)).To(BeEmpty())
			Expect(sent.Get(valve).Len()).To(BeZero())
			Expect(late).To(Equal([]writer.Late{old(auto, 1, stamp, 13*s)}))
		}
		for _, stamp := range []telem.TimeStamp{12 * s, 14 * s} {
			sent, late = auto.write(commands(auto.clock, stamp))
			Expect(stampsIn(sent, auto.clock)).To(Equal([]telem.TimeStamp{stamp}))
			Expect(late).To(BeEmpty())
		}
		Expect(stored(ctx)).To(Equal([]telem.TimeStamp{
			10 * s, 11 * s, 12*s - 1, 12 * s, 13 * s, 14 * s,
		}))
	})

	It("Should send only the commands of a write that are not old", func(
		ctx SpecContext,
	) {
		auto := openAs(ctx, automation, valve)
		command(ctx, person, 13*s)
		sent, late := auto.write(commands(auto.clock, 10*s, 11*s, 12500*ms, 14*s))
		Expect(
			stampsIn(sent, auto.clock),
		).To(Equal([]telem.TimeStamp{12500 * ms, 14 * s}))
		Expect(valuesIn(sent)).To(Equal([]uint8{2, 3}))
		Expect(late).To(Equal([]writer.Late{old(auto, 2, 11*s, 13*s)}))
		Expect(stored(ctx)).To(Equal([]telem.TimeStamp{
			10 * s, 11 * s, 12500 * ms, 13 * s, 14 * s,
		}))
	})

	It("Should name an old command with no room as left out only", func(
		ctx SpecContext,
	) {
		auto := openAs(ctx, automation, valve)
		command(ctx, person, 10*s, 13*s)
		sent, late := auto.write(commands(auto.clock, 10*s))
		Expect(stampsIn(sent, auto.clock)).To(BeEmpty())
		Expect(late).To(Equal([]writer.Late{{
			Clock:   auto.clock,
			Keys:    channel.Keys{valve},
			Samples: 1,
			Stamp:   10 * s,
			Last:    13 * s,
			Outcome: writer.LateOutcomeLeftOut,
		}}))
	})

	It("Should send a stamp for a channel with no newer command", func(
		ctx SpecContext,
	) {
		auto := openAs(ctx, automation, valve, other)
		command(ctx, person, 13*s)
		sent, late := auto.write(frame.NewMulti(
			channel.Keys{auto.clock, valve, other},
			[]telem.Series{
				telem.NewSeriesV(11*s, 14*s),
				telem.NewSeriesV[uint8](1, 2),
				telem.NewSeriesV[uint8](3, 4),
			},
		))
		Expect(stampsIn(sent, auto.clock)).To(Equal([]telem.TimeStamp{11 * s, 14 * s}))
		Expect(sent.Get(valve).Len()).To(Equal(int64(1)))
		Expect(sent.Get(other).Len()).To(Equal(int64(2)))
		Expect(late).To(Equal([]writer.Late{old(auto, 1, 11*s, 13*s)}))
		// The alignment ties the one value of valve to the second stamp.
		stamps, values := sent.Get(auto.clock).Series, sent.Get(valve).Series
		Expect(values[len(values)-1].Alignment).
			To(Equal(stamps[len(stamps)-1].AlignmentBounds().Upper - 1))
	})

	It(
		"Should send the commands of a channel that the session gains in the middle of a "+
			"write with a late sample",
		func(ctx SpecContext) {
			v, o := GenerateChannelKey(), GenerateChannelKey()
			fsys := newWriteHoldFS(strconv.Itoa(int(o)))
			DeferCleanup(fsys.free)
			db = mustOpenLogDBOnFS(ctx, fsys)
			Expect(db.CreateChannel(
				ctx,
				cesiumtestutil.Channel{Key: v, DataType: telem.Uint8T},
				cesiumtestutil.Channel{Key: o, DataType: telem.Uint8T},
			)).To(Succeed())
			valve, other = channel.Key(v), channel.Key(o)
			click := MustSucceed(db.svc.Open(ctx, writer.Config{
				ControlSubject: person,
				Keys:           channel.Keys{valve},
				Start:          5 * s,
				Mode:           writer.ModeStreamOnly,
			}))
			Expect(click.Write(commands(click.Clocks[valve], 12500*ms))).To(BeTrue())
			Expect(click.Close()).To(Succeed())
			Expect(streamed(ctx).Get(valve).Len()).To(Equal(int64(1)))
			holder := MustSucceed(db.svc.Open(ctx, writer.Config{
				ControlSubject: script,
				Keys:           channel.Keys{valve},
				Start:          5 * s,
				Authorities:    []control.Authority{200},
			}))
			auto := openAs(ctx, automation, valve, other)
			all := func(stamps ...telem.TimeStamp) frame.Frame {
				return commands(auto.clock, stamps...).
					Append(other, telem.NewSeries(make([]uint8, len(stamps))))
			}
			auto.write(all(10 * s))
			fsys.armed.Store(true)
			var (
				sent frame.Frame
				late []writer.Late
				done = make(chan struct{})
			)
			// The writer leaves out the first sample, writes the second alone, and then
			// the last two.
			go func() {
				defer GinkgoRecover()
				defer close(done)
				sent, late = auto.write(all(10*s, 11*s, 12*s, 13*s))
			}()
			Eventually(fsys.entered).Should(BeClosed())
			// The change of authority waits for the write in progress, and the write of
			// the last two samples waits for the change.
			lowered := make(chan error, 1)
			go func() {
				lowered <- holder.SetAuthority(writer.Config{
					Keys:        channel.Keys{valve},
					Authorities: []control.Authority{1},
				})
			}()
			Eventually(waitsToLock(".(*session).exec(")).Should(BeTrue())
			fsys.free()
			Eventually(done).Should(BeClosed())
			Eventually(lowered).Should(Receive(Succeed()))
			Expect(
				stampsIn(sent, auto.clock),
			).To(Equal([]telem.TimeStamp{11 * s, 12 * s, 13 * s}))
			Expect(valuesIn(sent)).To(Equal([]uint8{2, 3}))
			Expect(late).To(HaveLen(1))
			Expect(late[0].Outcome).To(Equal(writer.LateOutcomeLeftOut))
			Expect(holder.Close()).To(Succeed())
		},
	)

	It("Should not send an old command of a writer that only streams", func(
		ctx SpecContext,
	) {
		auto := openIn(ctx, writer.ModeStreamOnly, automation, valve)
		command(ctx, person, 13*s)
		sent, late := auto.write(commands(auto.clock, 11*s))
		Expect(stampsIn(sent, auto.clock)).To(BeEmpty())
		Expect(sent.Get(valve).Len()).To(BeZero())
		Expect(late).To(Equal([]writer.Late{old(auto, 1, 11*s, 13*s)}))
		sent, late = auto.write(commands(auto.clock, 14*s))
		Expect(stampsIn(sent, auto.clock)).To(Equal([]telem.TimeStamp{14 * s}))
		Expect(late).To(BeEmpty())
		Expect(stored(ctx)).To(Equal([]telem.TimeStamp{13 * s}))
	})

	It("Should send an old command to a virtual channel", func(ctx SpecContext) {
		ch := cesiumtestutil.Channel{
			Key: GenerateChannelKey(), DataType: telem.Uint8T, Virtual: true,
		}
		Expect(db.CreateChannel(ctx, ch)).To(Succeed())
		virtual := channel.Key(ch.Key)
		keys := channel.Keys{valve, virtual}
		both := func(clock channel.Key, stamp telem.TimeStamp) frame.Frame {
			return commands(clock, stamp).Append(virtual, telem.NewSeriesV[uint8](1))
		}
		w := MustSucceed(db.svc.Open(context.WithoutCancel(ctx), writer.Config{
			ControlSubject: person, Keys: keys, Start: 13 * s,
		}))
		Expect(w.Write(both(w.Clocks[valve], 13*s))).To(BeTrue())
		Expect(w.Close()).To(Succeed())
		Expect(streamed(ctx).Get(virtual).Len()).To(Equal(int64(1)))
		auto := openAs(ctx, automation, keys...)
		sent, late := auto.write(both(auto.clock, 11*s))
		Expect(sent.Get(virtual).Len()).To(Equal(int64(1)))
		Expect(sent.Get(valve).Len()).To(BeZero())
		Expect(late).To(Equal([]writer.Late{old(auto, 1, 11*s, 13*s)}))
	})

	It("Should not count a command that lacks control", func(ctx SpecContext) {
		auto := openAs(ctx, automation, valve)
		sent, late := auto.write(commands(auto.clock, 10*s))
		Expect(stampsIn(sent, auto.clock)).To(Equal([]telem.TimeStamp{10 * s}))
		Expect(late).To(BeEmpty())
		w := MustSucceed(db.svc.Open(context.WithoutCancel(ctx), writer.Config{
			ControlSubject: person,
			Keys:           channel.Keys{valve},
			Authorities:    []control.Authority{50},
		}))
		Expect(w.Write(commands(w.Clocks[valve], 13*s))).To(BeTrue())
		Expect(w.Close()).To(Succeed())
		Expect(streamed(ctx).Get(valve).Len()).To(BeZero())
		sent, late = auto.write(commands(auto.clock, 11*s))
		Expect(stampsIn(sent, auto.clock)).To(Equal([]telem.TimeStamp{11 * s}))
		Expect(late).To(BeEmpty())
	})

	It("Should not count a command of a writer that only persists", func(
		ctx SpecContext,
	) {
		w := MustSucceed(db.svc.Open(context.WithoutCancel(ctx), writer.Config{
			ControlSubject: person,
			Keys:           channel.Keys{valve},
			Start:          13 * s,
			Mode:           writer.ModePersistOnly,
		}))
		Expect(w.Write(commands(w.Clocks[valve], 13*s))).To(BeTrue())
		Expect(w.Close()).To(Succeed())
		auto := openAs(ctx, automation, valve)
		sent, late := auto.write(commands(auto.clock, 11*s))
		Expect(stampsIn(sent, auto.clock)).To(Equal([]telem.TimeStamp{11 * s}))
		Expect(late).To(BeEmpty())
	})

	It("Should send a command that is older than the last one of its subject", func(
		ctx SpecContext,
	) {
		command(ctx, automation, 13*s)
		auto := openAs(ctx, automation, valve)
		sent, late := auto.write(commands(auto.clock, 11*s))
		Expect(stampsIn(sent, auto.clock)).To(Equal([]telem.TimeStamp{11 * s}))
		Expect(late).To(BeEmpty())
	})

	It("Should judge the newest subject by the newest command of the others", func(
		ctx SpecContext,
	) {
		command(ctx, person, 10*s)
		command(ctx, automation, 12*s)
		command(ctx, script, 11*s)
		auto := openAs(ctx, automation, valve)
		sent, late := auto.write(commands(auto.clock, 10*s-1))
		Expect(stampsIn(sent, auto.clock)).To(BeEmpty())
		Expect(late).To(Equal([]writer.Late{old(auto, 1, 10*s-1, 11*s)}))
		sent, late = auto.write(commands(auto.clock, 10*s+1))
		Expect(stampsIn(sent, auto.clock)).To(Equal([]telem.TimeStamp{10*s + 1}))
		Expect(late).To(BeEmpty())
	})

	It("Should judge the subject that took over by the command before its own", func(
		ctx SpecContext,
	) {
		command(ctx, person, 13*s)
		command(ctx, automation, 14*s)
		auto := openAs(ctx, automation, valve)
		sent, late := auto.write(commands(auto.clock, 11*s))
		Expect(stampsIn(sent, auto.clock)).To(BeEmpty())
		Expect(late).To(Equal([]writer.Late{old(auto, 1, 11*s, 13*s)}))
	})

	It(
		"Should send the new command of a writer that takes its time from a channel that "+
			"was written in several sessions",
		func(ctx SpecContext) {
			// Cesium cuts the one frame of commands at each session of the source.
			for _, stamp := range []telem.TimeStamp{10 * s, 12500 * ms} {
				w := MustSucceed(db.svc.Open(context.WithoutCancel(ctx), writer.Config{
					ControlSubject: script,
					Keys:           channel.Keys{other},
					Start:          stamp,
				}))
				clock := w.Clocks[other]
				Expect(w.Write(frame.NewMulti(
					channel.Keys{clock, other},
					[]telem.Series{telem.NewSeriesV(stamp), telem.NewSeriesV[uint8](1)},
				))).To(BeTrue())
				Expect(w.Close()).To(Succeed())
				Expect(stampsIn(streamed(ctx), clock)).
					To(Equal([]telem.TimeStamp{stamp}))
			}
			command(ctx, person, 13*s)
			w := MustSucceed(db.svc.Open(context.WithoutCancel(ctx), writer.Config{
				ControlSubject: automation,
				Keys:           channel.Keys{valve},
				TimeOf:         other,
				Start:          10 * s,
				SkipsLate:      new(true),
			}))
			Expect(w.Write(frame.NewUnary(valve, telem.NewSeriesV[uint8](1, 2)))).
				To(BeTrue())
			sent := streamed(ctx)
			Expect(w.Close()).To(Succeed())
			Expect(valuesIn(sent)).To(Equal([]uint8{2}))
		},
	)

	Describe("Of a writer ahead of the channel that gives its time", func() {
		var (
			auto   commander
			source *writer.Writer
		)
		// stamp writes one sample of the source at each of stamps.
		stamp := func(ctx SpecContext, stamps ...telem.TimeStamp) {
			GinkgoHelper()
			Expect(source.Write(frame.NewMulti(
				channel.Keys{source.Clocks[other], other},
				[]telem.Series{
					telem.NewSeriesV(stamps...),
					telem.NewSeries(make([]uint8, len(stamps))),
				},
			))).To(BeTrue())
			streamed(ctx)
		}
		send := func(values ...uint8) (frame.Frame, []writer.Late) {
			GinkgoHelper()
			return auto.write(frame.NewUnary(valve, telem.NewSeries(values)))
		}
		// open opens source and auto. The first command of auto is old, and its second
		// one has no stamp yet.
		open := func(ctx SpecContext) {
			GinkgoHelper()
			click := MustSucceed(db.svc.Open(context.WithoutCancel(ctx), writer.Config{
				ControlSubject: person,
				Keys:           channel.Keys{valve},
				Start:          13 * s,
				Mode:           writer.ModeStreamOnly,
			}))
			Expect(click.Write(commands(click.Clocks[valve], 13*s))).To(BeTrue())
			// An open writer would keep control of the valve.
			Expect(click.Close()).To(Succeed())
			Expect(valuesIn(streamed(ctx))).To(Equal([]uint8{0}))
			source = MustOpen(db.svc.Open(context.WithoutCancel(ctx), writer.Config{
				ControlSubject: script,
				Keys:           channel.Keys{other},
				Start:          10 * s,
				Sync:           new(true),
			}))
			stamp(ctx, 10*s)
			auto = openWith(ctx, writer.Config{
				ControlSubject: automation,
				Keys:           channel.Keys{valve},
				TimeOf:         other,
				Start:          10 * s,
			})
			sent, late := send(1, 2)
			Expect(valuesIn(sent)).To(Equal([]uint8{2}))
			Expect(late).To(Equal([]writer.Late{old(auto, 1, 10*s, 13*s)}))
		}

		It("Should send a new command with the old stamps of the ones before it", func(
			ctx SpecContext,
		) {
			open(ctx)
			stamp(ctx, 11*s, 14*s)
			sent, late := send(3)
			Expect(valuesIn(sent)).To(Equal([]uint8{3}))
			Expect(stampsIn(sent, auto.clock)).
				To(Equal([]telem.TimeStamp{11 * s, 14 * s}))
			Expect(late).To(BeEmpty())
			Expect(stored(ctx)).To(Equal([]telem.TimeStamp{10 * s, 11 * s, 14 * s}))
		})

		It("Should send a command that has no stamp yet", func(ctx SpecContext) {
			open(ctx)
			stamp(ctx, 11*s)
			sent, late := send(3)
			Expect(valuesIn(sent)).To(Equal([]uint8{3}))
			Expect(stampsIn(sent, auto.clock)).To(Equal([]telem.TimeStamp{11 * s}))
			Expect(late).To(BeEmpty())
			// The close of auto refuses a sample with no stamp.
			stamp(ctx, 14*s)
		})

		It("Should leave out an old command and no stamp of the ones before it", func(
			ctx SpecContext,
		) {
			open(ctx)
			stamp(ctx, 11*s, 11500*ms)
			sent, late := send(3)
			Expect(valuesIn(sent)).To(BeEmpty())
			Expect(stampsIn(sent, auto.clock)).To(Equal([]telem.TimeStamp{11 * s}))
			Expect(late).To(Equal([]writer.Late{old(auto, 1, 11500*ms, 13*s)}))
		})
	})

	It("Should count a command from the future at its arrival", func(ctx SpecContext) {
		command(ctx, person, telem.Now().Add(telem.Hour))
		auto := openAs(ctx, automation, valve)
		stamp := telem.Now()
		sent, late := auto.write(commands(auto.clock, stamp))
		Expect(stampsIn(sent, auto.clock)).To(Equal([]telem.TimeStamp{stamp}))
		Expect(late).To(BeEmpty())
	})

	It("Should send each command after a restart until another subject commands", func(
		ctx SpecContext,
	) {
		command(ctx, person, 13*s)
		db.svc = MustSucceed(writer.NewService(writer.ServiceConfig{
			TS:           db.DB,
			Writes:       db.writes,
			RelayStopped: make(chan struct{}),
			Clock:        xtime.Real,
		}))
		db.svc.SetChannelResolver(db)
		auto := openAs(ctx, automation, valve)
		sent, late := auto.write(commands(auto.clock, 10*s))
		Expect(stampsIn(sent, auto.clock)).To(Equal([]telem.TimeStamp{10 * s}))
		Expect(late).To(BeEmpty())
		command(ctx, person, 14*s)
		sent, late = auto.write(commands(auto.clock, 11*s))
		Expect(stampsIn(sent, auto.clock)).To(BeEmpty())
		Expect(late).To(Equal([]writer.Late{old(auto, 1, 11*s, 14*s)}))
	})

	It("Should send an old command of a writer without the option", func(
		ctx SpecContext,
	) {
		command(ctx, person, 13*s)
		command(ctx, automation, 11*s)
	})

	It("Should count a command that names a clock with no stamps in its frame", func(
		ctx SpecContext,
	) {
		w := MustSucceed(db.svc.Open(context.WithoutCancel(ctx), writer.Config{
			ControlSubject: person,
			Keys:           channel.Keys{valve},
			TimeGroups:     []channel.Keys{{valve}},
			Start:          13 * s,
		}))
		click := telem.NewSeriesV[uint8](1)
		click.Clock = uint32(other)
		Expect(w.Write(frame.NewMulti(
			channel.Keys{w.Clocks[valve], valve},
			[]telem.Series{telem.NewSeriesV(13 * s), click},
		))).To(BeTrue())
		Expect(streamed(ctx).Get(valve).Series[0].Clock).To(Equal(uint32(other)))
		Expect(w.Close()).To(Succeed())
		auto := openAs(ctx, automation, valve)
		sent, late := auto.write(commands(auto.clock, 11*s))
		Expect(stampsIn(sent, auto.clock)).To(BeEmpty())
		Expect(late).To(Equal([]writer.Late{old(auto, 1, 11*s, 13*s)}))
	})

	It(
		"Should leave out only the late sample of a channel that moved to a clock of its own",
		func(ctx SpecContext) {
			auto := openAs(ctx, automation, valve, other)
			// The valve pauses at each frame of the other channel, and moves at its
			// 64th pause.
			for i := range 65 {
				stamp := 10*s + telem.TimeStamp(2*i)
				auto.write(commands(auto.clock, stamp))
				auto.write(frame.NewMulti(
					channel.Keys{auto.clock, other},
					[]telem.Series{
						telem.NewSeriesV(stamp + 1),
						telem.NewSeriesV[uint8](1),
					},
				))
			}
			sent, late := auto.write(commands(auto.clock, 10*s, 12*s, 13*s))
			Expect(valuesIn(sent)).To(Equal([]uint8{1, 2}))
			Expect(late).To(Equal([]writer.Late{{
				Clock:   auto.clock,
				Keys:    channel.Keys{valve},
				Samples: 1,
				Stamp:   10 * s,
				Last:    10*s + 128,
				Outcome: writer.LateOutcomeLeftOut,
			}}))
			Expect(stored(ctx)).To(ContainElements(12*s, 13*s))
		},
	)

	It("Should count a command of a channel that moved to a clock of its own", func(
		ctx SpecContext,
	) {
		w := MustSucceed(db.svc.Open(context.WithoutCancel(ctx), writer.Config{
			ControlSubject: person,
			Keys:           channel.Keys{valve, other},
			Start:          10 * s,
			Authorities:    []control.Authority{200},
		}))
		clock := w.Clocks[valve]
		send := func(key channel.Key, stamp telem.TimeStamp) frame.Frame {
			GinkgoHelper()
			Expect(w.Write(frame.NewMulti(
				channel.Keys{clock, key},
				[]telem.Series{telem.NewSeriesV(stamp), telem.NewSeriesV[uint8](1)},
			))).To(BeTrue())
			return streamed(ctx)
		}
		authority := func(a control.Authority) {
			GinkgoHelper()
			Expect(w.SetAuthority(writer.Config{
				Keys:        channel.Keys{valve, other},
				Authorities: []control.Authority{a},
			})).To(Succeed())
		}
		for i := range 65 {
			send(valve, 10*s+telem.TimeStamp(2*i))
			send(other, 10*s+telem.TimeStamp(2*i+1))
		}
		auto := openAs(ctx, automation, valve)
		authority(50)
		sent, late := auto.write(commands(auto.clock, 10500*ms))
		Expect(stampsIn(sent, auto.clock)).To(Equal([]telem.TimeStamp{10500 * ms}))
		Expect(late).To(BeEmpty())
		authority(200)
		click := send(valve, 13*s)
		Expect(click.Get(valve).Series[0].Clock).ToNot(Equal(uint32(clock)))
		Expect(w.Close()).To(Succeed())
		sent, late = auto.write(commands(auto.clock, 11*s))
		Expect(stampsIn(sent, auto.clock)).To(BeEmpty())
		Expect(late).To(Equal([]writer.Late{old(auto, 1, 11*s, 13*s)}))
	})
})
