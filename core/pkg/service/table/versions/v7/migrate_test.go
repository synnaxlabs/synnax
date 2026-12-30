// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v7_test

import (
	"math"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	servicecolor "github.com/synnaxlabs/synnax/pkg/service/color/versions/v0"
	v6 "github.com/synnaxlabs/synnax/pkg/service/table/versions/v6"
	v7 "github.com/synnaxlabs/synnax/pkg/service/table/versions/v7"
	servicetext "github.com/synnaxlabs/synnax/pkg/service/text/versions/v0"
	color "github.com/synnaxlabs/x/color/versions/v2"
	colorv3 "github.com/synnaxlabs/x/color/versions/v3"
	"github.com/synnaxlabs/x/defaults"
	notation "github.com/synnaxlabs/x/notation/versions/v0"
	spatial "github.com/synnaxlabs/x/spatial/versions/v0"
	telem "github.com/synnaxlabs/x/telem/versions/v0"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	text "github.com/synnaxlabs/x/text/versions/v0"
)

var _ = Describe("MigrateCellConfig", func() {
	c := color.Color{R: 1, G: 2, A: 128}
	fixed := &servicecolor.Ref{Variant: servicecolor.FixedRef{Value: c}}
	noBands := colorv3.Scale{Bands: []colorv3.Band{}}
	var sparkline v7.Sparkline
	sparkline.SetDefaults()
	style := func(size uint8, weight uint16) servicetext.Ref {
		return servicetext.Ref{
			Variant: servicetext.FixedRef{Size: size, Weight: weight},
		}
	}
	DescribeTable("Should store each cell color as a fixed color",
		func(ctx SpecContext, old v6.CellConfig, expected v7.CellConfig) {
			Expect(v7.MigrateCellConfig(ctx, old)).To(Equal(expected))
		},
		Entry("text with colors",
			v6.CellConfig{Variant: v6.TextCellConfig{
				Value:     "Pressure",
				Level:     text.LevelH1,
				Weight:    250,
				FillColor: &c,
				TextColor: &c,
			}},
			v7.CellConfig{Variant: v7.TextCellConfig{
				Value: "Pressure", TextColor: fixed, TextStyle: style(33, 250),
			}},
		),
		Entry("value with colors",
			v6.CellConfig{Variant: v6.ValueCellConfig{
				Channel:          1,
				RollingAverage:   4,
				Precision:        new(int32(3)),
				Notation:         notation.NotationScientific,
				Level:            text.LevelH2,
				Units:            "psi",
				FillColor:        &c,
				TextColor:        &c,
				StalenessColor:   &c,
				StalenessTimeout: 5,
			}},
			v7.CellConfig{Variant: v7.ReadoutCellConfig{
				Channel:          1,
				RollingAverage:   4,
				Precision:        new(uint8(3)),
				Notation:         notation.NotationScientific,
				StalenessTimeout: 30 * telem.Second,
				Units:            "psi",
				Redline:          noBands,
				TextColor:        fixed,
				TextStyle:        style(27, 400),
				Sparkline:        sparkline,
			}},
		),
		Entry("value with bands",
			v6.CellConfig{Variant: v6.ValueCellConfig{
				FillColor:        &c,
				TextColor:        &c,
				StalenessTimeout: 5,
				Redline: color.Scale{Bands: []color.Band{
					{Key: "b", Threshold: 7, Color: c},
				}},
			}},
			v7.CellConfig{Variant: v7.ReadoutCellConfig{
				RollingAverage:   1,
				StalenessTimeout: 30 * telem.Second,
				TextColor:        fixed,
				Redline: colorv3.Scale{Bands: []colorv3.Band{
					{Key: "b", Threshold: 7, Color: c},
				}},
				TextStyle: style(13, 400),
				Sparkline: sparkline,
			}},
		),
		Entry("text with absent colors",
			v6.CellConfig{Variant: v6.TextCellConfig{Value: "Pressure"}},
			v7.CellConfig{Variant: v7.TextCellConfig{
				Value: "Pressure", TextStyle: style(13, 400),
			}},
		),
		Entry("value with absent colors",
			v6.CellConfig{Variant: v6.ValueCellConfig{Channel: 1, StalenessTimeout: 5}},
			v7.CellConfig{Variant: v7.ReadoutCellConfig{
				Channel:          1,
				RollingAverage:   1,
				StalenessTimeout: 30 * telem.Second,
				Redline:          noBands,
				TextStyle:        style(13, 400),
				Sparkline:        sparkline,
			}},
		),
	)
	DescribeTable("Should store the level and the weight of a text as they drew",
		func(
			ctx SpecContext,
			level text.Level,
			weight float64,
			expected servicetext.Ref,
		) {
			got := MustSucceed(v7.MigrateCellConfig(ctx, v6.CellConfig{
				Variant: v6.TextCellConfig{Level: level, Weight: weight},
			}))
			Expect(got.Variant).To(Equal(v7.TextCellConfig{TextStyle: expected}))
		},
		Entry("h1", text.LevelH1, 400.0, style(33, 400)),
		Entry("h2", text.LevelH2, 500.0, style(27, 500)),
		Entry("h3", text.LevelH3, 600.0, style(21, 600)),
		Entry("h4", text.LevelH4, 700.0, style(16, 700)),
		Entry("h5", text.LevelH5, 400.0, style(14, 400)),
		Entry("p", text.LevelP, 400.0, style(13, 400)),
		Entry("small", text.LevelSmall, 400.0, style(12, 400)),
		Entry("tiny", text.LevelTiny, 400.0, style(11, 400)),
		Entry("a level that is not valid", text.Level("h9"), 600.0, style(13, 600)),
		Entry("the least weight", text.LevelH5, 1.0, style(14, 1)),
		Entry("the largest weight", text.LevelH5, 1000.0, style(14, 1000)),
		Entry("a fraction of a weight", text.LevelH5, 449.6, style(14, 450)),
		Entry("no weight", text.LevelH5, 0.0, style(14, 400)),
		Entry("a weight that is too large", text.LevelH5, 1e6, style(14, 400)),
		Entry("NaN", text.LevelH5, math.NaN(), style(14, 400)),
	)
	DescribeTable("Should store the level of a value with the weight that it drew in",
		func(ctx SpecContext, level text.Level, expected servicetext.Ref) {
			got := MustSucceed(v7.MigrateCellConfig(ctx, v6.CellConfig{
				Variant: v6.ValueCellConfig{Level: level},
			}))
			Expect(got.Variant).To(HaveField("TextStyle", Equal(expected)))
		},
		Entry("h1", text.LevelH1, style(33, 400)),
		Entry("h2", text.LevelH2, style(27, 400)),
		Entry("h3", text.LevelH3, style(21, 400)),
		Entry("h4", text.LevelH4, style(16, 400)),
		Entry("h5", text.LevelH5, style(14, 400)),
		Entry("p", text.LevelP, style(13, 400)),
		Entry("small", text.LevelSmall, style(12, 400)),
		Entry("tiny", text.LevelTiny, style(11, 400)),
		Entry("a level that is not valid", text.Level("h9"), style(13, 400)),
	)
	DescribeTable("Should store the staleness timeout in seconds as a span",
		func(ctx SpecContext, seconds float64, expected telem.TimeSpan) {
			c := MustSucceed(v7.MigrateCellConfig(ctx, v6.CellConfig{
				Variant: v6.ValueCellConfig{StalenessTimeout: seconds},
			}))
			v, ok := c.Variant.(v7.ReadoutCellConfig)
			Expect(ok).To(BeTrue())
			Expect(v.StalenessTimeout).To(Equal(expected))
		},
		Entry("the old default", 5.0, 30*telem.Second),
		Entry("whole", 4.0, 4*telem.Second),
		Entry("just over the old default", 5.1, 5100*telem.Millisecond),
		Entry("fraction", 1.5, 1500*telem.Millisecond),
		Entry("sub-nanosecond fraction", 2.0000000004, 2*telem.Second),
		Entry("one second", 1.0, telem.Second),
		Entry("below a second", 0.5, telem.Second),
		Entry("zero", 0.0, 30*telem.Second),
		Entry("negative", -2.0, 30*telem.Second),
		Entry("NaN", math.NaN(), 30*telem.Second),
		Entry("too large", 1e12, telem.TimeSpan(1<<53-1)),
		Entry("infinite", math.Inf(1), telem.TimeSpan(1<<53-1)),
	)
	DescribeTable("Should clamp the rolling average to 1 through 65535",
		func(ctx SpecContext, old int32, expected uint16) {
			c := MustSucceed(v7.MigrateCellConfig(ctx, v6.CellConfig{
				Variant: v6.ValueCellConfig{RollingAverage: old},
			}))
			v, ok := c.Variant.(v7.ReadoutCellConfig)
			Expect(ok).To(BeTrue())
			Expect(v.RollingAverage).To(Equal(expected))
		},
		Entry("negative", int32(-3), uint16(1)),
		Entry("zero", int32(0), uint16(1)),
		Entry("one", int32(1), uint16(1)),
		Entry("in range", int32(10), uint16(10)),
		Entry("too large", int32(math.MaxInt32), uint16(math.MaxUint16)),
	)
	DescribeTable("Should clamp the precision to 0 through 17",
		func(ctx SpecContext, old *int32, expected *uint8) {
			c := MustSucceed(v7.MigrateCellConfig(ctx, v6.CellConfig{
				Variant: v6.ValueCellConfig{Precision: old},
			}))
			v, ok := c.Variant.(v7.ReadoutCellConfig)
			Expect(ok).To(BeTrue())
			Expect(v.Precision).To(Equal(expected))
		},
		Entry("absent", nil, nil),
		Entry("negative", new(int32(-1)), new(uint8(0))),
		Entry("zero", new(int32(0)), new(uint8(0))),
		Entry("in range", new(int32(4)), new(uint8(4))),
		Entry("maximum", new(int32(17)), new(uint8(17))),
		Entry("too large", new(int32(200)), new(uint8(17))),
	)
})

