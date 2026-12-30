// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v11_test

import (
	"math"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	channel "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v0"
	v10 "github.com/synnaxlabs/synnax/pkg/service/lineplot/versions/v10"
	v11 "github.com/synnaxlabs/synnax/pkg/service/lineplot/versions/v11"
	rangerv1 "github.com/synnaxlabs/synnax/pkg/service/ranger/versions/v1"
	rangerv4 "github.com/synnaxlabs/synnax/pkg/service/ranger/versions/v4"
	text "github.com/synnaxlabs/synnax/pkg/service/text/versions/v0"
	spatial "github.com/synnaxlabs/x/spatial/versions/v0"
	telem "github.com/synnaxlabs/x/telem/versions/v0"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	xtext "github.com/synnaxlabs/x/text/versions/v0"
)

var _ = Describe("Migration", func() {
	It(
		"Should keep each range and axis with no T0, color, or time mode",
		func(ctx SpecContext) {
			db := DeferClose(gorp.Wrap(memkv.New()))
			StartRun(db.Run)
			MustOpen(
				gorp.OpenTable(ctx, gorp.TableConfig[v10.Key, *v10.LinePlot]{DB: db}),
			)
			rng := uuid.New()
			window := telem.Window{Variant: telem.DynamicWindow{TimeSpan: telem.Second}}
			old := v10.LinePlot{
				Key:  uuid.New(),
				Name: "Plot",
				Ranges: []rangerv1.Ref{
					{Variant: rangerv1.KeyRef{Key: rng}},
					{Variant: rangerv1.WindowRef{Window: window}},
				},
				Axes: v10.Axes{X1: v10.Axis{Key: v10.AxisKeyX1, Label: "Time"}},
			}
			Expect(gorp.NewCreate[v10.Key, *v10.LinePlot]().
				Entry(&old).
				Exec(ctx, db)).To(Succeed())
			Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
				DB:         db,
				Namespace:  "LinePlot",
				Migrations: []gorp.Migration{v11.Migration},
			})).To(Succeed())
			var stored v11.LinePlot
			Expect(gorp.BindValue(gorp.NewRetrieve[v11.Key, *v11.LinePlot]().
				Where(gorp.MatchKeys[v11.Key, *v11.LinePlot](old.Key)), &stored).
				Exec(ctx, db)).To(Succeed())
			Expect(stored.Ranges).To(Equal([]rangerv4.Ref{
				{Variant: rangerv4.KeyRef{Key: rng}},
				{Variant: rangerv4.WindowRef{Window: window}},
			}))
			Expect(stored.Axes.X1.Label).To(Equal("Time"))
			Expect(stored.Axes.X1.Kind).To(Equal(absolute))
			Expect(stored.Channels.X1).To(BeNil())
		},
	)

	It("Should give text the size and weight of its level", func(ctx SpecContext) {
		lp := MustSucceed(v11.MigrateLinePlot(ctx, v10.LinePlot{
			Title: v10.Title{Level: xtext.LevelH2, Visible: true},
			Axes: v10.Axes{
				X1: v10.Axis{LabelLevel: xtext.LevelH5},
				Y1: v10.Axis{LabelLevel: xtext.LevelSmall},
				Y2: v10.Axis{LabelLevel: "huge"},
				Y4: v10.Axis{LabelLevel: xtext.LevelTiny},
			},
		}))
		fixed := func(size uint8, weight uint16) text.Ref {
			return text.Ref{Variant: text.FixedRef{Size: size, Weight: weight}}
		}
		Expect(lp.Title).To(Equal(v11.Title{TextStyle: fixed(27, 500), Visible: true}))
		Expect(lp.Axes.X1.LabelStyle).To(Equal(fixed(14, 450)))
		Expect(lp.Axes.X1.LabelColor).To(BeNil())
		Expect(lp.Axes.Y1.LabelStyle).To(Equal(fixed(12, 400)))
		By("Drawing a level that is not valid as a paragraph, as v0.62 did")
		Expect(lp.Axes.Y2.LabelStyle).To(Equal(fixed(13, 400)))
		Expect(lp.Axes.Y4.LabelStyle).To(Equal(fixed(11, 400)))
	})

	It("Should drop x2 and its lines and rules", func(ctx SpecContext) {
		key := uuid.New()
		lp := MustSucceed(v11.MigrateLinePlot(ctx, v10.LinePlot{
			Key:      key,
			Channels: v10.Channels{X1: 3, X2: 4, Y1: []channel.Key{5}},
			Lines: []v10.Line{
				{Key: "x1", YAxis: v10.YAxisKeyY1, YChannel: 5, XChannel: 3},
				{Key: "x2", YAxis: v10.YAxisKeyY1, YChannel: 5, XChannel: 4},
			},
			Rules: []v10.Rule{
				{Key: "on-x2", Axis: v10.AxisKeyX2},
				{Key: "on-y1", Axis: v10.AxisKeyY1},
			},
		}))
		Expect(lp.Channels.X1).To(HaveValue(Equal(channel.Key(3))))
		Expect(lp.Lines).To(HaveLen(1))
		Expect(lp.Lines[0].Key).To(Equal(
			v11.LineKey(key, v11.YAxisKeyY1, 5, new(channel.Key(3))),
		))
		Expect(lp.Rules).To(HaveLen(1))
		Expect(lp.Rules[0].Key).To(Equal("on-y1"))
	})

	DescribeTable("Should give x1 a kind from its tick type",
		func(ctx SpecContext, tick *v10.TickType, want v11.XAxisKind) {
			a := MustSucceed(v11.MigrateAxes(ctx, v10.Axes{X1: v10.Axis{Type: tick}}))
			Expect(a.X1.Kind).To(Equal(want))
		},
		Entry("value for linear", new(v10.TickTypeLinear), v11.XAxisKind{
			Variant: v11.ValueXAxisKind{},
		}),
		Entry("absolute time for time", new(v10.TickTypeTime), absolute),
		Entry("absolute time for no type", nil, absolute),
	)

	It("Should drop a repeated range reference", func(ctx SpecContext) {
		rng := uuid.New()
		window := telem.Window{Variant: telem.DynamicWindow{TimeSpan: telem.Second}}
		key := rangerv1.Ref{Variant: rangerv1.KeyRef{Key: rng}}
		win := rangerv1.Ref{Variant: rangerv1.WindowRef{Window: window}}
		lp := MustSucceed(v11.MigrateLinePlot(ctx, v10.LinePlot{
			Ranges: []rangerv1.Ref{key, win, key, win},
		}))
		Expect(lp.Ranges).To(Equal([]rangerv4.Ref{
			{Variant: rangerv4.KeyRef{Key: rng}},
			{Variant: rangerv4.WindowRef{Window: window}},
		}))
	})

	It("Should reject a plot with a range reference with no variant", func(
		ctx SpecContext,
	) {
		Expect(v11.MigrateLinePlot(ctx, v10.LinePlot{
			Ranges: []rangerv1.Ref{{}},
		})).Error().To(MatchError(ContainSubstring("unknown range reference variant")))
	})

	It("Should reject a range reference with no variant", func(ctx SpecContext) {
		Expect(rangerv4.MigrateRef(ctx, rangerv1.Ref{})).Error().
			To(MatchError(ContainSubstring("unknown range reference variant")))
	})
})

