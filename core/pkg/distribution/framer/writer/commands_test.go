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
	"github.com/synnaxlabs/cesium"
	cesiumtestutil "github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/relay"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/x/confluence"
	confluencetestutil "github.com/synnaxlabs/x/confluence/testutil"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	xtime "github.com/synnaxlabs/x/time"
)

var _ = Describe("Commands", func() {
	const (
		s  = telem.SecondTS
		ms = telem.MillisecondTS
	)
	var (
		db    *testDB
		clock *setClock
		// known are the channels that openIn gives as the commands of its writer.
		known channel.Keys
		// index times valve and other.
		index, valve, other channel.Key
		automation          = control.Subject{Key: "automation", Name: "automation"}
		person              = control.Subject{Key: "person", Name: "person"}
		script              = control.Subject{Key: "script", Name: "script"}
	)
	BeforeEach(func(ctx SpecContext) {
		clock, known = newSetClock(100*s), nil
		db = mustOpenClockDB(ctx, clock)
		i, v := db.createIndexed(ctx, telem.Uint8T)
		o := GenerateChannelKey()
		Expect(db.CreateChannel(ctx, cesiumtestutil.Channel{
			Key: o, Index: i, DataType: telem.Uint8T,
		})).To(Succeed())
		index, valve, other = channel.Key(i), channel.Key(v), channel.Key(o)
	})
	// commands returns a frame with one command of valve at each of stamps, whose value
	// is its place in stamps.
	commands := func(stamps ...telem.TimeStamp) frame.Frame {
		values := make([]uint8, len(stamps))
		for i := range values {
			values[i] = uint8(i)
		}
		return frame.NewMulti(channel.Keys{index, valve}, []telem.Series{
			telem.NewSeriesV(stamps...), telem.NewSeriesV(values...),
		})
	}
	stampsIn := func(fr frame.Frame) (stamps []telem.TimeStamp) {
		for _, series := range fr.Get(index).Series {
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
			Keys:           channel.Keys{index, valve},
			Start:          stamps[0],
		}))
		Expect(w.Write(commands(stamps...))).To(BeTrue())
		Expect(w.Close()).To(Succeed())
		Expect(stampsIn(streamed(ctx))).To(Equal(stamps))
	}
	// openIn opens a writer of keys in mode that skips late samples as subject. The
	// returned function writes a frame, and returns the frame that the writer sends and
	// the late samples of the response.
	openIn := func(
		ctx SpecContext,
		mode writer.Mode,
		subject control.Subject,
		keys ...channel.Key,
	) func(frame.Frame) (frame.Frame, []writer.Late) {
		GinkgoHelper()
		w := MustSucceed(db.svc.NewStream(ctx, writer.Config{
			ControlSubject: subject,
			Keys:           keys,
			Mode:           mode,
			Authorities:    []control.Authority{100},
			Sync:           new(true),
			SkipsLate:      new(true),
			Commands:       known,
		}))
		sCtx, cancel := signal.Isolated()
		in, out := confluencetestutil.Attach(w, 1)
		w.Flow(sCtx, confluence.CloseOutputInletsOnExit())
		DeferCleanup(func() {
			in.Close()
			Expect(sCtx.Wait()).To(Succeed())
			cancel()
		})
		return func(fr frame.Frame) (frame.Frame, []writer.Late) {
			GinkgoHelper()
			in.Inlet() <- writer.Request{Command: writer.CommandWrite, Frame: fr}
			sent := streamed(ctx)
			var res writer.Response
			Eventually(ctx, out.Outlet()).Should(Receive(&res))
			Expect(res.Err).ToNot(HaveOccurred())
			return sent, res.Late
		}
	}
	// openAs opens as openIn does, in the mode of an automation that stores.
	openAs := func(
		ctx SpecContext,
		subject control.Subject,
		keys ...channel.Key,
	) func(frame.Frame) (frame.Frame, []writer.Late) {
		GinkgoHelper()
		return openIn(ctx, writer.ModePersistStream, subject, keys...)
	}
	old := func(samples int64, stamp, last telem.TimeStamp) writer.Late {
		return writer.Late{
			Clock:   index,
			Keys:    channel.Keys{valve},
			Samples: samples,
			Stamp:   stamp,
			Last:    last,
			Outcome: writer.LateOutcomeOld,
		}
	}
	stored := func(ctx SpecContext) (stamps []telem.TimeStamp) {
		GinkgoHelper()
		key := cesium.ChannelKey(index)
		fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, key))
		for _, series := range fr.Get(key).Series {
			stamps = append(stamps, series.Unmarshal[telem.TimeStamp]()...)
		}
		return stamps
	}

	It("Should store and not send the commands of a hang with a click in it", func(
		ctx SpecContext,
	) {
		write := openAs(ctx, automation, index, valve)
		sent, late := write(commands(10 * s))
		Expect(stampsIn(sent)).To(Equal([]telem.TimeStamp{10 * s}))
		Expect(late).To(BeEmpty())
		command(ctx, person, 13*s)
		for _, stamp := range []telem.TimeStamp{11 * s, 12*s - 1} {
			sent, late = write(commands(stamp))
			Expect(stampsIn(sent)).To(BeEmpty())
			Expect(sent.Get(valve).Len()).To(BeZero())
			Expect(late).To(Equal([]writer.Late{old(1, stamp, 13*s)}))
		}
		for _, stamp := range []telem.TimeStamp{12 * s, 14 * s} {
			sent, late = write(commands(stamp))
			Expect(stampsIn(sent)).To(Equal([]telem.TimeStamp{stamp}))
			Expect(late).To(BeEmpty())
		}
		Expect(stored(ctx)).To(Equal([]telem.TimeStamp{
			10 * s, 11 * s, 12*s - 1, 12 * s, 13 * s, 14 * s,
		}))
	})

	It("Should send only the commands of a write that are not old", func(
		ctx SpecContext,
	) {
		write := openAs(ctx, automation, index, valve)
		command(ctx, person, 13*s)
		sent, late := write(commands(10*s, 11*s, 12500*ms, 14*s))
		Expect(stampsIn(sent)).To(Equal([]telem.TimeStamp{12500 * ms, 14 * s}))
		Expect(valuesIn(sent)).To(Equal([]uint8{2, 3}))
		Expect(late).To(Equal([]writer.Late{old(2, 11*s, 13*s)}))
		Expect(stored(ctx)).To(Equal([]telem.TimeStamp{
			10 * s, 11 * s, 12500 * ms, 13 * s, 14 * s,
		}))
	})

	It("Should name an old command with no room as left out only", func(
		ctx SpecContext,
	) {
		write := openAs(ctx, automation, index, valve)
		command(ctx, person, 10*s, 13*s)
		sent, late := write(commands(10 * s))
		Expect(stampsIn(sent)).To(BeEmpty())
		Expect(late).To(Equal([]writer.Late{{
			Clock:   index,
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
		write := openAs(ctx, automation, index, valve, other)
		command(ctx, person, 13*s)
		sent, late := write(frame.NewMulti(
			channel.Keys{index, valve, other},
			[]telem.Series{
				telem.NewSeriesV(11*s, 14*s),
				telem.NewSeriesV[uint8](1, 2),
				telem.NewSeriesV[uint8](3, 4),
			},
		))
		Expect(stampsIn(sent)).To(Equal([]telem.TimeStamp{11 * s, 14 * s}))
		Expect(sent.Get(valve).Len()).To(Equal(int64(1)))
		Expect(sent.Get(other).Len()).To(Equal(int64(2)))
		Expect(late).To(Equal([]writer.Late{old(1, 11*s, 13*s)}))
		// The alignment ties the one value of valve to the second stamp.
		stamps, values := sent.Get(index).Series, sent.Get(valve).Series
		Expect(values[len(values)-1].Alignment).
			To(Equal(stamps[len(stamps)-1].AlignmentBounds().Upper - 1))
	})

	It(
		"Should send the commands of a channel that the session gains in the middle of a "+
			"write with a late sample",
		func(ctx SpecContext) {
			i, v, o := GenerateChannelKey(), GenerateChannelKey(), GenerateChannelKey()
			fsys := newWriteHoldFS(strconv.Itoa(int(o)))
			DeferCleanup(fsys.free)
			db = mustOpenLogDBOnFS(ctx, fsys)
			Expect(db.CreateChannel(
				ctx,
				cesiumtestutil.Channel{
					Key:      i,
					IsIndex:  true,
					DataType: telem.TimestampT,
				},
				cesiumtestutil.Channel{Key: v, Index: i, DataType: telem.Uint8T},
				cesiumtestutil.Channel{Key: o, Index: i, DataType: telem.Uint8T},
			)).To(Succeed())
			index, valve, other = channel.Key(i), channel.Key(v), channel.Key(o)
			click := MustSucceed(db.svc.Open(ctx, writer.Config{
				ControlSubject: person,
				Keys:           channel.Keys{index, valve},
				Start:          5 * s,
				Mode:           writer.ModeStreamOnly,
			}))
			Expect(click.Write(commands(12500 * ms))).To(BeTrue())
			Expect(click.Close()).To(Succeed())
			Expect(streamed(ctx).Get(valve).Len()).To(Equal(int64(1)))
			holder := MustSucceed(db.svc.Open(ctx, writer.Config{
				ControlSubject: script,
				Keys:           channel.Keys{valve},
				Start:          5 * s,
				Authorities:    []control.Authority{200},
			}))
			write := openAs(ctx, automation, index, valve, other)
			all := func(stamps ...telem.TimeStamp) frame.Frame {
				return commands(stamps...).
					Append(other, telem.NewSeries(make([]uint8, len(stamps))))
			}
			write(all(10 * s))
			fsys.armed.Store(true)
			var (
				sent frame.Frame
				late []writer.Late
				done = make(chan struct{})
			)
			// The writer does not store the first sample, writes the second alone, and
			// then the last two.
			go func() {
				defer GinkgoRecover()
				defer close(done)
				sent, late = write(all(10*s, 11*s, 12*s, 13*s))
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
			Expect(stampsIn(sent)).
				To(Equal([]telem.TimeStamp{10 * s, 11 * s, 12 * s, 13 * s}))
			Expect(valuesIn(sent)).To(Equal([]uint8{2, 3}))
			Expect(late).To(HaveLen(1))
			Expect(late[0].Outcome).To(Equal(writer.LateOutcomeNotCommand))
			Expect(late[0].Keys).To(Equal(channel.Keys{other}))
			Expect(holder.Close()).To(Succeed())
		},
	)

	It("Should not send an old command of a writer that only streams", func(
		ctx SpecContext,
	) {
		write := openIn(ctx, writer.ModeStreamOnly, automation, index, valve)
		command(ctx, person, 13*s)
		sent, late := write(commands(11 * s))
		Expect(stampsIn(sent)).To(BeEmpty())
		Expect(sent.Get(valve).Len()).To(BeZero())
		Expect(late).To(Equal([]writer.Late{old(1, 11*s, 13*s)}))
		sent, late = write(commands(14 * s))
		Expect(stampsIn(sent)).To(Equal([]telem.TimeStamp{14 * s}))
		Expect(late).To(BeEmpty())
		Expect(stored(ctx)).To(Equal([]telem.TimeStamp{13 * s}))
	})

	DescribeTable("Should send an old command to a virtual channel",
		func(ctx SpecContext, indexed bool) {
			ch := cesiumtestutil.Channel{
				Key: GenerateChannelKey(), DataType: telem.Uint8T, Virtual: true,
			}
			if indexed {
				ch.Index = cesium.ChannelKey(index)
			}
			Expect(db.CreateChannel(ctx, ch)).To(Succeed())
			virtual := channel.Key(ch.Key)
			keys := channel.Keys{index, valve, virtual}
			both := func(stamp telem.TimeStamp) frame.Frame {
				return commands(stamp).Append(virtual, telem.NewSeriesV[uint8](1))
			}
			w := MustSucceed(db.svc.Open(context.WithoutCancel(ctx), writer.Config{
				ControlSubject: person, Keys: keys, Start: 13 * s,
			}))
			Expect(w.Write(both(13 * s))).To(BeTrue())
			Expect(w.Close()).To(Succeed())
			Expect(streamed(ctx).Get(virtual).Len()).To(Equal(int64(1)))
			sent, late := openAs(ctx, automation, keys...)(both(11 * s))
			Expect(sent.Get(virtual).Len()).To(Equal(int64(1)))
			Expect(sent.Get(valve).Len()).To(BeZero())
			Expect(late).To(Equal([]writer.Late{old(1, 11*s, 13*s)}))
		},
		Entry("with no index", false),
		Entry("whose record holds an index", true),
	)

	It("Should not count a command that lacks control", func(ctx SpecContext) {
		write := openAs(ctx, automation, index, valve)
		sent, late := write(commands(10 * s))
		Expect(stampsIn(sent)).To(Equal([]telem.TimeStamp{10 * s}))
		Expect(late).To(BeEmpty())
		w := MustSucceed(db.svc.Open(context.WithoutCancel(ctx), writer.Config{
			ControlSubject: person,
			Keys:           channel.Keys{index, valve},
			Authorities:    []control.Authority{50},
		}))
		Expect(w.Write(commands(13 * s))).To(BeTrue())
		Expect(w.Close()).To(Succeed())
		Expect(streamed(ctx).Get(valve).Len()).To(BeZero())
		sent, late = write(commands(11 * s))
		Expect(stampsIn(sent)).To(Equal([]telem.TimeStamp{11 * s}))
		Expect(late).To(BeEmpty())
	})

	It("Should not count a command of a writer that only persists", func(
		ctx SpecContext,
	) {
		w := MustSucceed(db.svc.Open(context.WithoutCancel(ctx), writer.Config{
			ControlSubject: person,
			Keys:           channel.Keys{index, valve},
			Start:          13 * s,
			Mode:           writer.ModePersistOnly,
		}))
		Expect(w.Write(commands(13 * s))).To(BeTrue())
		Expect(w.Close()).To(Succeed())
		write := openAs(ctx, automation, index, valve)
		sent, late := write(commands(11 * s))
		Expect(stampsIn(sent)).To(Equal([]telem.TimeStamp{11 * s}))
		Expect(late).To(BeEmpty())
	})

	It("Should send a command that is older than the last one of its subject", func(
		ctx SpecContext,
	) {
		command(ctx, automation, 13*s)
		write := openAs(ctx, automation, index, valve)
		sent, late := write(commands(11 * s))
		Expect(stampsIn(sent)).To(Equal([]telem.TimeStamp{11 * s}))
		Expect(late).To(BeEmpty())
	})

	It("Should judge the newest subject by the newest command of the others", func(
		ctx SpecContext,
	) {
		command(ctx, person, 10*s)
		command(ctx, automation, 12*s)
		command(ctx, script, 11*s)
		write := openAs(ctx, automation, index, valve)
		sent, late := write(commands(10*s - 1))
		Expect(stampsIn(sent)).To(BeEmpty())
		Expect(late).To(Equal([]writer.Late{old(1, 10*s-1, 11*s)}))
		sent, late = write(commands(10*s + 1))
		Expect(stampsIn(sent)).To(Equal([]telem.TimeStamp{10*s + 1}))
		Expect(late).To(BeEmpty())
	})

	It("Should count a command from the future at its arrival", func(ctx SpecContext) {
		command(ctx, person, telem.Now().Add(telem.Hour))
		write := openAs(ctx, automation, index, valve)
		stamp := telem.Now()
		sent, late := write(commands(stamp))
		Expect(stampsIn(sent)).To(Equal([]telem.TimeStamp{stamp}))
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
		write := openAs(ctx, automation, index, valve)
		sent, late := write(commands(10 * s))
		Expect(stampsIn(sent)).To(Equal([]telem.TimeStamp{10 * s}))
		Expect(late).To(BeEmpty())
		command(ctx, person, 14*s)
		sent, late = write(commands(11 * s))
		Expect(stampsIn(sent)).To(BeEmpty())
		Expect(late).To(Equal([]writer.Late{old(1, 11*s, 14*s)}))
	})

	It("Should send an old command of a writer without the option", func(
		ctx SpecContext,
	) {
		command(ctx, person, 13*s)
		command(ctx, automation, 11*s)
	})

	Describe("In the order of their record", func() {
		// last is the time of the newest stored sample of each spec that calls start.
		const last = 13 * s
		// otherAt returns a frame with one sample of other at each of stamps.
		otherAt := func(stamps ...telem.TimeStamp) frame.Frame {
			return frame.NewMulti(channel.Keys{index, other}, []telem.Series{
				telem.NewSeriesV(stamps...),
				telem.NewSeries(make([]uint8, len(stamps))),
			})
		}
		// storeOther stores and sends one sample of other at each of stamps as subject.
		storeOther := func(
			ctx SpecContext, subject control.Subject, stamps ...telem.TimeStamp,
		) {
			GinkgoHelper()
			w := MustSucceed(db.svc.Open(context.WithoutCancel(ctx), writer.Config{
				ControlSubject: subject,
				Keys:           channel.Keys{index, other},
				Start:          stamps[0],
			}))
			Expect(w.Write(otherAt(stamps...))).To(BeTrue())
			Expect(w.Close()).To(Succeed())
			Expect(stampsIn(streamed(ctx))).To(Equal(stamps))
		}
		// replayOther stores one sample of other at stamp in a writer that only
		// persists, which waits for no write of another session.
		replayOther := func(ctx SpecContext, stamp telem.TimeStamp) {
			GinkgoHelper()
			w := MustSucceed(db.svc.Open(context.WithoutCancel(ctx), writer.Config{
				ControlSubject: script,
				Keys:           channel.Keys{index, other},
				Start:          stamp,
				Mode:           writer.ModePersistOnly,
			}))
			Expect(w.Write(otherAt(stamp))).To(BeTrue())
			Expect(w.Close()).To(Succeed())
		}
		// send writes one late command of valve at stamp as subject, and returns what
		// the writer sends.
		send := func(
			ctx SpecContext, subject control.Subject, stamp telem.TimeStamp,
		) relay.Response {
			GinkgoHelper()
			w := MustSucceed(db.svc.Open(context.WithoutCancel(ctx), writer.Config{
				ControlSubject: subject,
				Keys:           channel.Keys{index, valve},
				SkipsLate:      new(true),
				Commands:       known,
			}))
			Expect(w.Write(commands(stamp))).To(BeTrue())
			Expect(w.Close()).To(Succeed())
			var res relay.Response
			Eventually(ctx, db.writes.Outlet()).Should(Receive(&res))
			return res
		}
		// one returns the late sample at stamp with outcome that last refused.
		one := func(
			outcome writer.LateOutcome,
			stamp, last telem.TimeStamp,
			keys ...channel.Key,
		) writer.Late {
			return writer.Late{
				Clock:   index,
				Keys:    keys,
				Samples: 1,
				Stamp:   stamp,
				Last:    last,
				Outcome: outcome,
			}
		}
		leftOut := func(stamp, last telem.TimeStamp, keys ...channel.Key) writer.Late {
			return one(writer.LateOutcomeLeftOut, stamp, last, keys...)
		}
		BeforeEach(func() { known = channel.Keys{valve, other} })

		DescribeTable("Should store and send a late command after the newest sample",
			func(ctx SpecContext, own telem.TimeStamp) {
				storeOther(ctx, script, 10*s)
				storeOther(ctx, script, last)
				sent, late := openAs(ctx, automation, index, valve)(commands(own))
				Expect(stampsIn(sent)).To(Equal([]telem.TimeStamp{last + 1}))
				Expect(valuesIn(sent)).To(Equal([]uint8{0}))
				Expect(late).To(BeEmpty())
				Expect(stored(ctx)).To(Equal([]telem.TimeStamp{10 * s, last, last + 1}))
			},
			Entry("5 ms late", last-5*ms),
			Entry("at the same time", last),
			Entry("1 s late, with room at its own time", last-s),
		)

		It("Should keep the time of a command with nothing stored after it", func(
			ctx SpecContext,
		) {
			storeOther(ctx, script, last)
			sent, late := openAs(ctx, automation, index, valve)(commands(last + 1))
			Expect(stampsIn(sent)).To(Equal([]telem.TimeStamp{last + 1}))
			Expect(late).To(BeEmpty())
			Expect(stored(ctx)).To(Equal([]telem.TimeStamp{last, last + 1}))
		})

		DescribeTable("Should store a command more than 1 s late near the Core's clock",
			func(ctx SpecContext, now, want telem.TimeStamp) {
				storeOther(ctx, script, last)
				clock.set(now)
				write := openAs(ctx, automation, index, valve)
				sent, late := write(commands(last - s - 1))
				Expect(stampsIn(sent)).To(Equal([]telem.TimeStamp{want}))
				Expect(late).To(BeEmpty())
				Expect(stored(ctx)).To(Equal([]telem.TimeStamp{last, want}))
			},
			Entry("1 s behind the clock", 100*s, 99*s),
			Entry("after the newest sample when that is later", last+s, last+1),
			Entry("up to 5 s ahead of the clock", last+1-5*s, last+1),
		)

		DescribeTable(
			"Should leave out a command more than 1 s behind the last one of "+
				"its own subject",
			func(ctx SpecContext, isCommand bool, own telem.TimeStamp, out bool) {
				if !isCommand {
					known = nil
				}
				clock.set(100 * s)
				write := openAs(ctx, automation, index, valve)
				sent, late := write(commands(last))
				Expect(stampsIn(sent)).To(Equal([]telem.TimeStamp{last}))
				Expect(late).To(BeEmpty())
				sent, late = write(commands(own))
				if out {
					Expect(sent.Get(valve).Len()).To(BeZero())
					Expect(late).To(Equal([]writer.Late{leftOut(own, last, valve)}))
					Expect(stored(ctx)).To(Equal([]telem.TimeStamp{last}))
				} else {
					Expect(valuesIn(sent)).To(Equal([]uint8{0}))
					Expect(late).To(BeEmpty())
					Expect(stored(ctx)).To(Equal([]telem.TimeStamp{last, last + 1}))
				}
			},
			Entry("1 s behind", true, last-s, false),
			Entry("more than 1 s behind", true, last-s-1, true),
			Entry("9.9 s behind", true, last-9900*ms, true),
			Entry("more than 1 s behind, of a channel that is not known as a command",
				false, last-s-1, true),
		)

		It("Should only send a command that would go more than 5 s ahead of the clock",
			func(ctx SpecContext) {
				storeOther(ctx, script, last)
				clock.set(last - 5*s)
				write := openAs(ctx, automation, index, valve)
				sent, late := write(commands(last - s - 1))
				Expect(stampsIn(sent)).To(Equal([]telem.TimeStamp{last - s - 1}))
				Expect(valuesIn(sent)).To(Equal([]uint8{0}))
				Expect(late).To(Equal([]writer.Late{
					one(writer.LateOutcomeFutureStored, last-s-1, last, valve),
				}))
				Expect(stored(ctx)).To(Equal([]telem.TimeStamp{last}))
				// A command up to 1 s late needs no clock.
				sent, late = write(commands(last - s))
				Expect(stampsIn(sent)).To(Equal([]telem.TimeStamp{last + 1}))
				Expect(late).To(BeEmpty())
			})

		It("Should store the commands of one write in their order", func(
			ctx SpecContext,
		) {
			storeOther(ctx, script, last)
			sent, late := openAs(ctx, automation, index, valve)(
				commands(last-2*ms, last-ms, last+1, 14*s, 15*s),
			)
			want := []telem.TimeStamp{last + 1, last + 2, last + 3, 14 * s, 15 * s}
			Expect(stampsIn(sent)).To(Equal(want))
			Expect(valuesIn(sent)).To(Equal([]uint8{0, 1, 2, 3, 4}))
			Expect(late).To(BeEmpty())
			Expect(stored(ctx)).To(Equal(append([]telem.TimeStamp{last}, want...)))
		})

		It("Should keep the times of a writer that only persists", func(
			ctx SpecContext,
		) {
			storeOther(ctx, script, 40*s)
			w := MustSucceed(db.svc.Open(context.WithoutCancel(ctx), writer.Config{
				ControlSubject: automation,
				Keys:           channel.Keys{index, valve},
				Start:          11 * s,
				Mode:           writer.ModePersistOnly,
				Commands:       known,
			}))
			Expect(w.Write(commands(11*s, 25*s, 39*s))).To(BeTrue())
			Expect(w.Close()).To(Succeed())
			Expect(stored(ctx)).
				To(Equal([]telem.TimeStamp{11 * s, 25 * s, 39 * s, 40 * s}))
		})

		It("Should not move a time that also times data", func(ctx SpecContext) {
			storeOther(ctx, script, 10*s)
			storeOther(ctx, script, last)
			known = channel.Keys{valve}
			write := openAs(ctx, automation, index, valve, other)
			both := func(stamp telem.TimeStamp) frame.Frame {
				return commands(stamp).Append(other, telem.NewSeriesV[uint8](7))
			}
			sent, late := write(both(12500 * ms))
			Expect(stampsIn(sent)).To(Equal([]telem.TimeStamp{12500 * ms}))
			Expect(late).To(BeEmpty())
			sent, late = write(both(12500 * ms))
			Expect(stampsIn(sent)).To(Equal([]telem.TimeStamp{12500 * ms}))
			Expect(sent.Get(valve).Len()).To(Equal(int64(1)))
			Expect(sent.Get(other).Len()).To(Equal(int64(1)))
			Expect(late).To(Equal([]writer.Late{one(
				writer.LateOutcomeDataOnClock, 12500*ms, 12500*ms, valve, other,
			)}))
			Expect(stored(ctx)).To(Equal([]telem.TimeStamp{10 * s, 12500 * ms, last}))
		})

		It("Should number the samples that it does not store in one stretch", func(
			ctx SpecContext,
		) {
			// No other time fits between two samples of one write.
			storeOther(ctx, script, 10*s, last)
			known = nil
			write := openAs(ctx, automation, index, valve)
			var unstored, taken []telem.Alignment
			// A number that no sample has comes before each time that does not rise.
			for _, stamp := range []telem.TimeStamp{
				last - ms, 14 * s, last - 2*ms, 15 * s, last - 2*ms + 1, last - 2*ms + 1,
			} {
				sent, late := write(commands(stamp))
				Expect(stampsIn(sent)).To(Equal([]telem.TimeStamp{stamp}))
				at := sent.Get(valve).Series[0].Alignment
				Expect(sent.Get(index).Series[0].Alignment).To(Equal(at))
				if stamp > last {
					Expect(late).To(BeEmpty())
					taken = append(taken, at)
					continue
				}
				Expect(late).To(HaveLen(1))
				Expect(late[0].Outcome).To(Equal(writer.LateOutcomeNotCommand))
				unstored = append(unstored, at)
			}
			Expect(unstored[0].DomainIndex()).
				To(BeNumerically(">=", telem.LeadingDomain))
			Expect(unstored).To(Equal([]telem.Alignment{
				unstored[0], unstored[0] + 2, unstored[0] + 3, unstored[0] + 5,
			}))
			for _, at := range taken {
				Expect(at.DomainIndex()).ToNot(Equal(unstored[0].DomainIndex()))
			}
			Expect(
				stored(ctx),
			).To(Equal([]telem.TimeStamp{10 * s, last, 14 * s, 15 * s}))
		})

		It("Should not send a late sample older than a command of another subject",
			func(ctx SpecContext) {
				command(ctx, person, last)
				storeOther(ctx, script, 11*s)
				known = nil
				sent, late := openAs(ctx, automation, index, valve)(commands(11 * s))
				Expect(stampsIn(sent)).To(BeEmpty())
				Expect(sent.Get(valve).Len()).To(BeZero())
				Expect(late).To(Equal([]writer.Late{leftOut(11*s, 11*s, valve)}))
			})

		It("Should count a command that it does not store as the last one", func(
			ctx SpecContext,
		) {
			storeOther(ctx, script, last)
			known = nil
			Expect(stampsIn(send(ctx, automation, last).Frame)).
				To(Equal([]telem.TimeStamp{last}))
			sent, late := openAs(ctx, person, index, valve)(commands(10 * s))
			Expect(sent.Get(valve).Len()).To(BeZero())
			Expect(late).To(Equal([]writer.Late{old(1, 10*s, last)}))
		})

		DescribeTable("Should not send or store a late command without control",
			func(ctx SpecContext, commandsKnown bool, held ...*channel.Key) {
				if !commandsKnown {
					known = nil
				}
				storeOther(ctx, script, last)
				keys := make(channel.Keys, len(held))
				for i, key := range held {
					keys[i] = *key
				}
				holder := MustSucceed(db.svc.Open(ctx, writer.Config{
					ControlSubject: person,
					Keys:           keys,
					Start:          last + s,
					Authorities:    []control.Authority{200},
				}))
				sent, late := openAs(ctx, automation, index, valve)(commands(last - ms))
				Expect(sent.Get(valve).Len()).To(BeZero())
				Expect(late).To(BeEmpty())
				key := cesium.ChannelKey(valve)
				fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, key))
				Expect(fr.Get(key).Len()).To(BeZero())
				Expect(holder.Close()).To(Succeed())
			},
			Entry("of its channel and the index", true, &index, &valve),
			Entry("of its channel", true, &valve),
			Entry("of an unknown channel and the index", false, &index, &valve),
			Entry("of an unknown channel", false, &valve),
		)

		It("Should go after a sample that another writer stores in between", func(
			ctx SpecContext,
		) {
			storeOther(ctx, script, last)
			write := openAs(ctx, automation, index, valve)
			// The write reads the clock after the refusal and before its next try.
			tries := 0
			clock.hook = func() {
				defer GinkgoRecover()
				tries++
				replayOther(ctx, last+telem.TimeStamp(tries)*ms)
				clock.armed.Store(tries < 3)
			}
			clock.armed.Store(true)
			sent, late := write(commands(last - ms))
			Expect(stampsIn(sent)).To(Equal([]telem.TimeStamp{last + 3*ms + 1}))
			Expect(late).To(BeEmpty())
			Expect(stored(ctx)).To(Equal([]telem.TimeStamp{
				last, last + ms, last + 2*ms, last + 3*ms, last + 3*ms + 1,
			}))
		})

		DescribeTable("Should move only the command that is not old",
			func(ctx SpecContext, room bool) {
				command(ctx, person, last)
				if !room {
					storeOther(ctx, script, 11*s)
				}
				clock.set(last)
				write := openAs(ctx, automation, index, valve, other)
				both := func(stamp telem.TimeStamp) frame.Frame {
					return commands(stamp).Append(other, telem.NewSeriesV[uint8](7))
				}
				sent, late := write(both(11 * s))
				Expect(stampsIn(sent)).To(Equal([]telem.TimeStamp{last + 1}))
				Expect(sent.Get(valve).Len()).To(BeZero())
				Expect(sent.Get(other).Len()).To(Equal(int64(1)))
				want := old(1, 11*s, last)
				if !room {
					want = leftOut(11*s, 11*s, valve)
				}
				Expect(late).To(Equal([]writer.Late{want}))
				Expect(stored(ctx)).To(Equal([]telem.TimeStamp{11 * s, last, last + 1}))
				// The next write is on time for both.
				sent, late = write(both(14 * s))
				Expect(stampsIn(sent)).To(Equal([]telem.TimeStamp{14 * s}))
				Expect(sent.Get(valve).Len()).To(Equal(int64(1)))
				Expect(late).To(BeEmpty())
			},
			Entry("with room for the old one", true),
			Entry("with no room for the old one", false),
		)

		It("Should store the old commands of a write at their own times", func(
			ctx SpecContext,
		) {
			command(ctx, person, last)
			clock.set(last)
			sent, late := openAs(ctx, automation, index, valve)(
				commands(10*s, 11*s, 12500*ms),
			)
			Expect(stampsIn(sent)).To(Equal([]telem.TimeStamp{last + 1}))
			Expect(valuesIn(sent)).To(Equal([]uint8{2}))
			Expect(late).To(Equal([]writer.Late{old(2, 11*s, last)}))
			Expect(stored(ctx)).
				To(Equal([]telem.TimeStamp{10 * s, 11 * s, last, last + 1}))
		})

		It("Should judge a later command by the own time of a moved one", func(
			ctx SpecContext,
		) {
			storeOther(ctx, script, last)
			sent, _ := openAs(ctx, automation, index, valve)(commands(last - s - 1))
			Expect(stampsIn(sent)).To(Equal([]telem.TimeStamp{99 * s}))
			Expect(stampsIn(send(ctx, person, 14*s).Frame)).
				To(Equal([]telem.TimeStamp{99*s + 1}))
		})

		It("Should send a moved command with the group of its writer", func(
			ctx SpecContext,
		) {
			storeOther(ctx, script, last)
			automation.Group = 7
			DeferCleanup(func() { automation.Group = 0 })
			res := send(ctx, automation, last-ms)
			Expect(res.Group).To(Equal(uint32(7)))
			Expect(stampsIn(res.Frame)).To(Equal([]telem.TimeStamp{last + 1}))
		})

		It("Should stop when the context of the write ends", func(ctx SpecContext) {
			storeOther(ctx, script, last)
			sCtx, cancel := signal.Isolated()
			w := MustSucceed(db.svc.NewStream(ctx, writer.Config{
				ControlSubject: automation,
				Keys:           channel.Keys{index, valve},
				SkipsLate:      new(true),
				Commands:       known,
			}))
			in, _ := confluencetestutil.Attach(w, 1)
			w.Flow(sCtx, confluence.CloseOutputInletsOnExit())
			tries := 0
			clock.hook = func() {
				defer GinkgoRecover()
				tries++
				replayOther(ctx, last+telem.TimeStamp(tries)*ms)
				if tries == 2 {
					cancel()
				}
				clock.armed.Store(true)
			}
			clock.armed.Store(true)
			in.Inlet() <- writer.Request{
				Command: writer.CommandWrite, Frame: commands(last - ms),
			}
			Eventually(sCtx.Stopped()).Should(BeClosed())
			clock.armed.Store(false)
			Expect(sCtx.Wait()).To(MatchError(context.Canceled))
			in.Close()
			Expect(stored(ctx)).
				To(Equal([]telem.TimeStamp{last, last + ms, last + 2*ms}))
		})
	})
})