var _ = Describe("MigrateCell", func() {
	c := color.Color{R: 1, G: 2, A: 128}
	fixed := &servicecolor.Ref{Variant: servicecolor.FixedRef{Value: c}}
	bands := color.Scale{Bands: []color.Band{{Key: "b", Threshold: 7, Color: c}}}
	DescribeTable("Should move the fill from the config to the cell",
		func(
			ctx SpecContext,
			config v6.CellConfigVariant,
			expected *servicecolor.Ref,
		) {
			got := MustSucceed(v7.MigrateCell(ctx, v6.Cell{
				Key: "a", Config: defaults.Fill(v6.CellConfig{Variant: config}),
			}))
			Expect(got.Key).To(Equal("a"))
			Expect(got.FillColor).To(Equal(expected))
			Expect(got.Borders).To(BeZero())
			Expect(got.Validate()).To(Succeed())
		},
		Entry("text", v6.TextCellConfig{FillColor: &c}, fixed),
		Entry("text with no fill", v6.TextCellConfig{}, nil),
		Entry("value", v6.ValueCellConfig{FillColor: &c}, fixed),
		Entry("value with no fill", v6.ValueCellConfig{}, nil),
		Entry("value with a fill below its bands",
			v6.ValueCellConfig{FillColor: &c, Redline: bands}, nil,
		),
	)
	at := func(x spatial.XCenterLocation) *spatial.LocationXY {
		return &spatial.LocationXY{X: x, Y: spatial.YCenterLocationCenter}
	}
	DescribeTable("Should move the alignment from the config to the cell",
		func(
			ctx SpecContext,
			config v6.CellConfigVariant,
			expected *spatial.LocationXY,
		) {
			got := MustSucceed(v7.MigrateCell(ctx, v6.Cell{
				Key: "a", Config: defaults.Fill(v6.CellConfig{Variant: config}),
			}))
			Expect(got.Align).To(Equal(expected))
			Expect(got.Validate()).To(Succeed())
		},
		Entry("text at the start",
			v6.TextCellConfig{Align: v6.FlexAlignmentStart},
			at(spatial.XCenterLocationLeft),
		),
		Entry("text at the end",
			v6.TextCellConfig{Align: v6.FlexAlignmentEnd},
			at(spatial.XCenterLocationRight),
		),
		Entry("stretched text, which drew at the start",
			v6.TextCellConfig{Align: v6.FlexAlignmentStretch},
			at(spatial.XCenterLocationLeft),
		),
		Entry("text in the center",
			v6.TextCellConfig{Align: v6.FlexAlignmentCenter}, nil,
		),
		Entry("value", v6.ValueCellConfig{}, nil),
	)

	It("Should center text that stored no alignment", func(ctx SpecContext) {
		got := MustSucceed(v7.MigrateCell(ctx, v6.Cell{
			Key: "a", Config: v6.CellConfig{Variant: v6.TextCellConfig{}},
		}))
		Expect(got.Align).To(BeNil())
	})
})