var absolute = v11.XAxisKind{Variant: v11.TimeXAxisKind{Mode: v11.TimeModeAbsolute}}

var _ = Describe("MigrateAxes", func() {
	DescribeTable("Should keep bounds only where a manual edge gives them meaning",
		func(
			ctx SpecContext,
			bounds spatial.Bounds,
			manual v10.ManualBounds,
			want *spatial.ClosedBounds,
			wantManual v11.ManualBounds,
		) {
			a := MustSucceed(v11.MigrateAxes(ctx, v10.Axes{X1: v10.Axis{
				Bounds:       bounds,
				ManualBounds: manual,
			}}))
			Expect(a.X1.Bounds).To(Equal(want))
			Expect(a.X1.ManualBounds).To(Equal(wantManual))
		},
		Entry(
			"dropping the bounds of an auto axis",
			spatial.Bounds{
				Lower: 0,
				Upper: 0,
			},
			v10.ManualBounds{},
			nil,
			v11.ManualBounds{},
		),
		Entry("keeping two manual edges in order",
			spatial.Bounds{Lower: -1, Upper: 1},
			v10.ManualBounds{Lower: true, Upper: true},
			&spatial.ClosedBounds{Lower: -1, Upper: 1},
			v11.ManualBounds{Lower: true, Upper: true}),
		Entry("swapping two reversed manual edges",
			spatial.Bounds{Lower: 4, Upper: -4},
			v10.ManualBounds{Lower: true, Upper: true},
			&spatial.ClosedBounds{Lower: -4, Upper: 4},
			v11.ManualBounds{Lower: true, Upper: true}),
		Entry("returning two equal manual edges to auto",
			spatial.Bounds{Lower: 3, Upper: 3},
			v10.ManualBounds{Lower: true, Upper: true},
			nil,
			v11.ManualBounds{}),
		Entry("moving the auto upper above a manual lower",
			spatial.Bounds{Lower: 5, Upper: 0},
			v10.ManualBounds{Lower: true},
			&spatial.ClosedBounds{Lower: 5, Upper: 6},
			v11.ManualBounds{Lower: true}),
		Entry("moving the auto upper above a manual timestamp lower",
			spatial.Bounds{Lower: 1.7e18, Upper: 0},
			v10.ManualBounds{Lower: true},
			&spatial.ClosedBounds{Lower: 1.7e18, Upper: 1.7e18 + 1.7e18*0x1p-51},
			v11.ManualBounds{Lower: true}),
		Entry("moving the auto lower below a manual upper",
			spatial.Bounds{Lower: 0, Upper: -2},
			v10.ManualBounds{Upper: true},
			&spatial.ClosedBounds{Lower: -3, Upper: -2},
			v11.ManualBounds{Upper: true}),
	)

	DescribeTable("Should raise a tick spacing below the least of its axis",
		func(ctx SpecContext, old, wantX, wantY float64) {
			axis := v10.Axis{TickSpacing: old}
			a := MustSucceed(v11.MigrateAxes(ctx, v10.Axes{
				X1: axis, Y1: axis, Y2: axis, Y3: axis, Y4: axis,
			}))
			Expect(a.X1.TickSpacing).To(Equal(wantX))
			for _, y := range []v11.YAxis{a.Y1, a.Y2, a.Y3, a.Y4} {
				Expect(y.TickSpacing).To(Equal(wantY))
			}
		},
		Entry("raising a zero", 0.0, 50.0, 15.0),
		Entry("raising a negative value", -5.0, 50.0, 15.0),
		Entry("raising a value below both", 14.9, 50.0, 15.0),
		Entry("raising only x between the two", 30.0, 50.0, 30.0),
		Entry("raising NaN", math.NaN(), 50.0, 15.0),
		Entry("raising an infinite value", math.Inf(1), 50.0, 15.0),
		Entry("keeping a value above both", 300.0, 300.0, 300.0),
	)
})
