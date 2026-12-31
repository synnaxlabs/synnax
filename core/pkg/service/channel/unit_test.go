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
	"maps"
	"math"
	"slices"
	"strings"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/gorp"
	distframer "github.com/synnaxlabs/synnax/pkg/distribution/framer"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	. "github.com/synnaxlabs/synnax/pkg/service/actions/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// fullUnits returns units with no entry left for a unit after the first one.
func fullUnits() map[channel.UnitKey]string {
	units := make(map[channel.UnitKey]string)
	for key := channel.UnitKey(1 << 15); key < math.MaxUint16-1; key++ {
		units[key] = "psi"
	}
	return units
}

var _ = Describe("Unit", func() {
	type units = map[channel.UnitKey]string
	const (
		// firstPSI is the key of a first unit.
		firstPSI channel.UnitKey = 7483
		// laterBar is the key of a unit after the first one.
		laterBar channel.UnitKey = 55294
	)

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
				firstPSI, units{firstPSI: "psi"}),
			Entry("another way to write a known unit", channel.UnitKey(0), nil, " PSI ",
				firstPSI, units{firstPSI: "psi"}),
			Entry("no unit for a channel with none", channel.UnitKey(0), nil, " ",
				channel.UnitKey(0), nil),
			Entry("the unit it has", channel.UnitKey(1), units{1: "psi"}, "psi",
				channel.UnitKey(1), units{1: "psi"}),
			Entry(
				"a unit after an emptied label",
				channel.UnitKey(1),
				units{1: ""},
				"bar",
				laterBar,
				units{1: "", laterBar: "bar"},
			),
			Entry("the unit of labeled old data", channel.UnitKey(1),
				units{0: "V", 1: ""}, "V",
				channel.UnitKey(0), units{0: "V", 1: ""}),
		)

		It("Should not change the units of the channel it was given", func() {
			ch := number
			ch.Units = units{0: "", 1: "psi"}
			MustSucceed(set(ch, "bar"))
			Expect(ch.Units).To(Equal(units{0: "", 1: "psi"}))
		})

		It("Should refuse a unit when no entry is left", func() {
			ch := number
			ch.Units = fullUnits()
			Expect(set(ch, "bar")).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(`channel "pt_1" has had too many units`)),
			))
		})

		It("Should find the last entry that is left", func() {
			ch := number
			ch.Units = fullUnits()
			delete(ch.Units, laterBar-1)
			Expect(MustSucceed(set(ch, "bar")).Unit).To(Equal(laterBar - 1))
		})

		DescribeTable("Should take the key from the text",
			func(before units, text string, key channel.UnitKey) {
				ch := number
				ch.Unit, ch.Units = 1, before
				Expect(MustSucceed(set(ch, text)).Unit).To(Equal(key))
			},
			Entry("of a first unit with no samples", nil, "psi", firstPSI),
			Entry("of a first unit with samples", units{0: ""}, "psi", firstPSI),
			Entry("of a later unit", units{0: "V", firstPSI: ""}, "bar", laterBar),
			Entry("with characters of several bytes",
				units{0: "V", 1: ""}, "°C", channel.UnitKey(36218)),
			Entry("that no list holds",
				units{0: "V", 1: ""}, "widgets", channel.UnitKey(43230)),
			Entry("when another unit has the key",
				units{0: "V", 1: "", laterBar: "kPa"}, "bar", laterBar+1),
			Entry("of a unit after a first one that lost its text",
				units{firstPSI: ""}, "bar", laterBar),
			Entry("above the lowest unit with text",
				units{0: "", laterBar: "bar"}, "kPa", channel.UnitKey(60093)),
			Entry("when the last key is taken",
				units{0: "V", 1: "", math.MaxUint16 - 2: "K"}, "unit 4798",
				channel.UnitKey(1<<15)),
		)

		It("Should refuse a unit when each key above the first one is taken", func() {
			ch := number
			ch.Units = units{0: "", math.MaxUint16 - 2: "K"}
			Expect(channel.Reduce(ch, channel.NewSetUnitAction(
				channel.SetUnitPayload{Unit: "bar"},
			))).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("has had too many units")),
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

	Describe("Mirror", func() {
		copied := channel.Channel{
			Name: "pt_1", DataType: telem.Float32T,
			Origin: &channel.Origin{Core: uuid.New(), Channel: 7},
		}

		It("Should let only its origin set the unit of a copy", func() {
			Expect(channel.SetUnitPayload{Unit: "psi"}.Handle(copied)).Error().
				To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(`channel "pt_1" is a copy`)),
					WithTransform(func(err error) []string {
						return MustBeOK(errors.AsType[validate.PathError](err)).Path
					}, Equal([]string{"unit"})),
				))
			ch := MustSucceed(channel.LabelUnit(copied, channel.UnlabeledUnit, "bar"))
			Expect(ch.UnitText()).To(Equal("bar"))
		})

		DescribeTable(
			"Should give a copy the units of its origin with their keys",
			func(
				before units,
				unit channel.UnitKey,
				origin, expected units,
			) {
				ch := copied
				ch.Units = before
				next := MustSucceed(channel.MirrorUnits(ch, unit, origin))
				Expect(next.Unit).To(Equal(unit))
				Expect(next.Units).To(Equal(expected))
				Expect(ch.Units).To(Equal(before))
			},
			Entry("a unit that came after its first samples", nil,
				channel.UnitKey(1), units{1: " PSI"}, units{1: "psi"}),
			Entry("a corrected label", units{0: "V", 1: "psi"},
				channel.UnitKey(1), units{0: "", 1: "bar"}, units{0: "", 1: "bar"}),
			Entry("an entry that only the copy has", units{1: "psi", 2: "bar"},
				channel.UnitKey(1), units{1: "psi"}, units{1: "psi", 2: "bar"}),
			Entry("no unit", units{1: "psi"},
				channel.UnitKey(0), nil, units{1: "psi"}),
		)

		DescribeTable(
			"Should refuse",
			func(
				origin *channel.Origin,
				unit channel.UnitKey,
				given units,
				field, message string,
			) {
				ch := copied
				ch.Origin = origin
				Expect(channel.MirrorUnits(ch, unit, given)).Error().To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(message)),
					WithTransform(func(err error) string {
						return MustBeOK(errors.AsType[validate.PathError](err)).Path[0]
					}, Equal(field)),
				))
			},
			Entry("a channel that is no copy", nil, channel.UnitKey(0),
				units{0: "psi"}, "units", `channel "pt_1" is not a copy`),
			Entry("a unit with no entry", copied.Origin, channel.UnitKey(2),
				units{1: "psi"}, "units", "must have an entry for the current unit 2"),
			Entry("a key that no entry can have", copied.Origin, channel.UnitKey(0),
				units{math.MaxUint16: "psi"}, "units", "must not have the key 65535"),
			Entry("text that is not one short line", copied.Origin, channel.UnitKey(0),
				units{0: "psi\nbar"}, "units", "must be one line of text"),
		)
	})

	DescribeTable(
		"Should refuse text that is not one short line",
		func(text, message string) {
			ch := channel.Channel{Name: "pt_1", DataType: telem.Float32T}
			refusal := SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(message)),
				WithTransform(func(err error) []string {
					return MustBeOK(errors.AsType[validate.PathError](err)).Path
				}, Equal([]string{"unit"})),
			)
			Expect(channel.SetUnitPayload{Unit: text}.Handle(ch)).Error().To(refusal)
			Expect(channel.LabelUnit(ch, channel.UnlabeledUnit, text)).Error().
				To(refusal)
		},
		Entry("with too many characters", strings.Repeat("Ω", 129), "128"),
		Entry("with a line break", "psi\nbar", "must be one line of text"),
		Entry("with bytes that are no text", "psi\xff", "must be valid UTF-8"),
	)

	It("Should take the longest text that a unit can have", func() {
		text := strings.Repeat("Ω", 128)
		ch := MustSucceed(channel.LabelUnit(
			channel.Channel{Name: "pt_1", DataType: telem.Float32T},
			channel.UnlabeledUnit,
			text,
		))
		Expect(ch.UnitText()).To(Equal(text))
	})

	Describe("Actions", Ordered, func() {
		var (
			db     *gorp.DB
			svc    *channel.Service
			frames *distframer.Service
			ts     *cesium.DB
			rec    *Recorder[channel.Key, channel.Action]
		)
		BeforeAll(func(ctx SpecContext) {
			ShouldNotLeakGoroutines()
			dist := testutil.NewNode(ctx)
			db, frames, ts = dist.DB, dist.Framer, dist.Storage.TS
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
			Expect(stored.Units).To(Equal(units{firstPSI: "psi"}))
			Expect(last()).To(Equal([]channel.Action{set("psi")}))
		})

		It("Should mirror the units of an origin and send their symbols", func(
			ctx SpecContext,
		) {
			ch := channel.Channel{
				Name: UniqueChannelName(), DataType: telem.Float32T,
				Origin: &channel.Origin{Core: uuid.New(), Channel: 7},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Create(ctx, &ch)
			})).To(Succeed())
			mirror := func(units units) channel.Action {
				return channel.NewMirrorUnitsAction(
					channel.MirrorUnitsPayload{Unit: 1, Units: units},
				)
			}
			Expect(apply(ctx, ch.Key(), mirror(units{0: "V", 1: " PSI"}))).To(BeEmpty())
			stored := retrieveChannel(ctx, svc, db, ch.Key())
			Expect(stored.Unit).To(Equal(channel.UnitKey(1)))
			Expect(stored.Units).To(Equal(units{0: "V", 1: "psi"}))
			Expect(last()).To(Equal([]channel.Action{mirror(units{0: "V", 1: "psi"})}))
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
				To(Equal(units{firstPSI: "psi"}))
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
						ArrivalTimed:   new(!ch.Virtual),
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
						`cannot change the unit while "PT Read" has the channel open`,
					)),
					WithTransform(func(err error) []string {
						return MustBeOK(errors.AsType[validate.PathError](err)).Path
					}, Equal([]string{"unit"})),
				))
				stored := retrieveChannel(ctx, svc, db, ch.Key())
				Expect(stored.UnitText()).To(BeEmpty())
				Expect(stored.Units).To(BeEmpty())
			})

			It("Should set the unit of a virtual channel", func(ctx SpecContext) {
				ch := channel.Channel{
					Name:     UniqueChannelName(),
					DataType: telem.Float32T,
					Virtual:  true,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).Create(ctx, &ch)
				})).To(Succeed())
				open(ctx, ch)
				Expect(apply(ctx, ch.Key(), set("psi"))).To(BeEmpty())
				Expect(retrieveChannel(ctx, svc, db, ch.Key()).UnitText()).
					To(Equal("psi"))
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

		It("Should store the samples of a later writer in the new unit, and leave the "+
			"older samples as they are", func(ctx SpecContext) {
			ch := create(ctx)
			write := func(value float32) {
				GinkgoHelper()
				w := MustSucceed(frames.OpenWriter(ctx, distframer.WriterConfig{
					ControlSubject: control.Subject{Key: "read", Name: "PT Read"},
					Keys:           channel.Keys{ch.Key()},
					ArrivalTimed:   new(true),
				}))
				Expect(w.Write(frame.NewUnary(ch.Key(), telem.NewSeriesV(value)))).
					To(BeTrue())
				MustSucceed2(w.Commit())
				Expect(w.Close()).To(Succeed())
			}
			write(1.5)
			Expect(apply(ctx, ch.Key(), set("psi"))).To(BeEmpty())
			write(20)
			key := cesium.ChannelKey(ch.Key())
			series := MustSucceed(ts.Read(ctx, telem.TimeRangeMax, key)).Get(key).Series
			Expect(series).To(HaveLen(2))
			Expect(series[0].Unit).To(Equal(uint16(channel.UnlabeledUnit)))
			Expect(series[0].Unmarshal[float32]()).To(Equal([]float32{1.5}))
			Expect(series[1].Unit).To(Equal(uint16(firstPSI)))
			Expect(series[1].Unmarshal[float32]()).To(Equal([]float32{20}))
		})

		It("Should keep the unit of new samples when old ones get the same label", func(
			ctx SpecContext,
		) {
			ch := create(ctx)
			Expect(apply(ctx, ch.Key(), label(0, "V"), label(0, ""), set("psi"))).
				To(BeEmpty())
			Expect(
				apply(ctx, ch.Key(), label(firstPSI, ""), label(0, "psi"), set("psi")),
			).
				To(BeEmpty())
			Expect(apply(ctx, ch.Key(), label(firstPSI, "psi"))).To(BeEmpty())
			stored := retrieveChannel(ctx, svc, db, ch.Key())
			Expect(stored.Unit).To(Equal(channel.UnitKey(0)))
			Expect(stored.Units).To(Equal(units{0: "psi", firstPSI: "psi"}))
		})

		Describe("AddUnits", func() {
			add := func(ctx context.Context, added map[channel.Key]string) error {
				return db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).AddUnits(ctx, added)
				})
			}

			It("Should add a unit that the channel never had, and leave its unit", func(
				ctx SpecContext,
			) {
				ch := create(ctx)
				Expect(apply(ctx, ch.Key(), set("psi"))).To(BeEmpty())
				Expect(add(ctx, map[channel.Key]string{ch.Key(): " BAR"})).To(Succeed())
				stored := retrieveChannel(ctx, svc, db, ch.Key())
				Expect(stored.UnitText()).To(Equal("psi"))
				Expect(stored.Units).To(Equal(units{firstPSI: "psi", laterBar: "bar"}))
				Expect(last()).To(Equal([]channel.Action{label(laterBar, "bar")}))
			})

			It("Should add nothing for a unit that the channel had, or for no unit",
				func(ctx SpecContext) {
					had, none := create(ctx), create(ctx)
					Expect(apply(ctx, had.Key(), set("psi"))).To(BeEmpty())
					sent := len(rec.Snapshot())
					Expect(add(ctx, map[channel.Key]string{
						had.Key(): "PSI", none.Key(): " ",
					})).To(Succeed())
					Expect(rec.Snapshot()).To(HaveLen(sent))
					Expect(retrieveChannel(ctx, svc, db, had.Key()).Units).
						To(Equal(units{firstPSI: "psi"}))
					Expect(retrieveChannel(ctx, svc, db, none.Key()).Units).
						To(BeEmpty())
				},
			)

			It("Should fail for a key with no channel", func(ctx SpecContext) {
				Expect(
					add(ctx, map[channel.Key]string{create(ctx).Key() + 10_000: "psi"}),
				).
					To(MatchError(query.ErrNotFound))
			})

			It("Should fail when the channel has no entry left", func(ctx SpecContext) {
				ch := channel.Channel{
					Name:     UniqueChannelName(),
					DataType: telem.Float32T,
					Units:    fullUnits(),
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).Create(ctx, &ch)
				})).To(Succeed())
				Expect(add(ctx, map[channel.Key]string{ch.Key(): "bar"})).To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring("has had too many units")),
				))
			})

			It("Should refuse text that is not one short line, at the channel", func(
				ctx SpecContext,
			) {
				ch := create(ctx)
				Expect(add(ctx, map[channel.Key]string{
					ch.Key(): strings.Repeat("x", 129),
				})).To(MatchError(ContainSubstring(
					ch.Key().String() + ".unit: must be at most 128 characters long",
				)))
				Expect(retrieveChannel(ctx, svc, db, ch.Key()).Units).To(BeEmpty())
			})
		})

		Describe("RestoreUnits", func() {
			restore := func(
				ctx context.Context,
				lost map[channel.Key]map[channel.UnitKey]string,
			) error {
				return db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).RestoreUnits(ctx, lost)
				})
			}

			It("Should add the entries that a channel lacks, with their keys", func(
				ctx SpecContext,
			) {
				ch := create(ctx)
				Expect(apply(ctx, ch.Key(), set("psi"))).To(BeEmpty())
				Expect(restore(ctx, map[channel.Key]map[channel.UnitKey]string{
					ch.Key(): {0: "V", firstPSI: "bar", 7: "kPa", 300: " BAR"},
				})).To(Succeed())
				stored := retrieveChannel(ctx, svc, db, ch.Key())
				Expect(stored.UnitText()).To(Equal("psi"))
				Expect(stored.Units).To(Equal(units{
					7: "kPa", 300: "bar", firstPSI: "psi",
				}))
				Expect(last()).To(Equal([]channel.Action{
					label(7, "kPa"), label(300, "bar"),
				}))
			})

			It("Should change nothing for a channel that has the entries", func(
				ctx SpecContext,
			) {
				ch := create(ctx)
				Expect(apply(ctx, ch.Key(), set("psi"))).To(BeEmpty())
				sent := len(rec.Snapshot())
				Expect(restore(ctx, map[channel.Key]map[channel.UnitKey]string{
					ch.Key(): {firstPSI: "psi"},
				})).To(Succeed())
				Expect(rec.Snapshot()).To(HaveLen(sent))
			})

			It("Should fail for a key with no channel", func(ctx SpecContext) {
				Expect(restore(ctx, map[channel.Key]map[channel.UnitKey]string{
					create(ctx).Key() + 10_000: {1: "psi"},
				})).To(MatchError(query.ErrNotFound))
			})

			DescribeTable("Should refuse an entry that no channel can have",
				func(
					ctx SpecContext, key channel.UnitKey, text, message string,
				) {
					ch := create(ctx)
					Expect(restore(ctx, map[channel.Key]map[channel.UnitKey]string{
						ch.Key(): {key: text},
					})).To(SatisfyAll(
						MatchError(validate.ErrValidation),
						MatchError(ContainSubstring(
							ch.Key().String()+".units",
						),
						),
						MatchError(ContainSubstring(message)),
					))
					Expect(retrieveChannel(ctx, svc, db, ch.Key()).Units).To(BeEmpty())
				},
				Entry("with a key that has a meaning of its own",
					channel.UnitKey(math.MaxUint16), "psi",
					"must not have the key 65535"),
				Entry("with text that is not one short line",
					channel.UnitKey(3), "psi\nbar", "must be one line of text"),
			)
		})

		It("Should empty a wrong label", func(ctx SpecContext) {
			ch := create(ctx)
			Expect(apply(ctx, ch.Key(), set("psi"), label(firstPSI, " "))).To(BeEmpty())
			stored := retrieveChannel(ctx, svc, db, ch.Key())
			Expect(stored.UnitText()).To(BeEmpty())
			Expect(stored.Units).To(Equal(units{firstPSI: ""}))
		})

		It("Should correct a wrong label in place", func(ctx SpecContext) {
			ch := create(ctx)
			Expect(
				apply(ctx, ch.Key(), set("psi"), label(firstPSI, "BAR")),
			).To(BeEmpty())
			stored := retrieveChannel(ctx, svc, db, ch.Key())
			Expect(stored.Unit).To(Equal(firstPSI))
			Expect(stored.Units).To(Equal(units{firstPSI: "bar"}))
			Expect(
				last(),
			).To(Equal([]channel.Action{set("psi"), label(firstPSI, "bar")}))
		})

		It("Should label the samples from before the channel had a unit", func(
			ctx SpecContext,
		) {
			ch := create(ctx)
			Expect(apply(ctx, ch.Key(), set("psi"), label(channel.UnlabeledUnit, "V"))).
				To(BeEmpty())
			stored := retrieveChannel(ctx, svc, db, ch.Key())
			Expect(stored.UnitText()).To(Equal("psi"))
			Expect(stored.Units).To(Equal(units{0: "V", firstPSI: "psi"}))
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

		DescribeTable("Should refuse to label an entry that the channel has not", func(
			ctx SpecContext,
			key channel.UnitKey,
		) {
			ch := create(ctx)
			Expect(apply(ctx, ch.Key(), label(key, "psi"))).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("has no unit %d", key)),
			))
		},
			Entry("for a unit that it never had", channel.UnitKey(3)),
			Entry("for samples whose unit a repair lost",
				channel.UnitKey(math.MaxUint16)),
		)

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

	Describe("Labels", Ordered, func() {
		type (
			texts  = map[channel.Key]string
			labels = map[channel.Key]channel.UnitLabel
		)
		var (
			db      *gorp.DB
			svc     *channel.Service
			seen    []labels
			hookErr error
		)
		BeforeAll(func(ctx SpecContext) {
			ShouldNotLeakGoroutines()
			node := testutil.NewNode(ctx)
			db = node.DB
			svc = openService(ctx, node, channel.ServiceConfig{
				UnitsLabeled: func(
					ctx context.Context,
					tx gorp.Tx,
					given labels,
					keep func(holder gorp.Target) bool,
				) error {
					Expect(keep).To(BeNil())
					keys := slices.Collect(maps.Keys(given))
					stored, err := svc.UnitTexts(ctx, tx, keys...)
					if err != nil {
						return err
					}
					// The hook sees the label in the transaction that sets it.
					for key, label := range given {
						Expect(stored[key]).To(Equal(label.New))
					}
					seen = append(seen, given)
					return hookErr
				},
			})
		})
		BeforeEach(func() { seen, hookErr = nil, nil })
		create := func(ctx context.Context, has units) channel.Key {
			GinkgoHelper()
			ch := channel.Channel{
				Name: UniqueChannelName(), DataType: telem.Float32T, Units: has,
			}
			Create(ctx, db, svc, &ch)
			return ch.Key()
		}
		apply := func(ctx context.Context, key channel.Key, acts ...channel.Action) error {
			return db.WithTx(ctx, func(tx gorp.Tx) error {
				_, err := svc.NewWriter(tx).Apply(ctx, key, acts...)
				return err
			})
		}
		add := func(ctx context.Context, added texts) error {
			return db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).AddUnits(ctx, added)
			})
		}
		set := func(text string) channel.Action {
			return channel.NewSetUnitAction(channel.SetUnitPayload{Unit: text})
		}
		labelOf := func(key channel.UnitKey, text string) channel.Action {
			return channel.NewLabelUnitAction(
				channel.LabelUnitPayload{Key: key, Unit: text},
			)
		}
		label := func(text string) channel.Action {
			return labelOf(channel.UnlabeledUnit, text)
		}

		It("Should call the hook for a set", func(ctx SpecContext) {
			key := create(ctx, nil)
			Expect(apply(ctx, key, set("PSI"))).To(Succeed())
			Expect(seen).To(Equal([]labels{{key: {New: "psi"}}}))
		})

		It("Should call the hook for a label", func(ctx SpecContext) {
			key := create(ctx, nil)
			Expect(apply(ctx, key, label("psi"))).To(Succeed())
			Expect(seen).To(Equal([]labels{{key: {New: "psi"}}}))
		})

		It("Should call the hook once for the units that a writer adds", func(
			ctx SpecContext,
		) {
			a, b, had := create(ctx, nil), create(ctx, nil), create(ctx, units{0: "V"})
			Expect(add(ctx, texts{a: "psi", b: "bar", had: "mV"})).To(Succeed())
			Expect(seen).To(Equal([]labels{{a: {New: "psi"}, b: {New: "bar"}}}))
		})

		It("Should call the hook for the units that a restore gives back", func(
			ctx SpecContext,
		) {
			lost, had := create(ctx, nil), create(ctx, units{0: "V"})
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).RestoreUnits(
					ctx,
					map[channel.Key]map[channel.UnitKey]string{
						lost: {7: "psi"}, had: {7: "mV"},
					},
				)
			})).To(Succeed())
			Expect(seen).To(Equal([]labels{{lost: {New: "psi"}}}))
		})

		It("Should call the hook with the old text for a corrected label", func(
			ctx SpecContext,
		) {
			key := create(ctx, units{0: "psi"})
			Expect(apply(ctx, key, label("bar"))).To(Succeed())
			By("Taking the label away")
			Expect(apply(ctx, key, label(""))).To(Succeed())
			By("Giving the channel its first unit again")
			Expect(apply(ctx, key, set("kPa"))).To(Succeed())
			Expect(seen).To(Equal([]labels{
				{key: {Old: "psi", New: "bar"}},
				{key: {Old: "bar"}},
				{key: {New: "kPa"}},
			}))
		})

		It("Should call the hook for the only unit that samples have", func(
			ctx SpecContext,
		) {
			key := create(ctx, nil)
			// A writer in psi leaves the new samples of the channel without a unit.
			Expect(add(ctx, texts{key: "psi"})).To(Succeed())
			seen = nil
			Expect(apply(ctx, key, labelOf(firstPSI, "bar"))).To(Succeed())
			Expect(seen).To(Equal([]labels{{key: {Old: "psi", New: "bar"}}}))
		})

		It("Should not call the hook for a unit after the first", func(
			ctx SpecContext,
		) {
			key := create(ctx, nil)
			Expect(add(ctx, texts{key: "psi"})).To(Succeed())
			seen = nil
			By("Labeling the new samples")
			Expect(apply(ctx, key, label("bar"))).To(Succeed())
			By("Correcting a unit that the new samples do not have")
			Expect(apply(ctx, key, labelOf(firstPSI, "kPa"))).To(Succeed())
			By("Adding the unit of a writer")
			Expect(add(ctx, texts{key: "V"})).To(Succeed())
			Expect(seen).To(BeEmpty())
		})

		It("Should not call the hook for a unit after psi, then none", func(
			ctx SpecContext,
		) {
			ch := channel.Channel{
				Name:     UniqueChannelName(),
				DataType: telem.Float32T,
				Unit:     1,
				Units:    units{0: "psi", 1: ""},
			}
			Create(ctx, db, svc, &ch)
			Expect(apply(ctx, ch.Key(), set("bar"))).To(Succeed())
			Expect(retrieveChannel(ctx, svc, db, ch.Key()).UnitText()).To(Equal("bar"))
			Expect(seen).To(BeEmpty())
		})

		It("Should not call the hook for an edit that gives no unit", func(
			ctx SpecContext,
		) {
			key := create(ctx, nil)
			Expect(apply(ctx, key, set(" "), label(""), channel.NewSetAction(
				channel.SetPayload{Path: []string{"description"}, Value: "d"},
			))).To(Succeed())
			Expect(add(ctx, texts{key: ""})).To(Succeed())
			Expect(seen).To(BeEmpty())
		})

		DescribeTable("Should store no unit when the hook fails", func(
			ctx SpecContext,
			change func(context.Context, channel.Key) error,
		) {
			key := create(ctx, nil)
			hookErr = errors.New("hook failed")
			Expect(change(ctx, key)).To(MatchError(hookErr))
			Expect(retrieveChannel(ctx, svc, db, key).Units).To(BeEmpty())
		},
			Entry("for a set", func(ctx context.Context, key channel.Key) error {
				return apply(ctx, key, set("psi"))
			}),
			Entry("for a unit of a writer", func(
				ctx context.Context, key channel.Key,
			) error {
				return add(ctx, texts{key: "psi"})
			}),
		)

		It(
			"Should return the unit of each channel that has one",
			func(ctx SpecContext) {
				none := create(ctx, nil)
				old := create(ctx, units{0: "psi"})
				// A writer in bar leaves the new samples of the channel without a unit.
				written := create(ctx, nil)
				Expect(add(ctx, texts{written: "bar"})).To(Succeed())
				cleared := create(ctx, units{0: ""})
				both := create(ctx, units{0: "V"})
				Expect(add(ctx, texts{both: "mV"})).To(Succeed())
				missing := channel.Key(1<<20 | 999_999)
				expected := texts{old: "psi", written: "bar", both: "V"}
				Expect(
					svc.UnitTexts(ctx, db, none, old, written, cleared, both, missing),
				).
					To(Equal(expected))
				all := MustSucceed(svc.AllUnitTexts(ctx, db))
				for key, text := range expected {
					Expect(all).To(HaveKeyWithValue(key, text))
				}
				Expect(all).ToNot(HaveKey(none))
				Expect(all).ToNot(HaveKey(cleared))
			},
		)

		It("Should return the same unit after a writer adds another one", func(
			ctx SpecContext,
		) {
			// A person emptied the label of the first unit.
			key := create(ctx, units{0: "", laterBar: "bar"})
			Expect(add(ctx, texts{key: "kPa"})).To(Succeed())
			Expect(svc.UnitTexts(ctx, db, key)).To(Equal(texts{key: "bar"}))
		})
	})
})
