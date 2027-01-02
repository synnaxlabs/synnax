// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package lineplot_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	. "github.com/synnaxlabs/synnax/pkg/service/actions/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	. "github.com/synnaxlabs/synnax/pkg/service/imex/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/lineplot"
	"github.com/synnaxlabs/x/defaults"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/spatial"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Units", func() {
	type labels = map[channel.Key]channel.UnitChange

	// createIn returns a channel of data type dt in unit, or with none for empty text.
	createIn := func(ctx context.Context, unit string, dt telem.DataType) channel.Key {
		GinkgoHelper()
		ch := channel.Channel{
			Name:     channeltestutil.UniqueChannelName(),
			DataType: dt,
			Virtual:  true,
		}
		if unit != "" {
			ch.Units = map[channel.UnitKey]string{channel.UnlabeledUnit: unit}
		}
		channeltestutil.Create(ctx, db, channelSvc, &ch)
		return ch.Key()
	}
	createChannel := func(ctx context.Context, unit string) channel.Key {
		GinkgoHelper()
		return createIn(ctx, unit, telem.Float64T)
	}
	// createWith stores a plot whose y1 axis draws channels in unit, with a limit and a
	// rule, after change.
	createWith := func(
		ctx context.Context,
		unit string,
		change func(*lineplot.LinePlot),
		channels ...channel.Key,
	) lineplot.LinePlot {
		GinkgoHelper()
		plot := defaults.Fill(lineplot.LinePlot{
			Project:  &proj.Key,
			Name:     uuid.New().String(),
			Channels: lineplot.Channels{Y1: channels},
			Rules: []lineplot.Rule{{
				Key: "limit", Axis: lineplot.AxisKeyY1, Position: 750, Units: "psi",
			}},
		})
		plot.Axes.Y1.Units = unit
		plot.Axes.Y1.Bounds = &spatial.ClosedBounds{Lower: 0, Upper: 800}
		plot.Axes.Y1.ManualBounds = lineplot.ManualBounds{Upper: true}
		change(&plot)
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &plot)
		})).To(Succeed())
		return plot
	}
	create := func(
		ctx context.Context,
		unit string,
		channels ...channel.Key,
	) lineplot.LinePlot {
		GinkgoHelper()
		return createWith(ctx, unit, func(*lineplot.LinePlot) {}, channels...)
	}
	stored := func(ctx context.Context, key lineplot.Key) lineplot.LinePlot {
		GinkgoHelper()
		var plot lineplot.LinePlot
		Expect(svc.NewRetrieve().
			Where(lineplot.MatchKeys(key)).
			Entry(&plot).
			Exec(ctx, db)).To(Succeed())
		return plot
	}
	adopt := func(ctx context.Context, given labels) error {
		return db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.ChangeUnits(ctx, tx, given, nil)
		})
	}

	It("Should change only the unit of an axis whose channel gets another label", func(
		ctx SpecContext,
	) {
		key := createChannel(ctx, "bar")
		plot := create(ctx, "psi", key)
		rec := &Recorder[lineplot.Key, lineplot.Action]{}
		DeferCleanup(svc.OnAction(rec.Record))
		Expect(adopt(ctx, labels{key: {Old: "psi", New: "bar"}})).To(Succeed())
		expected := plot
		expected.Axes.Y1.Units = "bar"
		Expect(stored(ctx, plot.Key)).To(Equal(expected))
		seen := rec.Snapshot()
		Expect(seen).To(HaveLen(1))
		Expect(seen[0].Key).To(Equal(plot.Key))
		Expect(seen[0].Actions).To(HaveExactElements(lineplot.NewSetAxisUnitsAction(
			lineplot.SetAxisUnitsPayload{Key: lineplot.AxisKeyY1, Units: "bar"},
		)))
	})

	DescribeTable("Should follow the label of the channel that gives an axis its unit",
		func(ctx SpecContext, units string, label channel.UnitChange, expected string) {
			key := createChannel(ctx, label.New)
			plot := create(ctx, units, key)
			Expect(adopt(ctx, labels{key: label})).To(Succeed())
			Expect(stored(ctx, plot.Key).Axes.Y1.Units).To(Equal(expected))
		},
		Entry("to no unit when nobody knows it",
			"psi", channel.UnitChange{Old: "psi"}, ""),
		Entry("but keep a unit that a person picked",
			"kPa", channel.UnitChange{Old: "psi", New: "bar"}, "kPa"),
		Entry("but stay on Auto",
			"", channel.UnitChange{Old: "psi", New: "bar"}, ""),
		Entry("but not for a first unit",
			"psi", channel.UnitChange{New: "bar"}, "psi"),
	)

	DescribeTable("Should give a first unit only to an axis with a number",
		func(ctx SpecContext, change func(*lineplot.LinePlot), expected string) {
			key := createChannel(ctx, "psi")
			plot := createWith(ctx, "", change, key, createChannel(ctx, "bar"))
			Expect(adopt(ctx, labels{key: {New: "psi"}})).To(Succeed())
			plot.Axes.Y1.Units = expected
			Expect(stored(ctx, plot.Key)).To(Equal(plot))
		},
		Entry("for a limit", func(p *lineplot.LinePlot) { p.Rules = nil }, "psi"),
		Entry("for a rule", func(p *lineplot.LinePlot) {
			p.Axes.Y1.ManualBounds = lineplot.ManualBounds{}
		}, "psi"),
		Entry("but not with neither", func(p *lineplot.LinePlot) {
			p.Rules = nil
			p.Axes.Y1.ManualBounds = lineplot.ManualBounds{}
		}, ""),
	)

	It("Should keep an axis with no unit for a first label of older samples", func(
		ctx SpecContext,
	) {
		older := createChannel(ctx, "")
		plot := create(ctx, "", older, createChannel(ctx, "bar"))
		Expect(adopt(ctx, labels{older: {New: "kPa"}})).To(Succeed())
		Expect(stored(ctx, plot.Key)).To(Equal(plot))
	})

	Describe("ChangeUnits for a move", func() {
		keep := func(ctx context.Context, key channel.Key) {
			GinkgoHelper()
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.ChangeUnits(
					ctx,
					tx,
					labels{key: {Moved: true, Old: "psi", New: "bar"}},
					nil,
				)
			})).To(Succeed())
		}

		DescribeTable("Should give an axis with a number the unit that its channel had",
			func(ctx SpecContext, change func(*lineplot.LinePlot), expected string) {
				key := createChannel(ctx, "bar")
				plot := createWith(ctx, "", change, key)
				keep(ctx, key)
				plot.Axes.Y1.Units = expected
				Expect(stored(ctx, plot.Key)).To(Equal(plot))
			},
			Entry("for a limit and a rule", func(*lineplot.LinePlot) {}, "psi"),
			Entry("for a limit", func(p *lineplot.LinePlot) { p.Rules = nil }, "psi"),
			Entry("for a lower limit", func(p *lineplot.LinePlot) {
				p.Rules = nil
				p.Axes.Y1.ManualBounds = lineplot.ManualBounds{Lower: true}
			}, "psi"),
			Entry("for a rule", func(p *lineplot.LinePlot) {
				p.Axes.Y1.ManualBounds = lineplot.ManualBounds{}
			}, "psi"),
			Entry("but not with neither", func(p *lineplot.LinePlot) {
				p.Rules = nil
				p.Axes.Y1.ManualBounds = lineplot.ManualBounds{}
			}, ""),
			Entry("but not for a rule of another axis", func(p *lineplot.LinePlot) {
				p.Rules[0].Axis = lineplot.AxisKeyY2
				p.Axes.Y1.ManualBounds = lineplot.ManualBounds{}
			}, ""),
			Entry("but not in place of its own", func(p *lineplot.LinePlot) {
				p.Axes.Y1.Units = "kPa"
			}, "kPa"),
			Entry("in place of a text that names no unit", func(p *lineplot.LinePlot) {
				p.Axes.Y1.Units = "gauge"
			}, "psi"),
		)

		It("Should give an axis the unit of its first channel with one", func(
			ctx SpecContext,
		) {
			none := createChannel(ctx, "")
			moved, last := createChannel(ctx, "bar"), createChannel(ctx, "V")
			plot := create(ctx, "", none, moved, last)
			keep(ctx, moved)
			Expect(stored(ctx, plot.Key).Axes.Y1.Units).To(Equal("psi"))
		})

		It("Should give an axis the old unit of a channel that has none now", func(
			ctx SpecContext,
		) {
			moved, last := createChannel(ctx, ""), createChannel(ctx, "V")
			plot := create(ctx, "", moved, last)
			keep(ctx, moved)
			Expect(stored(ctx, plot.Key).Axes.Y1.Units).To(Equal("psi"))
		})

		It("Should leave an axis whose unit another channel gives", func(
			ctx SpecContext,
		) {
			first, moved := createChannel(ctx, "V"), createChannel(ctx, "bar")
			plot := create(ctx, "", first, moved)
			keep(ctx, moved)
			Expect(stored(ctx, plot.Key)).To(Equal(plot))
		})
	})

	It("Should name in a file the unit that the axis shows", func(ctx SpecContext) {
		text, left := createIn(ctx, "psi", telem.StringT), createChannel(ctx, "psi")
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			_, err := channelSvc.NewWriter(tx).Apply(ctx, left,
				channel.NewSetUnitAction(channel.SetUnitPayload{}))
			return err
		})).To(Succeed())
		plot := create(ctx, "", text, left, createChannel(ctx, "bar"))
		env := WireRoundTrip(
			MustSucceed(svc.Export(ctx, db, lineplot.ResourceID(plot.Key))),
		)
		file := MustSucceed(env.Decode[lineplot.LinePlot]())
		Expect(file.Axes.Y1.Units).To(Equal("bar"))
	})

	It("Should follow the first channel with a unit", func(ctx SpecContext) {
		none := createChannel(ctx, "")
		text := createIn(ctx, "psi", telem.StringT)
		fixed := createChannel(ctx, "bar")
		last := createChannel(ctx, "psi")
		plot := create(ctx, "psi", none, text, fixed, last)
		Expect(adopt(ctx, labels{fixed: {Old: "psi", New: "bar"}})).To(Succeed())
		Expect(stored(ctx, plot.Key).Axes.Y1.Units).To(Equal("bar"))
	})

	DescribeTable("Should keep the unit of an axis that an earlier channel gives",
		func(ctx SpecContext, earlier, expected string) {
			first, fixed := createChannel(ctx, earlier), createChannel(ctx, "bar")
			plot := create(ctx, "psi", first, fixed)
			Expect(adopt(ctx, labels{fixed: {Old: "psi", New: "bar"}})).To(Succeed())
			plot.Axes.Y1.Units = expected
			Expect(stored(ctx, plot.Key)).To(Equal(plot))
		},
		Entry("in the same unit", "psi", "psi"),
		Entry("in one that converts", "kPa", "psi"),
		Entry("but not in one of another quantity", "V", "bar"),
	)

	It("Should keep the unit of an axis for a label of older samples", func(
		ctx SpecContext,
	) {
		fixed := createChannel(ctx, "")
		plot := create(ctx, "psi", fixed, createChannel(ctx, "psi"))
		Expect(adopt(ctx, labels{fixed: {Old: "psi", New: "bar"}})).To(Succeed())
		Expect(stored(ctx, plot.Key)).To(Equal(plot))
	})

	DescribeTable("Should give the x axis the label of its channel",
		func(ctx SpecContext, dt telem.DataType, expected string) {
			x := createIn(ctx, "bar", dt)
			plot := defaults.Fill(lineplot.LinePlot{
				Project:  &proj.Key,
				Name:     uuid.New().String(),
				Channels: lineplot.Channels{X1: &x},
			})
			if dt != telem.TimestampT {
				plot = valued(plot)
			}
			plot.Axes.X1.Units = "psi"
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Create(ctx, &plot)
			})).To(Succeed())
			Expect(adopt(ctx, labels{x: {Old: "psi", New: "bar"}})).To(Succeed())
			Expect(stored(ctx, plot.Key).Axes.X1.Units).To(Equal(expected))
		},
		Entry("when it plots values", telem.Float64T, "bar"),
		Entry("but not when it plots time", telem.TimestampT, "psi"),
	)

	DescribeTable("Should keep the unit of the x axis only while it plots values",
		func(kind lineplot.XAxisKind, expected string) {
			x := channel.Key(1)
			plot := valued(lineplot.LinePlot{Channels: lineplot.Channels{X1: &x}})
			plot.Axes.X1.Units = "psi"
			next := channel.Key(2)
			plot = MustSucceed(lineplot.Reduce(plot, lineplot.NewSetXChannelAction(
				lineplot.SetXChannelPayload{Channel: &next, Kind: kind},
			)))
			Expect(plot.Axes.X1.Units).To(Equal(expected))
		},
		Entry("of another channel", xValue, "psi"),
		Entry("but not when it plots time",
			timeKind(lineplot.TimeModeAbsolute), ""),
	)

	It("Should leave a line plot that the caller keeps", func(ctx SpecContext) {
		key := createChannel(ctx, "bar")
		kept, other := create(ctx, "psi", key), create(ctx, "psi", key)
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.ChangeUnits(
				ctx,
				tx,
				labels{key: {Old: "psi", New: "bar"}},
				func(h gorp.Target) bool {
					return h == gorp.NewTarget("lineplot", kept.Key)
				},
			)
		})).To(Succeed())
		Expect(stored(ctx, kept.Key)).To(Equal(kept))
		Expect(stored(ctx, other.Key).Axes.Y1.Units).To(Equal("bar"))
	})

	It("Should change nothing when its transaction fails", func(ctx SpecContext) {
		key := createChannel(ctx, "bar")
		plot := create(ctx, "psi", key)
		rec := &Recorder[lineplot.Key, lineplot.Action]{}
		DeferCleanup(svc.OnAction(rec.Record))
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			if err := svc.ChangeUnits(
				ctx, tx, labels{key: {Old: "psi", New: "bar"}}, nil,
			); err != nil {
				return err
			}
			return errors.New("the label failed")
		})).To(MatchError("the label failed"))
		Expect(stored(ctx, plot.Key)).To(Equal(plot))
		Expect(rec.Snapshot()).To(BeEmpty())
	})
})
