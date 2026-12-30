// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package channel_test

import (
	"context"
	"math"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	distframer "github.com/synnaxlabs/synnax/pkg/distribution/framer"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	. "github.com/synnaxlabs/synnax/pkg/service/actions/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Unit", func() {
	type units = map[channel.UnitKey]string
	// lostUnit is the entry for the samples whose unit a repair lost.
	const lostUnit channel.UnitKey = math.MaxUint16

	Describe("Set", func() {
		number := channel.Channel{Name: "pt_1", DataType: telem.Float32T}
		set := func(ch channel.Channel, text string) (channel.Channel, error) {
			return channel.SetUnitPayload{Unit: text}.Handle(ch)
		}
		DescribeTable(
			"Should give new samples the unit and keep every entry",
			func(
				unit channel.UnitKey,
				before units,
				text string,
				expectedUnit channel.UnitKey,
				expected units,
			) {
				ch := number
				ch.Unit, ch.Units = unit, before
				next := MustSucceed(set(ch, text))
				Expect(next.Unit).To(Equal(expectedUnit))
				Expect(next.Units).To(Equal(expected))
			},
			Entry("a first unit", channel.UnitKey(0), nil, "psi",
				channel.UnitKey(1), units{1: "psi"}),
			Entry("another way to write a known unit", channel.UnitKey(0), nil, " PSI ",
				channel.UnitKey(1), units{1: "psi"}),
			Entry("text that no list holds", channel.UnitKey(0), nil, " widgets ",
				channel.UnitKey(1), units{1: "widgets"}),
			Entry("no unit for a channel with none", channel.UnitKey(0), nil, " ",
				channel.UnitKey(0), nil),
			Entry("the unit it has", channel.UnitKey(1), units{1: "psi"}, "psi",
				channel.UnitKey(1), units{1: "psi"}),
			Entry(
				"a unit after an emptied label",
				channel.UnitKey(1),
				units{1: ""},
				"bar",
				channel.UnitKey(2),
				units{1: "", 2: "bar"},
			),
			Entry("the unit of labeled old data", channel.UnitKey(1),
				units{0: "V", 1: ""}, "V",
				channel.UnitKey(0), units{0: "V", 1: ""}),
			Entry("a unit that only lost data has", channel.UnitKey(0),
				units{lostUnit: "psi"}, "psi",
				channel.UnitKey(1), units{1: "psi", lostUnit: "psi"}),
		)

		It("Should not change the units of the channel it was given", func() {
			ch := number
			ch.Units = units{0: "", 1: "psi"}
			MustSucceed(set(ch, "bar"))
			Expect(ch.Units).To(Equal(units{0: "", 1: "psi"}))
		})

		It("Should refuse a unit when no entry is left", func() {
			ch := number
			ch.Units = units{math.MaxUint16 - 1: "psi"}
			Expect(set(ch, "bar")).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(`channel "pt_1" has had too many units`)),
			))
		})

		DescribeTable(
			"Should refuse to leave the unit of a channel",
			func(text string) {
				ch := number
				ch.Units = units{0: "psi"}
				Expect(set(ch, text)).Error().To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(
						`channel "pt_1" already has the unit "psi"`,
					)),
				))
			},
			Entry("for another unit", "bar"),
			Entry("for none", " "),
		)
	})

	Describe("Actions", Ordered, func() {
		var (
			db     *gorp.DB
			svc    *channel.Service
			frames *distframer.Service
			rec    *Recorder[channel.Key, channel.Action]
		)
		BeforeAll(func(ctx SpecContext) {
			ShouldNotLeakGoroutines()
			dist := testutil.NewNode(ctx)
			db, frames = dist.DB, dist.Framer
			cfg, _ := serviceConfig(ctx, dist, db)
			svc = MustOpen(channel.OpenService(ctx, cfg))
		})
		BeforeEach(func() {
			rec = &Recorder[channel.Key, channel.Action]{}
			DeferCleanup(svc.Actions().OnChange(rec.Record))
		})
		create := func(ctx context.Context) channel.Channel {
			GinkgoHelper()
			ch := channel.Channel{Name: UniqueChannelName(), DataType: telem.Float32T}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Create(ctx, &ch)
			})).To(Succeed())
			return ch
		}
		apply := func(ctx context.Context, key channel.Key, acts ...channel.Action) (
			computed []channel.Action,
			err error,
		) {
			err = db.WithTx(ctx, func(tx gorp.Tx) (err error) {
				computed, err = svc.NewWriter(tx).Apply(ctx, key, acts...)
				return err
			})
			return computed, err
		}
		last := func() []channel.Action {
			GinkgoHelper()
			frames := rec.Snapshot()
			Expect(frames).ToNot(BeEmpty())
			return frames[len(frames)-1].Actions
		}
		set := func(text string) channel.Action {
			return channel.NewSetUnitAction(channel.SetUnitPayload{Unit: text})
		}
		label := func(key channel.UnitKey, text string) channel.Action {
			return channel.NewLabelUnitAction(
				channel.LabelUnitPayload{Key: key, Unit: text},
			)
		}
		setType := func(dt any) channel.Action {
			return channel.NewSetAction(channel.SetPayload{
				Path: []string{"data_type"}, Value: dt,
			})
		}

		It("Should store a first unit and send its symbol", func(ctx SpecContext) {
			ch := create(ctx)
			Expect(apply(ctx, ch.Key(), set(" PSI"))).To(BeEmpty())
			stored := retrieveChannel(ctx, svc, db, ch.Key())
			Expect(stored.UnitText()).To(Equal("psi"))
			Expect(stored.Units).To(Equal(units{1: "psi"}))
			Expect(last()).To(Equal([]channel.Action{set("psi")}))
		})

		It("Should refuse another unit until its numbers can keep theirs", func(
			ctx SpecContext,
		) {
			ch := create(ctx)
			Expect(apply(ctx, ch.Key(), set("psi"))).Error().ToNot(HaveOccurred())
			Expect(apply(ctx, ch.Key(), set("bar"))).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(`already has the unit "psi"`)),
			))
			Expect(apply(ctx, ch.Key(), set("psi"))).To(BeEmpty())
			Expect(retrieveChannel(ctx, svc, db, ch.Key()).Units).
				To(Equal(units{1: "psi"}))
		})

		Describe("While a writer has the channel open", func() {
			// open opens a writer on ch, which closes when the spec ends.
			open := func(ctx context.Context, ch channel.Channel) {
				GinkgoHelper()
				DeferClose(MustSucceed(frames.OpenWriter(
					context.WithoutCancel(ctx),
					distframer.WriterConfig{
						ControlSubject: control.Subject{Key: "read", Name: "PT Read"},
						Keys:           channel.Keys{ch.Key()},
						Start:          20 * telem.SecondTS,
						ArrivalTimed:   new(true),
					},
				)))
			}

			It("Should refuse a unit for its next samples and keep the old one", func(
				ctx SpecContext,
			) {
				ch := create(ctx)
				open(ctx, ch)
				Expect(apply(ctx, ch.Key(), set("psi"))).Error().To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(
						"cannot change the unit while writer [PT Read]<read> has the "+
							"channel open",
					)),
				))
				stored := retrieveChannel(ctx, svc, db, ch.Key())
				Expect(stored.UnitText()).To(BeEmpty())
				Expect(stored.Units).To(BeEmpty())
			})

			It("Should label the samples that it writes", func(ctx SpecContext) {
				ch := create(ctx)
				open(ctx, ch)
				Expect(apply(ctx, ch.Key(), label(channel.UnlabeledUnit, "psi"))).
					To(BeEmpty())
				Expect(retrieveChannel(ctx, svc, db, ch.Key()).UnitText()).
					To(Equal("psi"))
			})
		})

		It("Should let a writer open again after a change of the unit", func(
			ctx SpecContext,
		) {
			ch := create(ctx)
			Expect(apply(ctx, ch.Key(), set("psi"))).To(BeEmpty())
			w := MustSucceed(frames.OpenWriter(ctx, distframer.WriterConfig{
				ControlSubject: control.Subject{Key: "read", Name: "PT Read"},
				Keys:           channel.Keys{ch.Key()},
				Start:          20 * telem.SecondTS,
				ArrivalTimed:   new(true),
			}))
			Expect(w.Close()).To(Succeed())
		})

		It("Should keep the unit of new samples when old ones get the same label", func(
			ctx SpecContext,
		) {
			ch := create(ctx)
			Expect(apply(ctx, ch.Key(), label(0, "V"), label(0, ""), set("psi"))).
				To(BeEmpty())
			Expect(apply(ctx, ch.Key(), label(1, ""), label(0, "psi"), set("psi"))).
				To(BeEmpty())
			Expect(apply(ctx, ch.Key(), label(1, "psi"))).To(BeEmpty())
			stored := retrieveChannel(ctx, svc, db, ch.Key())
			Expect(stored.Unit).To(Equal(channel.UnitKey(0)))
			Expect(stored.Units).To(Equal(units{0: "psi", 1: "psi"}))
		})

		It("Should empty a wrong label", func(ctx SpecContext) {
			ch := create(ctx)
			Expect(apply(ctx, ch.Key(), set("psi"), label(1, " "))).To(BeEmpty())
			stored := retrieveChannel(ctx, svc, db, ch.Key())
			Expect(stored.UnitText()).To(BeEmpty())
			Expect(stored.Units).To(Equal(units{1: ""}))
		})

		It("Should correct a wrong label in place", func(ctx SpecContext) {
			ch := create(ctx)
			Expect(apply(ctx, ch.Key(), set("psi"), label(1, "BAR"))).To(BeEmpty())
			stored := retrieveChannel(ctx, svc, db, ch.Key())
			Expect(stored.Unit).To(Equal(channel.UnitKey(1)))
			Expect(stored.Units).To(Equal(units{1: "bar"}))
			Expect(last()).To(Equal([]channel.Action{set("psi"), label(1, "bar")}))
		})

		It("Should label the samples from before the channel had a unit", func(
			ctx SpecContext,
		) {
			ch := create(ctx)
			Expect(apply(ctx, ch.Key(), set("psi"), label(channel.UnlabeledUnit, "V"))).
				To(BeEmpty())
			stored := retrieveChannel(ctx, svc, db, ch.Key())
			Expect(stored.UnitText()).To(Equal("psi"))
			Expect(stored.Units).To(Equal(units{0: "V", 1: "psi"}))
		})

		It("Should give a channel its unit when the label is of its new samples", func(
			ctx SpecContext,
		) {
			ch := create(ctx)
			Expect(apply(ctx, ch.Key(), label(channel.UnlabeledUnit, "psi"))).
				To(BeEmpty())
			stored := retrieveChannel(ctx, svc, db, ch.Key())
			Expect(stored.UnitText()).To(Equal("psi"))
			Expect(stored.Units).To(Equal(units{0: "psi"}))
		})

		It("Should label the samples whose unit a repair lost, never new ones", func(
			ctx SpecContext,
		) {
			ch := create(ctx)
			Expect(apply(ctx, ch.Key(), set("psi"), label(lostUnit, "psi"))).
				To(BeEmpty())
			stored := retrieveChannel(ctx, svc, db, ch.Key())
			Expect(stored.Unit).To(Equal(channel.UnitKey(1)))
			Expect(stored.Units).To(Equal(units{1: "psi", lostUnit: "psi"}))
		})

		It("Should refuse to label a unit that the channel never had", func(
			ctx SpecContext,
		) {
			ch := create(ctx)
			Expect(apply(ctx, ch.Key(), label(3, "psi"))).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("has no unit 3")),
			))
		})

		DescribeTable("Should keep the unit through a change of the data type", func(
			ctx SpecContext,
			dt string,
		) {
			ch := create(ctx)
			Expect(apply(ctx, ch.Key(), set("psi"))).Error().ToNot(HaveOccurred())
			Expect(apply(ctx, ch.Key(), setType(dt))).To(BeEmpty())
			Expect(retrieveChannel(ctx, svc, db, ch.Key()).UnitText()).To(Equal("psi"))
		},
			Entry("to another number type", "float64"),
			Entry("to text", "string"),
		)
	})
})
