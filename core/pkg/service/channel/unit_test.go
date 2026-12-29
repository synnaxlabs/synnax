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
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	. "github.com/synnaxlabs/synnax/pkg/service/actions/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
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
		DescribeTable("Should give new samples the unit and keep every entry", func(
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
			Entry("a second unit", channel.UnitKey(0), units{1: "psi"}, "bar",
				channel.UnitKey(2), units{1: "psi", 2: "bar"}),
			Entry("a unit it had before", channel.UnitKey(0), units{1: "psi", 2: "bar"},
				"psi", channel.UnitKey(1), units{1: "psi", 2: "bar"}),
			Entry("the unit of labeled old data", channel.UnitKey(1),
				units{0: "V", 1: ""}, "V",
				channel.UnitKey(0), units{0: "V", 1: ""}),
			Entry("no unit, when old data has none", channel.UnitKey(1),
				units{1: "psi"}, "", channel.UnitKey(2), units{1: "psi", 2: ""}),
			Entry("no unit a second time", channel.UnitKey(1),
				units{1: "psi", 2: ""}, "",
				channel.UnitKey(3), units{1: "psi", 2: "", 3: ""}),
			Entry("no unit, when old data has one", channel.UnitKey(1),
				units{0: "V", 1: "psi"}, "",
				channel.UnitKey(2), units{0: "V", 1: "psi", 2: ""}),
			Entry("a unit that only lost data has", channel.UnitKey(0),
				units{lostUnit: "psi"}, "psi",
				channel.UnitKey(1), units{1: "psi", lostUnit: "psi"}),
		)

		It("Should not change the units of the channel it was given", func() {
			ch := number
			ch.Units = units{1: "psi"}
			MustSucceed(set(ch, "bar"))
			Expect(ch.Units).To(Equal(units{1: "psi"}))
		})

		It("Should refuse a unit when no entry is left", func() {
			ch := number
			ch.Units = units{math.MaxUint16 - 1: "psi"}
			Expect(set(ch, "bar")).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(`channel "pt_1" has had too many units`)),
			))
		})

		DescribeTable("Should refuse a unit on a channel that holds no numbers", func(
			dt telem.DataType,
		) {
			ch := channel.Channel{Name: "log", DataType: dt}
			Expect(set(ch, "psi")).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(
					`channel "log" holds no numbers, so it cannot have a unit`,
				)),
			))
			Expect(MustSucceed(set(ch, ""))).To(Equal(ch))
		},
			Entry("text", telem.StringT),
			Entry("times", telem.TimestampT),
			Entry("true and false", telem.BooleanT),
			Entry("video", telem.VideoT),
		)
	})

	Describe("Actions", Ordered, func() {
		var (
			db  *gorp.DB
			svc *channel.Service
			rec *Recorder[channel.Key, channel.Action]
		)
		BeforeAll(func(ctx SpecContext) {
			ShouldNotLeakGoroutines()
			dist := testutil.NewNode(ctx)
			db = dist.DB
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

		It("Should take the unit off again", func(ctx SpecContext) {
			ch := create(ctx)
			Expect(apply(ctx, ch.Key(), set("psi"))).Error().ToNot(HaveOccurred())
			Expect(apply(ctx, ch.Key(), set(""))).To(BeEmpty())
			stored := retrieveChannel(ctx, svc, db, ch.Key())
			Expect(stored.UnitText()).To(BeEmpty())
			Expect(stored.Units).To(Equal(units{1: "psi", 2: ""}))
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

		It("Should drop the unit of a channel that stops holding numbers", func(
			ctx SpecContext,
		) {
			ch := create(ctx)
			Expect(apply(ctx, ch.Key(), set("psi"))).Error().ToNot(HaveOccurred())
			text := setType("string")
			Expect(apply(ctx, ch.Key(), text)).To(Equal([]channel.Action{set("")}))
			stored := retrieveChannel(ctx, svc, db, ch.Key())
			Expect(stored.UnitText()).To(BeEmpty())
			Expect(stored.Units).To(Equal(units{1: "psi", 2: ""}))
			Expect(last()).To(Equal([]channel.Action{text, set("")}))
		})

		It("Should never label newer samples with a label of the oldest ones", func(
			ctx SpecContext,
		) {
			ch := create(ctx)
			Expect(apply(ctx, ch.Key(), set("psi"))).Error().ToNot(HaveOccurred())
			Expect(apply(ctx, ch.Key(), setType("string"))).Error().
				ToNot(HaveOccurred())
			Expect(apply(ctx, ch.Key(), setType("float32"))).To(BeEmpty())
			Expect(apply(ctx, ch.Key(), label(channel.UnlabeledUnit, "psi"))).
				To(BeEmpty())
			stored := retrieveChannel(ctx, svc, db, ch.Key())
			Expect(stored.UnitText()).To(BeEmpty())
			Expect(stored.Units).To(Equal(units{0: "psi", 1: "psi", 2: ""}))
		})

		It("Should keep the unit through a change to another number type", func(
			ctx SpecContext,
		) {
			ch := create(ctx)
			Expect(apply(ctx, ch.Key(), set("psi"))).Error().ToNot(HaveOccurred())
			Expect(apply(ctx, ch.Key(), setType("float64"))).To(BeEmpty())
			Expect(retrieveChannel(ctx, svc, db, ch.Key()).UnitText()).To(Equal("psi"))
		})

		It("Should drop the unit of a calculated channel that turns to text", func(
			ctx SpecContext,
		) {
			ch := create(ctx)
			Expect(apply(ctx, ch.Key(), set("psi"))).Error().ToNot(HaveOccurred())
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).ChangeDataType(ctx, ch.Key(), telem.StringT)
			})).To(Succeed())
			Expect(retrieveChannel(ctx, svc, db, ch.Key()).UnitText()).To(BeEmpty())
			Expect(last()).To(Equal(
				[]channel.Action{setType(telem.StringT), set("")},
			))
		})
	})
})
