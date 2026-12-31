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
	"slices"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	selection "github.com/synnaxlabs/synnax/pkg/distribution/framer/units"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/x/confluence"
	confluencetestutil "github.com/synnaxlabs/x/confluence/testutil"
	"github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Units", func() {
	// units returns the unit of each stored series of key.
	units := func(ctx context.Context, db *testDB, key channel.Key) []uint16 {
		GinkgoHelper()
		k := cesium.ChannelKey(key)
		fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, k))
		return lo.Map(fr.Get(k).Series, func(s telem.Series, _ int) uint16 {
			return s.Unit
		})
	}

	DescribeTable("Should store the samples of each channel in the unit that the "+
		"channel has when the writer opens", func(ctx SpecContext, mode writer.Mode) {
		var (
			db       = mustOpenDBOnFS(ctx, fs.NewMem())
			pressure = channel.Key(db.createStored(ctx, telem.Float64T))
			force    = channel.Key(db.createStored(ctx, telem.Float64T))
			count    = channel.Key(db.createStored(ctx, telem.Float64T))
			keys     = channel.Keys{pressure, force, count}
			clock    channel.Key
		)
		write := func(second telem.TimeStamp) {
			GinkgoHelper()
			w := MustSucceed(db.svc.Open(context.WithoutCancel(ctx), writer.Config{
				ControlSubject:   testSubject,
				Keys:             keys,
				Start:            second * telem.SecondTS,
				Mode:             mode,
				EnableAutoCommit: new(false),
				Sync:             new(true),
			}))
			clock = w.Clocks()[pressure]
			value := telem.NewSeriesV(float64(second))
			Expect(w.Write(frame.NewMulti(
				channel.Keys{clock, pressure, force, count},
				[]telem.Series{telem.NewSeriesSecondsTSV(second), value, value, value},
			))).To(BeTrue())
			MustCommit(w)
			Expect(w.Close()).To(Succeed())
		}
		db.setUnit(pressure, 7)
		db.setUnit(force, 3)
		write(10)
		db.setUnit(pressure, 8)
		write(20)
		Expect(units(ctx, db, pressure)).To(Equal([]uint16{7, 8}))
		Expect(units(ctx, db, force)).To(HaveEach(uint16(3)))
		Expect(units(ctx, db, count)).To(HaveEach(BeZero()))
		Expect(units(ctx, db, clock)).To(HaveEach(BeZero()))
	},
		Entry("through the shared writer of a session", writer.ModePersistStream),
		Entry("through the writer of each clock", writer.ModePersistOnly),
	)

	It("Should store the samples of a writer that waits for a change of the unit in "+
		"the new unit", func(ctx SpecContext) {
		db := mustOpenDBOnFS(ctx, fs.NewMem())
		key := channel.Key(db.createStored(ctx, telem.Float64T))
		release := MustSucceed(db.svc.ClaimUnit(key))
		opened := make(chan *writer.Writer, 1)
		go func() {
			defer GinkgoRecover()
			opened <- MustSucceed(db.svc.Open(
				context.WithoutCancel(ctx),
				writer.Config{
					ControlSubject:   testSubject,
					Keys:             channel.Keys{key},
					Start:            10 * telem.SecondTS,
					EnableAutoCommit: new(false),
					Sync:             new(true),
				},
			))
		}()
		Consistently(opened).ShouldNot(Receive())
		db.setUnit(key, 7)
		release()
		w := receive(ctx, opened)
		Expect(w.Write(frame.NewMulti(
			channel.Keys{w.Clocks()[key], key},
			[]telem.Series{telem.NewSeriesSecondsTSV(10), telem.NewSeriesV(1.5)},
		))).To(BeTrue())
		MustCommit(w)
		Expect(w.Close()).To(Succeed())
		Expect(units(ctx, db, key)).To(Equal([]uint16{7}))
	})

	DescribeTable("Should fail an open whose units do not fit its channels", func(
		ctx SpecContext,
		name func(cfg *writer.Config, ch, other channel.Key),
		field, msg string,
	) {
		db := mustOpenDBOnFS(ctx, fs.NewMem())
		ch := channel.Key(db.createStored(ctx, telem.Float64T))
		other := channel.Key(db.createStored(ctx, telem.Float64T))
		cfg := writer.Config{
			ControlSubject: testSubject,
			Keys:           channel.Keys{ch},
			Start:          10 * telem.SecondTS,
		}
		name(&cfg, ch, other)
		Expect(db.svc.Open(ctx, cfg)).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring(field+": ")),
			MatchError(ContainSubstring(msg)),
		))
	},
		Entry("a unit for a channel that the writer does not open",
			func(cfg *writer.Config, _, other channel.Key) {
				cfg.Units = map[channel.Key]string{other: "psi"}
			}, "units", "has a unit, but the writer does not open it"),
		Entry("a unit that the channel never had",
			func(cfg *writer.Config, ch, _ channel.Key) {
				cfg.Units = map[channel.Key]string{ch: "psi"}
			}, "units", `never had the unit "psi"`),
		Entry("the key of a unit for a channel that the writer does not open",
			func(cfg *writer.Config, _, other channel.Key) {
				cfg.UnitKeys = map[channel.Key]uint16{other: 1}
			}, "unit_keys", "has a unit, but the writer does not open it"),
		Entry("the key of a unit that the channel never had",
			func(cfg *writer.Config, ch, _ channel.Key) {
				cfg.UnitKeys = map[channel.Key]uint16{ch: 9}
			}, "unit_keys", "never had the unit 9"),
		Entry("a unit by text and by key",
			func(cfg *writer.Config, ch, _ channel.Key) {
				cfg.Units = map[channel.Key]string{ch: "psi"}
				cfg.UnitKeys = map[channel.Key]uint16{ch: 0}
			}, "unit_keys", "has a unit by text and by key"),
	)

	Describe("On the relay", func() {
		var (
			dist     testutil.Node
			channels []channel.Channel
			had      = map[uint16]string{3: "psi", 4: "bar", 5: "kPa"}
		)
		BeforeEach(func(ctx SpecContext) {
			dist = testutil.NewNode(ctx)
			channels = MustSucceed(dist.CreateChannels(ctx, []channel.Channel{
				{Name: "stored", DataType: telem.Float64T, Unit: 3, Units: had},
				{
					Name:     "leased",
					DataType: telem.Float64T,
					Unit:     4,
					Units:    had,
					Virtual:  true,
				},
				{
					Name:     "free",
					DataType: telem.Float64T,
					Unit:     5,
					Units:    had,
					Virtual:  true,
					RawKey:   channel.FreeKey,
				},
				{Name: "no_unit", DataType: telem.Float64T},
			}))
		})
		// given is the unit of each series that stream writes.
		const given uint16 = 9
		// stream writes a sample to each of keys, and returns the unit of the series of
		// each key that a streamer gets.
		stream := func(ctx SpecContext, cfg writer.Config) map[channel.Key]uint16 {
			GinkgoHelper()
			streamer := MustSucceed(dist.Framer.NewStreamer(framer.StreamerConfig{
				Keys:        cfg.Keys,
				Units:       selection.Selection{Stored: true},
				SendOpenAck: new(true),
			}))
			in, out := confluencetestutil.Attach(streamer, 10)
			sCtx, cancel := signal.WithCancel(ctx)
			streamer.Flow(sCtx, confluence.CloseOutputInletsOnExit())
			DeferCleanup(func() {
				in.Close()
				cancel()
				confluence.Drain(out)
			})
			Eventually(out.Outlet()).Should(Receive())
			cfg.ControlSubject = testSubject
			cfg.Start = 10 * telem.SecondTS
			w := MustOpen(dist.Framer.OpenWriter(ctx, cfg))
			fr := frame.Frame{}
			if clock, ok := w.Clocks()[cfg.Keys[0]]; ok {
				fr = fr.Append(clock, telem.NewSeriesSecondsTSV(10))
			}
			for _, key := range cfg.Keys {
				s := telem.NewSeriesV(1.5)
				s.Unit = given
				fr = fr.Append(key, s)
			}
			Expect(w.Write(fr)).To(BeTrue())
			got := make(map[channel.Key]uint16)
			for len(got) < len(cfg.Keys) {
				var res framer.StreamerResponse
				Eventually(out.Outlet()).Should(Receive(&res))
				for key, s := range res.Frame.Entries() {
					if slices.Contains(cfg.Keys, key) {
						got[key] = s.Unit
					}
				}
			}
			return got
		}

		It("Should stream each channel in its unit, whatever unit a frame gives", func(
			ctx SpecContext,
		) {
			keys := testutil.ChannelKeys(channels)
			Expect(stream(ctx, writer.Config{Keys: keys})).
				To(Equal(map[channel.Key]uint16{
					keys[0]: 3, keys[1]: 4, keys[2]: 5, keys[3]: 0,
				}))
		})

		It("Should stream each channel in the unit that the writer names", func(
			ctx SpecContext,
		) {
			keys := testutil.ChannelKeys(channels)
			Expect(stream(ctx, writer.Config{
				Keys: keys,
				Units: map[channel.Key]string{
					keys[0]: "BAR", keys[1]: "kPa", keys[2]: "psi", keys[3]: " ",
				},
			})).To(Equal(map[channel.Key]uint16{
				keys[0]: 4, keys[1]: 5, keys[2]: 3, keys[3]: 0,
			}))
		})

		It("Should stream each channel in the unit whose key the writer names", func(
			ctx SpecContext,
		) {
			// keys[3] has no unit, and any channel can have samples whose unit is lost.
			keys := testutil.ChannelKeys(channels)
			Expect(stream(ctx, writer.Config{
				Keys: keys,
				UnitKeys: map[channel.Key]uint16{
					keys[0]: 4, keys[1]: 5, keys[2]: 0, keys[3]: telem.UnknownUnit,
				},
			})).To(Equal(map[channel.Key]uint16{
				keys[0]: 4, keys[1]: 5, keys[2]: 0, keys[3]: telem.UnknownUnit,
			}))
		})

		It("Should keep the unit of each series of a calculation session", func(
			ctx SpecContext,
		) {
			free := channels[2].Key()
			Expect(stream(ctx, writer.Config{
				Keys:    channel.Keys{free},
				Aligned: new(true),
			})).To(Equal(map[channel.Key]uint16{free: given}))
		})
	})
})
