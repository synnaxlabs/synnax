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
	const s = telem.SecondTS
	var (
		db *testDB
		// clocks and valves hold three indexes and one data channel of each.
		clocks, valves, keys channel.Keys
	)
	BeforeEach(func(ctx SpecContext) {
		db = mustOpenLogDBOnFS(ctx, fs.NewMem())
		clocks, valves, keys = nil, nil, nil
		for range 3 {
			clock, valve := db.createIndexed(ctx, telem.Uint8T)
			clocks = append(clocks, channel.Key(clock))
			valves = append(valves, channel.Key(valve))
			keys = append(keys, channel.Key(clock), channel.Key(valve))
		}
	})
	// at returns a frame with a sample of the first valves at each of stamps, whose
	// value is the stamp in seconds.
	at := func(stamps ...telem.TimeStamp) frame.Frame {
		series := make([]telem.Series, 0, 2*len(stamps))
		for _, stamp := range stamps {
			series = append(
				series,
				telem.NewSeriesV(stamp),
				telem.NewSeriesV(uint8(stamp/s)),
			)
		}
		return frame.NewMulti(keys[:len(series)], series)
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
			cfg.Keys = keys
		}
		if cfg.ControlSubject.Key == "" {
			cfg.ControlSubject = testSubject
		}
		return MustSucceed(db.svc.Open(context.WithoutCancel(ctx), cfg))
	}

	DescribeTable("Should store and stream the other clocks of a write, and name the "+
		"late one in the response",
		func(ctx SpecContext, sync bool) {
			w := MustSucceed(db.svc.NewStream(ctx, writer.Config{
				ControlSubject: testSubject,
				Keys:           keys,
				Sync:           new(sync),
				SkipsLate:      new(true),
			}))
			sCtx, cancel := signal.Isolated()
			DeferCleanup(cancel)
			in, out := confluencetestutil.Attach(w, 3)
			w.Flow(sCtx, confluence.CloseOutputInletsOnExit())
			for _, fr := range []frame.Frame{
				at(10*s, 10*s, 10*s), at(11*s, 9*s, 11*s), at(12*s, 12*s, 12*s),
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
					Expect(rel.Frame.Get(clocks[j]).Series).To(HaveLen(want))
				}
			}
			for seq := 1; seq <= 3; seq++ {
				if !sync && seq != 2 {
					continue
				}
				var res writer.Response
				Eventually(ctx, out.Outlet()).Should(Receive(&res))
				Expect(res.Err).To(Succeed())
				Expect(res.SeqNum).To(Equal(seq))
				Expect(res.Authorized).To(BeTrue())
				if seq != 2 {
					Expect(res.Late).To(BeEmpty())
					continue
				}
				Expect(res.Late).To(Equal([]writer.Late{{
					Clock:   clocks[1],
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
			Keys:        keys[:2],
			Authorities: []control.Authority{100},
			SkipsLate:   new(true),
		})
		Expect(w.Write(at(10 * s))).To(BeTrue())
		person := open(ctx, writer.Config{
			Keys:           keys[:2],
			Start:          20 * s,
			ControlSubject: control.Subject{Key: "person", Name: "person"},
		})
		Expect(person.Write(at(20 * s))).To(BeTrue())
		Expect(person.Close()).To(Succeed())
		Expect(w.Write(at(20 * s))).To(BeTrue())
		Expect(w.Write(at(21 * s))).To(BeTrue())
		Expect(w.Close()).To(Succeed())
		Expect(stored(ctx, valves[0])).To(Equal([]uint8{10, 20, 21}))
	})

	It("Should store and stream samples on both sides of one of another writer", func(
		ctx SpecContext,
	) {
		w := open(ctx, writer.Config{
			Keys:        keys[:2],
			Authorities: []control.Authority{100},
			SkipsLate:   new(true),
		})
		streamed := func(want telem.TimeStamp) {
			GinkgoHelper()
			var rel relay.Response
			Eventually(ctx, db.writes.Outlet()).Should(Receive(&rel))
			Expect(rel.Frame.Get(valves[0]).Series).To(HaveLen(1))
			Expect(rel.Frame.Get(clocks[0]).Series).To(HaveExactElements(
				MatchSeriesDataV(want),
			))
		}
		Expect(w.Write(at(7 * s))).To(BeTrue())
		streamed(7 * s)
		person := open(ctx, writer.Config{
			Keys:           keys[:2],
			Start:          10 * s,
			ControlSubject: control.Subject{Key: "person", Name: "person"},
		})
		Expect(person.Write(at(10 * s))).To(BeTrue())
		streamed(10 * s)
		Expect(person.Close()).To(Succeed())
		for _, stamp := range []telem.TimeStamp{8 * s, 9 * s, 11 * s, 12 * s} {
			Expect(w.Write(at(stamp))).To(BeTrue())
			streamed(stamp)
		}
		Expect(w.Close()).To(Succeed())
		Expect(stored(ctx, valves[0])).To(Equal([]uint8{7, 8, 9, 10, 11, 12}))
	})

	It("Should fail every write after a late one without the option", func(
		ctx SpecContext,
	) {
		w := open(ctx, writer.Config{Sync: new(true)})
		Expect(w.Write(at(10*s, 10*s, 10*s))).To(BeTrue())
		Expect(w.Write(at(11*s, 9*s, 11*s))).Error().
			To(MatchError(validate.ErrValidation))
		Expect(w.Write(at(12*s, 12*s, 12*s))).Error().
			To(MatchError(validate.ErrValidation))
		Expect(w.Close()).To(MatchError(validate.ErrValidation))
	})

	It("Should refuse the option on a writer that only persists", func(
		ctx SpecContext,
	) {
		Expect(db.svc.Open(ctx, writer.Config{
			ControlSubject: testSubject,
			Keys:           keys,
			Mode:           writer.ModePersistOnly,
			SkipsLate:      new(true),
		})).Error().To(MatchError(ContainSubstring("skips_late: cannot be set")))
	})
})