var _ = Describe("Migration", func() {
	It("Should migrate the format, timeout, and bounds of a table that v0.62 stored",
		func(ctx SpecContext) {
			db := DeferClose(gorp.Wrap(memkv.New()))
			StartRun(db.Run)
			MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[v6.Key, *v6.Table]{DB: db}))
			c := func(r uint8) *color.Color { return &color.Color{R: r, A: 128} }
			old := v6.Table{
				Key:  uuid.New(),
				Name: "t",
				Rows: []v6.Row{{Key: "r", Cells: []v6.Cell{
					{Key: "text", Config: v6.CellConfig{Variant: v6.TextCellConfig{
						Value: "Pressure", FillColor: c(1), Align: v6.FlexAlignmentEnd,
					}}},
					{Key: "value", Config: v6.CellConfig{Variant: v6.ValueCellConfig{
						RollingAverage:   -1,
						Precision:        new(int32(200)),
						FillColor:        c(3),
						TextColor:        c(4),
						StalenessColor:   c(5),
						StalenessTimeout: 2.5,
						Redline: color.Scale{Bands: []color.Band{
							{Key: "b", Threshold: 7, Color: *c(6), Flashing: true},
						}},
					}}},
				}}},
				Columns: []v6.Column{{Key: "c0"}, {Key: "c1"}},
			}
			Expect(gorp.NewCreate[v6.Key, *v6.Table]().Entry(&old).Exec(ctx, db)).
				To(Succeed())
			MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[v7.Key, *v7.Table]{
				DB: db, Migrations: []gorp.Migration{v7.Migration},
			}))
			var got v7.Table
			Expect(gorp.BindValue(gorp.NewRetrieve[v7.Key, *v7.Table]().
				Where(gorp.MatchKeys[v7.Key, *v7.Table](old.Key)),
				&got).Exec(ctx, db)).To(Succeed())
			fixed := func(r uint8) *servicecolor.Ref {
				return &servicecolor.Ref{Variant: servicecolor.FixedRef{Value: *c(r)}}
			}
			Expect(got.Gridlines).To(Equal(v7.GridlinesAlways))
			cells := got.Rows[0].Cells
			Expect(cells).To(HaveLen(2))
			Expect(cells[0].Key).To(Equal("text"))
			text, ok := cells[0].Config.Variant.(v7.TextCellConfig)
			Expect(ok).To(BeTrue())
			Expect(text.Value).To(Equal("Pressure"))
			Expect(cells[0].FillColor).To(Equal(fixed(1)))
			Expect(cells[0].Align).To(Equal(&spatial.LocationXY{
				X: spatial.XCenterLocationRight, Y: spatial.YCenterLocationCenter,
			}))
			Expect(text.TextColor).To(BeNil())
			Expect(cells[1].Key).To(Equal("value"))
			value, ok := cells[1].Config.Variant.(v7.ReadoutCellConfig)
			Expect(ok).To(BeTrue())
			Expect(cells[1].FillColor).To(BeNil())
			Expect(cells[1].Align).To(BeNil())
			Expect(value.TextColor).To(Equal(fixed(4)))
			Expect(value.StalenessTimeout).To(Equal(2500 * telem.Millisecond))
			Expect(value.RollingAverage).To(Equal(uint16(1)))
			Expect(value.Precision).To(Equal(new(uint8(17))))
			Expect(value.Redline.Bands).To(Equal([]colorv3.Band{
				{Key: "b", Threshold: 7, Color: *c(6), Flashing: true, Normal: false},
			}))
			Expect(value.Sparkline.Visible).To(BeFalse())
			Expect(value.Sparkline.TimeSpan).To(Equal(2 * telem.Minute))
			Expect(value.Sparkline.Validate()).To(Succeed())
		},
	)
})
