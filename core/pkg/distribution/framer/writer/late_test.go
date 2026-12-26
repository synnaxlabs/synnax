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

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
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
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Late samples", func() {
	// The samples lie close together, so that no writer holds one back as old.
	const s = telem.MillisecondTS
	var (
		db *testDB
		// valves holds three channels, each in a time group of its own, and groups the
		// groups.
		valves channel.Keys
		groups []channel.Keys
	)
	BeforeEach(func(ctx SpecContext) {
		db = mustOpenLogDBOnFS(ctx, fs.NewMem())
		valves, groups = make(channel.Keys, 0, 3), make([]channel.Keys, 0, 3)
		for range 3 {
			valve := channel.Key(db.createStored(ctx, telem.Uint8T))
			valves = append(valves, valve)
			groups = append(groups, channel.Keys{valve})
		}
	})
	// at returns a frame with a sample of the first valves at each of stamps, whose
	// value is the stamp in milliseconds. clocks holds the clock of each valve.
	at := func(clocks writer.PickedClocks, stamps ...telem.TimeStamp) frame.Frame {
		var fr frame.Frame
		for i, stamp := range stamps {
			fr = fr.Append(clocks[valves[i]], telem.NewSeriesV(stamp)).
				Append(valves[i], telem.NewSeriesV(uint8(stamp/s)))
		}
		return fr
	}
	stored := func(ctx SpecContext, valve channel.Key) (values []uint8) {
		GinkgoHelper()
		key := cesium.ChannelKey(valve)
		fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, key))
		for _, series := range fr.Get(key).Series {
			values = append(values, series.Unmarshal[uint8]()...)
		}
		return values
	}
	open := func(ctx SpecContext, cfg writer.Config) *writer.Writer {
		GinkgoHelper()
		if cfg.Keys == nil {
			cfg.Keys, cfg.TimeGroups = valves, groups
		}
		if cfg.ControlSubject.Key == "" {
			cfg.ControlSubject = testSubject
		}
		return MustSucceed(db.svc.Open(context.WithoutCancel(ctx), cfg))
	}

	DescribeTable("Should store and stream the other clocks of a write, and name the "+
		"late one in the response",
		func(ctx SpecContext, sync bool) {
			w, clocks := MustSucceed2(db.svc.NewTimedStream(ctx, writer.Config{
				ControlSubject: testSubject,
				Keys:           valves,
				TimeGroups:     groups,
				Sync:           new(sync),
				SkipsLate:      new(true),
			}))
			sCtx, cancel := signal.Isolated()
			DeferCleanup(cancel)
			in, out := confluencetestutil.Attach(w, 3)
			w.Flow(sCtx, confluence.CloseOutputInletsOnExit())
			for _, fr := range []frame.Frame{
				at(clocks, 10*s, 10*s, 10*s),
				at(clocks, 11*s, 9*s, 11*s),
				at(clocks, 12*s, 12*s, 12*s),
			} {
				in.Inlet() <- writer.Request{Command: writer.CommandWrite, Frame: fr}
			}
			for i := range 3 {
				var rel relay.Response
				Eventually(ctx, db.writes.Outlet()).Should(Receive(&rel))
				for j, valve := range valves {
					want := 1
					if i == 1 && j == 1 {
						want = 0
					}
					Expect(rel.Frame.Get(valve).Series).To(HaveLen(want))
					Expect(rel.Frame.Get(clocks[valve]).Series).To(HaveLen(want))
				}
			}
			for seq := 1; seq <= 3; seq++ {
				if !sync && seq != 2 {
					continue
				}
				var res writer.Response
				Eventually(ctx, out.Outlet()).Should(Receive(&res))
				Expect(res.Err).ToNot(HaveOccurred())
				Expect(res.SeqNum).To(Equal(seq))
				Expect(res.Authorized).To(BeTrue())
				if seq != 2 {
					Expect(res.Late).To(BeEmpty())
					continue
				}
				Expect(res.Late).To(Equal([]writer.Late{{
					Clock:   clocks[valves[1]],
					Keys:    channel.Keys{valves[1]},
					Samples: 1,
					Stamp:   9 * s,
					Last:    10 * s,
				}}))
			}
			in.Close()
			Expect(sCtx.Wait()).To(Succeed())
			Expect(stored(ctx, valves[0])).To(Equal([]uint8{10, 11, 12}))
			Expect(stored(ctx, valves[1])).To(Equal([]uint8{10, 12}))
			Expect(stored(ctx, valves[2])).To(Equal([]uint8{10, 11, 12}))
		},
		Entry("of a sync writer", true),
		Entry("of a writer that is not sync", false),
	)

	It("Should go on after a sample at the stamp of another writer", func(
		ctx SpecContext,
	) {
		w := open(ctx, writer.Config{
			Keys:        valves[:1],
			Authorities: []control.Authority{100},
			Sync:        new(true),
			SkipsLate:   new(true),
		})
		Expect(w.Write(at(w.Clocks(), 10*s))).To(BeTrue())
		person := open(ctx, writer.Config{
			Keys:           valves[:1],
			Start:          20 * s,
			ControlSubject: control.Subject{Key: "person", Name: "person"},
		})
		Expect(person.Write(at(person.Clocks(), 20*s))).To(BeTrue())
		Expect(person.Close()).To(Succeed())
		Expect(w.Write(at(w.Clocks(), 20*s))).To(BeTrue())
		Expect(w.Write(at(w.Clocks(), 21*s))).To(BeTrue())
		Expect(w.Close()).To(Succeed())
		Expect(stored(ctx, valves[0])).To(Equal([]uint8{10, 20, 21}))
	})

	DescribeTable("Should leave out only the samples of a write that do not fit",
		func(
			ctx SpecContext,
			write []telem.TimeStamp,
			fit, want []uint8,
			late ...writer.Late,
		) {
			w, clocks := MustSucceed2(db.svc.NewTimedStream(ctx, writer.Config{
				ControlSubject: testSubject,
				Keys:           valves[:1],
				Authorities:    []control.Authority{100},
				SkipsLate:      new(true),
			}))
			sCtx, cancel := signal.Isolated()
			DeferCleanup(cancel)
			in, out := confluencetestutil.Attach(w, 1)
			w.Flow(sCtx, confluence.CloseOutputInletsOnExit())
			streamed := func() (values []uint8) {
				GinkgoHelper()
				var rel relay.Response
				Eventually(ctx, db.writes.Outlet()).Should(Receive(&rel))
				for _, series := range rel.Frame.Get(valves[0]).Series {
					values = append(values, series.Unmarshal[uint8]()...)
				}
				return values
			}
			in.Inlet() <- writer.Request{Command: writer.CommandWrite, Frame: at(clocks, 7*s)}
			Expect(streamed()).To(Equal([]uint8{7}))
			person := open(ctx, writer.Config{
				Keys:           valves[:1],
				Start:          10 * s,
				ControlSubject: control.Subject{Key: "person", Name: "person"},
			})
			Expect(person.Write(at(person.Clocks(), 10*s))).To(BeTrue())
			Expect(streamed()).To(Equal([]uint8{10}))
			Expect(person.Close()).To(Succeed())
			values := make([]uint8, len(write))
			for i, stamp := range write {
				values[i] = uint8(stamp / s)
			}
			in.Inlet() <- writer.Request{
				Command: writer.CommandWrite,
				Frame: frame.NewMulti(
					channel.Keys{clocks[valves[0]], valves[0]},
					[]telem.Series{
						telem.NewSeriesV(write...), telem.NewSeriesV(values...),
					},
				),
			}
			Expect(streamed()).To(Equal(fit))
			for _, l := range late {
				l.Clock, l.Keys = clocks[valves[0]], channel.Keys{valves[0]}
				var res writer.Response
				Eventually(ctx, out.Outlet()).Should(Receive(&res))
				Expect(res.Err).ToNot(HaveOccurred())
				Expect(res.Late).To(Equal([]writer.Late{l}))
			}
			in.Close()
			Eventually(ctx, out.Outlet()).Should(BeClosed())
			Expect(sCtx.Wait()).To(Succeed())
			Expect(stored(ctx, valves[0])).To(Equal(want))
		},
		Entry("when one is older than the one before it",
			[]telem.TimeStamp{12 * s, 11 * s, 14 * s},
			[]uint8{12, 14}, []uint8{7, 10, 12, 14},
			writer.Late{Samples: 1, Stamp: 11 * s, Last: 12 * s}),
		Entry("when one is at a stored stamp",
			[]telem.TimeStamp{8 * s, 9 * s, 10 * s, 11 * s},
			[]uint8{8, 9, 11}, []uint8{7, 8, 9, 10, 11},
			writer.Late{Samples: 1, Stamp: 10 * s, Last: 10 * s}),
		Entry("when the first ones are late",
			[]telem.TimeStamp{7 * s, 10 * s, 11 * s},
			[]uint8{11}, []uint8{7, 10, 11},
			writer.Late{Samples: 2, Stamp: 10 * s, Last: 10 * s}),
		Entry("when all fit on both sides of a stored one",
			[]telem.TimeStamp{8 * s, 9 * s, 11 * s},
			[]uint8{8, 9, 11}, []uint8{7, 8, 9, 10, 11}),
	)

	It("Should leave out the late sample of each clock of a write", func(
		ctx SpecContext,
	) {
		w, clocks := MustSucceed2(db.svc.NewTimedStream(ctx, writer.Config{
			ControlSubject: testSubject,
			Keys:           valves[:2],
			TimeGroups:     groups[:2],
			SkipsLate:      new(true),
		}))
		sCtx, cancel := signal.Isolated()
		DeferCleanup(cancel)
		in, out := confluencetestutil.Attach(w, 1)
		w.Flow(sCtx, confluence.CloseOutputInletsOnExit())
		in.Inlet() <- writer.Request{
			Command: writer.CommandWrite,
			Frame: frame.NewMulti(channel.Keys{
				clocks[valves[0]], valves[0], clocks[valves[1]], valves[1],
			}, []telem.Series{
				telem.NewSeriesV(12*s, 11*s, 14*s),
				telem.NewSeriesV[uint8](12, 11, 14),
				telem.NewSeriesV(22*s, 24*s, 23*s),
				telem.NewSeriesV[uint8](22, 24, 23),
			}),
		}
		var rel relay.Response
		Eventually(ctx, db.writes.Outlet()).Should(Receive(&rel))
		want := [][]uint8{{12, 14}, {22, 24}}
		for i, values := range want {
			var (
				sent   []uint8
				stamps []telem.TimeStamp
				at     = make([]telem.TimeStamp, len(values))
			)
			for j, value := range values {
				at[j] = telem.TimeStamp(value) * s
			}
			for _, series := range rel.Frame.Get(valves[i]).Series {
				sent = append(sent, series.Unmarshal[uint8]()...)
			}
			for _, series := range rel.Frame.Get(clocks[valves[i]]).Series {
				stamps = append(stamps, series.Unmarshal[telem.TimeStamp]()...)
			}
			Expect(sent).To(Equal(values))
			Expect(stamps).To(Equal(at))
		}
		var res writer.Response
		Eventually(ctx, out.Outlet()).Should(Receive(&res))
		Expect(res.Err).ToNot(HaveOccurred())
		Expect(res.Late).To(ConsistOf(
			writer.Late{
				Clock: clocks[valves[0]], Keys: valves[:1],
				Samples: 1, Stamp: 11 * s, Last: 12 * s,
			},
			writer.Late{
				Clock: clocks[valves[1]], Keys: valves[1:2],
				Samples: 1, Stamp: 23 * s, Last: 24 * s,
			},
		))
		in.Close()
		Eventually(ctx, out.Outlet()).Should(BeClosed())
		Expect(sCtx.Wait()).To(Succeed())
		for i, values := range want {
			Expect(stored(ctx, valves[i])).To(Equal(values))
		}
	})

	It("Should not name a channel that the writer lacks control of as late", func(
		ctx SpecContext,
	) {
		w, clocks := MustSucceed2(db.svc.NewTimedStream(ctx, writer.Config{
			ControlSubject: testSubject,
			Keys:           valves[:1],
			Authorities:    []control.Authority{100},
			Sync:           new(true),
			SkipsLate:      new(true),
		}))
		sCtx, cancel := signal.Isolated()
		DeferCleanup(cancel)
		in, out := confluencetestutil.Attach(w, 1)
		w.Flow(sCtx, confluence.CloseOutputInletsOnExit())
		write := func(stamp telem.TimeStamp) (res writer.Response) {
			GinkgoHelper()
			in.Inlet() <- writer.Request{
				Command: writer.CommandWrite,
				Frame:   at(clocks, stamp),
			}
			Eventually(ctx, out.Outlet()).Should(Receive(&res))
			Expect(res.Err).ToNot(HaveOccurred())
			return res
		}
		Expect(write(10 * s).Authorized).To(BeTrue())
		person := open(ctx, writer.Config{
			Keys:           valves[:1],
			Start:          10 * s,
			ControlSubject: control.Subject{Key: "person", Name: "person"},
		})
		for _, stamp := range []telem.TimeStamp{11 * s, 11 * s} {
			res := write(stamp)
			Expect(res.Authorized).To(BeFalse())
			Expect(res.Late).To(BeEmpty())
		}
		Expect(person.Close()).To(Succeed())
		// The refused writes stored no time, so the time is free for the next write.
		res := write(11 * s)
		Expect(res.Authorized).To(BeTrue())
		Expect(res.Late).To(BeEmpty())
		res = write(11 * s)
		Expect(res.Authorized).To(BeTrue())
		Expect(res.Late).To(Equal([]writer.Late{{
			Clock:   clocks[valves[0]],
			Keys:    valves[:1],
			Samples: 1,
			Stamp:   11 * s,
			Last:    11 * s,
		}}))
		in.Close()
		Expect(sCtx.Wait()).To(Succeed())
		Expect(stored(ctx, valves[0])).To(Equal([]uint8{10, 11}))
	})

	It("Should store and stream samples on both sides of one of another writer", func(
		ctx SpecContext,
	) {
		w := open(ctx, writer.Config{
			Keys:        valves[:1],
			Authorities: []control.Authority{100},
			SkipsLate:   new(true),
		})
		streamed := func(from *writer.Writer, want telem.TimeStamp) {
			GinkgoHelper()
			var rel relay.Response
			Eventually(ctx, db.writes.Outlet()).Should(Receive(&rel))
			Expect(rel.Frame.Get(valves[0]).Series).To(HaveLen(1))
			Expect(rel.Frame.Get(from.Clocks()[valves[0]]).Series).To(HaveExactElements(
				MatchSeriesDataV(want),
			))
		}
		Expect(w.Write(at(w.Clocks(), 7*s))).To(BeTrue())
		streamed(w, 7*s)
		person := open(ctx, writer.Config{
			Keys:           valves[:1],
			Start:          10 * s,
			ControlSubject: control.Subject{Key: "person", Name: "person"},
		})
		Expect(person.Write(at(person.Clocks(), 10*s))).To(BeTrue())
		streamed(person, 10*s)
		Expect(person.Close()).To(Succeed())
		for _, stamp := range []telem.TimeStamp{8 * s, 9 * s, 11 * s, 12 * s} {
			Expect(w.Write(at(w.Clocks(), stamp))).To(BeTrue())
			streamed(w, stamp)
		}
		Expect(w.Close()).To(Succeed())
		Expect(stored(ctx, valves[0])).To(Equal([]uint8{7, 8, 9, 10, 11, 12}))
	})

	It("Should fail every write after a late one without the option", func(
		ctx SpecContext,
	) {
		w := open(ctx, writer.Config{Sync: new(true)})
		Expect(w.Write(at(w.Clocks(), 10*s, 10*s, 10*s))).To(BeTrue())
		Expect(w.Write(at(w.Clocks(), 11*s, 9*s, 11*s))).Error().
			To(MatchError(validate.ErrValidation))
		Expect(w.Write(at(w.Clocks(), 12*s, 12*s, 12*s))).Error().
			To(MatchError(validate.ErrValidation))
		Expect(w.Close()).To(MatchError(validate.ErrValidation))
	})

	It("Should refuse the option on a writer that only persists", func(
		ctx SpecContext,
	) {
		Expect(db.svc.Open(ctx, writer.Config{
			ControlSubject: testSubject,
			Keys:           valves,
			Mode:           writer.ModePersistOnly,
			SkipsLate:      new(true),
		})).Error().To(MatchError(ContainSubstring("skips_late: cannot be set")))
	})
})
