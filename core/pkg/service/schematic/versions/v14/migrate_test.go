// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v14_test

import (
	"embed"
	"encoding/hex"
	"reflect"
	"slices"
	"strings"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	servicecolor "github.com/synnaxlabs/synnax/pkg/service/color/versions/v0"
	"github.com/synnaxlabs/synnax/pkg/service/enumeration"
	symbolv4 "github.com/synnaxlabs/synnax/pkg/service/schematic/symbol/versions/v4"
	symbol "github.com/synnaxlabs/synnax/pkg/service/schematic/symbol/versions/v5"
	v13 "github.com/synnaxlabs/synnax/pkg/service/schematic/versions/v13"
	v14 "github.com/synnaxlabs/synnax/pkg/service/schematic/versions/v14"
	servicetext "github.com/synnaxlabs/synnax/pkg/service/text/versions/v0"
	xcolor "github.com/synnaxlabs/x/color/versions/v2"
	"github.com/synnaxlabs/x/defaults"
	"github.com/synnaxlabs/x/encoding/orc"
	notation "github.com/synnaxlabs/x/notation/versions/v0"
	spatial "github.com/synnaxlabs/x/spatial/versions/v0"
	telem "github.com/synnaxlabs/x/telem/versions/v0"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	text "github.com/synnaxlabs/x/text/versions/v0"
)

//go:embed testdata/*.hex
var fixtures embed.FS

// loadWire returns the Orc payload stored as hex in testdata. v13_released.hex is a v13
// schematic with a select and a state indicator, encoded by the core/v0.62.0 codec.
// v13_released_custom.hex is a v13 schematic with a custom_actuator and a custom_static
// node that carry state overrides, stored by a core/v0.62.0 Core.
func loadWire(name string) []byte {
	GinkgoHelper()
	raw := MustSucceed(fixtures.ReadFile("testdata/" + name))
	return MustSucceed(hex.DecodeString(strings.ReplaceAll(string(raw), "\n", "")))
}

// fixedText returns the text style that has a size and a weight of its own.
func fixedText(size, weight int) servicetext.Ref {
	return servicetext.Ref{Variant: servicetext.FixedRef{
		Size:   uint8(size),
		Weight: uint16(weight),
	}}
}

// numeric sets each field of a numeric telemetry config.
var numeric = v13.NumericTelemConfig{
	Channel:        1,
	RollingAverage: 4,
	Precision:      new(uint8(3)),
	Notation:       notation.NotationScientific,
}

func shade(r uint8) *xcolor.Color { return &xcolor.Color{R: r, A: 255} }

func fixed(r uint8) *servicecolor.Ref {
	return &servicecolor.Ref{Variant: servicecolor.FixedRef{Value: *shade(r)}}
}

// migrate opens the v14 table on db, which runs the v13 to v14 migration with the
// interner of a real enumeration service.
func migrate(ctx SpecContext, db *gorp.DB) *enumeration.Service {
	GinkgoHelper()
	enums := MustOpen(enumeration.OpenService(ctx, enumeration.ServiceConfig{DB: db}))
	MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[v14.Key, *v14.Schematic]{
		DB: db,
		Migrations: []gorp.Migration{v14.NewMigration(v14.MigrationConfig{
			Intern: func(tx gorp.Tx) symbol.Intern {
				return enums.NewWriter(tx).NewInterner().Intern
			},
		})},
	}))
	return enums
}

var _ = Describe("Migration", func() {
	It("Should lift a schematic that v0.62 stored to v14", func(ctx SpecContext) {
		db := DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[v13.Key, *v13.Schematic]{DB: db}))
		old := v13.Schematic{
			Key:  uuid.New(),
			Name: "Engine",
			Nodes: []v13.Node{
				{Key: "box", Config: v13.NodeConfig{Variant: defaults.Fill(
					v13.BoxNodeConfig{StrokeColor: shade(1)},
				)}},
				{Key: "value", Config: v13.NodeConfig{Variant: defaults.Fill(
					v13.ValueNodeConfig{
						StrokeColor:      shade(2),
						TextColor:        shade(3),
						StalenessColor:   shade(4),
						StalenessTimeout: 3 * telem.Second,
					},
				)}},
			},
			Edges: []v13.Edge{{
				Key:    "pipe",
				Source: v13.Handle{Node: "box", Param: "top"},
				Target: v13.Handle{Node: "value", Param: "bottom"},
				Config: v13.EdgeConfig{Variant: v13.PipeEdgeConfig{
					SegmentedEdgeConfig: v13.SegmentedEdgeConfig{
						StrokeColor: shade(5),
						Segments:    []v13.Segment{},
						StrokeWidth: 3,
					},
				}},
			}},
		}
		Expect(gorp.NewCreate[v13.Key, *v13.Schematic]().Entry(&old).Exec(ctx, db)).
			To(Succeed())
		migrate(ctx, db)
		var got v14.Schematic
		Expect(gorp.BindValue(gorp.NewRetrieve[v14.Key, *v14.Schematic]().
			Where(gorp.MatchKeys[v14.Key, *v14.Schematic](old.Key)),
			&got).Exec(ctx, db)).To(Succeed())
		Expect(got.Name).To(Equal("Engine"))
		Expect(got.Nodes).To(HaveLen(2))
		box, ok := got.Nodes[0].Config.Variant.(v14.BoxNodeConfig)
		Expect(ok).To(BeTrue())
		Expect(box.StrokeColor).To(Equal(fixed(1)))
		Expect(box.FillColor).To(BeNil())
		value, ok := got.Nodes[1].Config.Variant.(v14.ReadoutNodeConfig)
		Expect(ok).To(BeTrue())
		Expect(value.StrokeColor).To(Equal(fixed(2)))
		Expect(value.TextColor).To(Equal(fixed(3)))
		Expect(value.FillColor).To(BeNil())
		Expect(value.StalenessTimeout).To(Equal(3 * telem.Second))
		Expect(got.Edges).To(HaveLen(1))
		pipe, ok := got.Edges[0].Config.Variant.(v14.PipeEdgeConfig)
		Expect(ok).To(BeTrue())
		Expect(pipe.StrokeColor).To(Equal(fixed(5)))
		Expect(pipe.StrokeWidth).To(BeEquivalentTo(3))
		Expect(got.Edges[0].Source).To(Equal(v14.Handle{Node: "box", Param: "top"}))
	})

	It("Should drop the looks that a stored symbol with no commands never draws", func(
		ctx SpecContext,
	) {
		db := DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[v13.Key, *v13.Schematic]{DB: db}))
		on := func(value float64) *symbol.Condition {
			return &symbol.Condition{Variant: symbol.EqualsCondition{
				State: "active", Values: []float64{value},
			}}
		}
		spec := symbol.Spec{
			Drawing: symbol.Drawing{Variant: symbol.SVGDrawing{Markup: "<svg/>"}},
			Looks:   []symbol.Look{{Key: "off", When: on(0)}, {Key: "on", When: on(1)}},
			Scale:   1,
		}
		static := symbol.Symbol{Key: uuid.New(), Name: "Static", Data: spec}
		valve := symbol.Symbol{
			Key:  uuid.New(),
			Name: "Valve",
			Data: symbol.Actuate(spec),
		}
		Expect(gorp.NewCreate[symbol.Key, *symbol.Symbol]().
			Entries(&[]*symbol.Symbol{&static, &valve}).Exec(ctx, db)).To(Succeed())
		migrate(ctx, db)
		looksOf := func(key symbol.Key) []symbol.Look {
			GinkgoHelper()
			var got symbol.Symbol
			Expect(gorp.BindValue(gorp.NewRetrieve[symbol.Key, *symbol.Symbol]().
				Where(gorp.MatchKeys[symbol.Key, *symbol.Symbol](key)),
				&got).Exec(ctx, db)).To(Succeed())
			return got.Data.Looks
		}
		Expect(looksOf(static.Key)).To(Equal([]symbol.Look{{Key: "off"}}))
		Expect(looksOf(valve.Key)).To(Equal(valve.Data.Looks))
		Expect(valve.Data.Looks).To(HaveLen(2))
	})

	It("Should store a v0.62 secondary edge as a pipe", func(ctx SpecContext) {
		db := DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[v13.Key, *v13.Schematic]{DB: db}))
		old := v13.Schematic{
			Key:  uuid.New(),
			Name: "Vent",
			Edges: []v13.Edge{{
				Key: "vent",
				Config: v13.EdgeConfig{Variant: v13.SecondaryEdgeConfig{
					SegmentedEdgeConfig: v13.SegmentedEdgeConfig{
						StrokeColor: shade(1),
						Segments:    []v13.Segment{},
						StrokeWidth: 2,
					},
				}},
			}},
		}
		Expect(gorp.NewCreate[v13.Key, *v13.Schematic]().Entry(&old).Exec(ctx, db)).
			To(Succeed())
		migrate(ctx, db)
		var got v14.Schematic
		Expect(gorp.BindValue(gorp.NewRetrieve[v14.Key, *v14.Schematic]().
			Where(gorp.MatchKeys[v14.Key, *v14.Schematic](old.Key)),
			&got).Exec(ctx, db)).To(Succeed())
		Expect(got.Edges).To(HaveLen(1))
		pipe, ok := got.Edges[0].Config.Variant.(v14.PipeEdgeConfig)
		Expect(ok).To(BeTrue())
		Expect(pipe.StrokeWidth).To(BeEquivalentTo(1))
		Expect(pipe.StrokeColor).To(Equal(fixed(1)))
	})
})

var _ = Describe("MigrateNodeConfig", func() {
	// Each entry gives its nth field the red value n, so a swapped field fails.
	DescribeTable(
		"Should store each look color as a fixed color reference",
		func(ctx SpecContext, old v13.NodeConfigVariant, fields ...string) {
			out := MustSucceed(v14.MigrateNodeConfig(ctx, v13.NodeConfig{Variant: old}))
			for i, f := range fields {
				Expect(out.Variant).To(HaveField(f, Equal(fixed(uint8(i+1)))))
			}
		},
		Entry(
			"a box",
			v13.BoxNodeConfig{StrokeColor: shade(1), FillColor: shade(2)},
			"StrokeColor",
			"FillColor",
		),
		Entry(
			"a circle",
			v13.CircleNodeConfig{StrokeColor: shade(1), FillColor: shade(2)},
			"StrokeColor",
			"FillColor",
		),
		Entry(
			"a cylinder",
			v13.CylinderNodeConfig{StrokeColor: shade(1), FillColor: shade(2)},
			"StrokeColor",
			"FillColor",
		),
		Entry("a line", v13.LineNodeConfig{StrokeColor: shade(1)}, "StrokeColor"),
		Entry(
			"a polygon",
			v13.PolygonNodeConfig{StrokeColor: shade(1), FillColor: shade(2)},
			"StrokeColor",
			"FillColor",
		),
		Entry("a text box", v13.TextBoxNodeConfig{TextColor: shade(1)}, "TextColor"),
		Entry(
			"an off page reference",
			v13.OffPageReferenceNodeConfig{FillColor: shade(1)},
			"FillColor",
		),
		Entry("a button", v13.ButtonNodeConfig{FillColor: shade(1)}, "FillColor"),
		Entry("an input", v13.InputNodeConfig{FillColor: shade(1)}, "FillColor"),
		Entry("a select", v13.SelectNodeConfig{FillColor: shade(1)}, "FillColor"),
		Entry("a setpoint", v13.SetpointNodeConfig{FillColor: shade(1)}, "FillColor"),
		Entry(
			"a state indicator",
			v13.StateIndicatorNodeConfig{StrokeColor: shade(1)},
			"StrokeColor",
		),
		Entry(
			"a tank",
			v13.TankNodeConfig{
				StrokeColor: shade(1),
				FillColor:   shade(2),
				LevelColor:  shade(3),
				AxisColor:   shade(4),
				TextColor:   shade(5),
			},
			"StrokeColor",
			"FillColor",
			"LevelColor",
			"AxisColor",
			"TextColor",
		),
		Entry("a gauge", v13.GaugeNodeConfig{StrokeColor: shade(1)}, "StrokeColor"),
		Entry(
			"a string display",
			v13.StringDisplayNodeConfig{StrokeColor: shade(1), TextColor: shade(2)},
			"StrokeColor",
			"TextColor",
		),
		Entry(
			"a value",
			v13.ValueNodeConfig{
				StrokeColor: shade(1),
				TextColor:   shade(2),
				FillColor:   shade(3),
			},
			"StrokeColor",
			"TextColor",
			"FillColor",
		),
		Entry(
			"a scale",
			v13.ScaleNodeConfig{
				LevelColor: shade(1),
				AxisColor:  shade(2),
				TextColor:  shade(3),
			},
			"LevelColor",
			"AxisColor",
			"TextColor",
		),
	)

	DescribeTable(
		"Should keep the size and the weight that a node drew its text at",
		func(ctx SpecContext, old v13.NodeConfigVariant, px, weight int) {
			out := MustSucceed(v14.MigrateNodeConfig(ctx, v13.NodeConfig{Variant: old}))
			Expect(out.Variant).To(HaveField("TextStyle", Equal(fixedText(px, weight))))
		},
		Entry("a text box", v13.TextBoxNodeConfig{Level: text.LevelH5}, 14, 450),
		Entry("a text box with a level that is not valid",
			v13.TextBoxNodeConfig{Level: "h9"}, 13, 400),
		Entry(
			"a tank, on the canvas",
			v13.TankNodeConfig{Level: text.LevelH5},
			14,
			400,
		),
		Entry("a scale, on the canvas",
			v13.ScaleNodeConfig{Level: text.LevelH5}, 14, 400),
	)

	DescribeTable("Should keep the settings that a node shares with a table cell",
		func(ctx SpecContext, old v13.NodeConfigVariant, fields ...string) {
			out := MustSucceed(v14.MigrateNodeConfig(ctx, v13.NodeConfig{Variant: old}))
			for _, field := range fields {
				want := reflect.ValueOf(old).FieldByName(field)
				Expect(want.IsZero()).To(BeFalse(), "%s is not set", field)
				Expect(out.Variant).To(HaveField(
					field, BeEquivalentTo(want.Interface()),
				))
			}
		},
		Entry(
			"a button",
			v13.ButtonNodeConfig{
				Size:           v13.ComponentSizeLarge,
				OnClickDelay:   telem.Second,
				CommandChannel: 1,
				Mode:           v13.ButtonModePulse,
			},
			"Size", "OnClickDelay", "CommandChannel", "Mode",
		),
		Entry(
			"an input",
			v13.InputNodeConfig{
				StalenessTimeout: 3 * telem.Second,
				Size:             v13.ComponentSizeLarge,
				CommandChannel:   1,
				StateChannel:     2,
				Dimensions:       spatial.Dimensions{Width: 10, Height: 20},
				Disabled:         true,
				InlineSize:       90,
				OnClickDelay:     telem.Second,
			},
			"StalenessTimeout", "Size", "CommandChannel", "StateChannel", "Dimensions",
			"Disabled", "InlineSize", "OnClickDelay",
		),
		Entry(
			"a select",
			v13.SelectNodeConfig{
				StalenessTimeout: 3 * telem.Second,
				Size:             v13.ComponentSizeLarge,
				CommandChannel:   1,
				StateChannel:     2,
				InlineSize:       90,
				Disabled:         true,
				OnClickDelay:     telem.Second,
			},
			"StalenessTimeout", "Size", "CommandChannel", "StateChannel", "InlineSize",
			"Disabled", "OnClickDelay",
		),
		Entry(
			"a setpoint",
			v13.SetpointNodeConfig{
				StalenessTimeout: 3 * telem.Second,
				Size:             v13.ComponentSizeLarge,
				CommandChannel:   1,
				StateChannel:     2,
				Dimensions:       spatial.Dimensions{Width: 10, Height: 20},
				Units:            "psi",
				Disabled:         true,
				InlineSize:       90,
				OnClickDelay:     telem.Second,
			},
			"StalenessTimeout", "Size", "CommandChannel", "StateChannel", "Dimensions",
			"Units", "Disabled", "InlineSize", "OnClickDelay",
		),
		Entry(
			"a gauge",
			v13.GaugeNodeConfig{
				NumericTelemConfig: numeric,
				StalenessTimeout:   3 * telem.Second,
				BarWidth:           12,
				Units:              "psi",
				Level:              text.LevelH2,
			},
			"Channel", "RollingAverage", "Precision", "Notation", "StalenessTimeout",
			"BarWidth", "Units", "Level",
		),
		Entry(
			"a value",
			v13.ValueNodeConfig{
				NumericTelemConfig: numeric,
				StalenessTimeout:   3 * telem.Second,
				Units:              "psi",
			},
			"Channel", "RollingAverage", "Precision", "Notation", "StalenessTimeout",
			"Units",
		),
		Entry(
			"a scale",
			v13.ScaleNodeConfig{
				NumericTelemConfig: numeric,
				StalenessTimeout:   3 * telem.Second,
				Units:              "psi",
			},
			"Channel", "RollingAverage", "Precision", "Notation", "StalenessTimeout",
			"Units",
		),
	)

	DescribeTable("Should raise only a staleness timeout that is the old default",
		func(ctx SpecContext, old func(telem.TimeSpan) v13.NodeConfigVariant) {
			timeout := func(stored telem.TimeSpan) any {
				GinkgoHelper()
				out := MustSucceed(v14.MigrateNodeConfig(
					ctx, v13.NodeConfig{Variant: old(stored)},
				))
				return reflect.ValueOf(out.Variant).
					FieldByName("StalenessTimeout").Interface()
			}
			Expect(timeout(5 * telem.Second)).To(Equal(30 * telem.Second))
			Expect(timeout(10 * telem.Second)).To(Equal(10 * telem.Second))
		},
		Entry("a toggle", func(t telem.TimeSpan) v13.NodeConfigVariant {
			c := defaults.Fill(v13.PumpNodeConfig{})
			c.StalenessTimeout = t
			return c
		}),
		Entry("a solenoid valve", func(t telem.TimeSpan) v13.NodeConfigVariant {
			c := defaults.Fill(v13.SolenoidValveNodeConfig{})
			c.StalenessTimeout = t
			return c
		}),
		Entry("a custom actuator", func(t telem.TimeSpan) v13.NodeConfigVariant {
			c := defaults.Fill(v13.CustomActuatorNodeConfig{})
			c.StalenessTimeout = t
			return c
		}),
		Entry("a light", func(t telem.TimeSpan) v13.NodeConfigVariant {
			c := defaults.Fill(v13.LightNodeConfig{})
			c.StalenessTimeout = t
			return c
		}),
		Entry("a value", func(t telem.TimeSpan) v13.NodeConfigVariant {
			c := defaults.Fill(v13.ValueNodeConfig{})
			c.StalenessTimeout = t
			return c
		}),
		Entry("a string display", func(t telem.TimeSpan) v13.NodeConfigVariant {
			c := defaults.Fill(v13.StringDisplayNodeConfig{})
			c.StalenessTimeout = t
			return c
		}),
		Entry("a state indicator", func(t telem.TimeSpan) v13.NodeConfigVariant {
			c := defaults.Fill(v13.StateIndicatorNodeConfig{})
			c.StalenessTimeout = t
			return c
		}),
		Entry("an input", func(t telem.TimeSpan) v13.NodeConfigVariant {
			c := defaults.Fill(v13.InputNodeConfig{})
			c.StalenessTimeout = t
			return c
		}),
		Entry("a select", func(t telem.TimeSpan) v13.NodeConfigVariant {
			c := defaults.Fill(v13.SelectNodeConfig{})
			c.StalenessTimeout = t
			return c
		}),
		Entry("a setpoint", func(t telem.TimeSpan) v13.NodeConfigVariant {
			c := defaults.Fill(v13.SetpointNodeConfig{})
			c.StalenessTimeout = t
			return c
		}),
		Entry("a gauge", func(t telem.TimeSpan) v13.NodeConfigVariant {
			c := defaults.Fill(v13.GaugeNodeConfig{})
			c.StalenessTimeout = t
			return c
		}),
		Entry("a tank", func(t telem.TimeSpan) v13.NodeConfigVariant {
			c := defaults.Fill(v13.TankNodeConfig{})
			c.StalenessTimeout = t
			return c
		}),
		Entry("a scale", func(t telem.TimeSpan) v13.NodeConfigVariant {
			c := defaults.Fill(v13.ScaleNodeConfig{})
			c.StalenessTimeout = t
			return c
		}),
	)

	It("Should keep the ends of gauge and tank bounds", func(ctx SpecContext) {
		b := spatial.Bounds{Lower: 5, Upper: -5}
		want := spatial.Endpoints{Lower: 5, Upper: -5}
		gauge := MustSucceed(v14.MigrateNodeConfig(ctx, v13.NodeConfig{
			Variant: v13.GaugeNodeConfig{Bounds: b},
		}))
		Expect(gauge.Variant).To(HaveField("Bounds", want))
		tank := MustSucceed(v14.MigrateNodeConfig(ctx, v13.NodeConfig{
			Variant: v13.TankNodeConfig{Bounds: b},
		}))
		Expect(tank.Variant).To(HaveField("Bounds", want))
	})

	It("Should keep an absent look color absent", func(ctx SpecContext) {
		out := MustSucceed(v14.MigrateNodeConfig(ctx, v13.NodeConfig{
			Variant: v13.BoxNodeConfig{},
		}))
		box, ok := out.Variant.(v14.BoxNodeConfig)
		Expect(ok).To(BeTrue())
		Expect(box.StrokeColor).To(BeNil())
		Expect(box.FillColor).To(BeNil())
	})
})

var _ = Describe("MigrateEdgeConfig", func() {
	DescribeTable(
		"Should make a secondary edge a pipe one stroke width thinner, down to 1",
		func(ctx SpecContext, width, thinner uint8) {
			out := MustSucceed(v14.MigrateEdgeConfig(ctx, v13.EdgeConfig{
				Variant: v13.SecondaryEdgeConfig{
					SegmentedEdgeConfig: v13.SegmentedEdgeConfig{
						StrokeColor: shade(1),
						StrokeWidth: width,
						Segments:    []v13.Segment{{Direction: "x", Length: 40}},
					},
				},
			}))
			pipe, ok := out.Variant.(v14.PipeEdgeConfig)
			Expect(ok).To(BeTrue())
			Expect(pipe.StrokeWidth).To(Equal(thinner))
			Expect(pipe.StrokeColor).To(Equal(fixed(1)))
			Expect(pipe.Segments).To(Equal([]v14.Segment{{Direction: "x", Length: 40}}))
		},
		Entry("a width of 3", uint8(3), uint8(2)),
		Entry("a width of 2", uint8(2), uint8(1)),
		Entry("a width of 1", uint8(1), uint8(1)),
	)

	It("Should keep every other edge kind", func(ctx SpecContext) {
		out := MustSucceed(v14.MigrateEdgeConfig(ctx, v13.EdgeConfig{
			Variant: v13.ElectricEdgeConfig{
				SegmentedEdgeConfig: v13.SegmentedEdgeConfig{StrokeWidth: 3},
			},
		}))
		electric, ok := out.Variant.(v14.ElectricEdgeConfig)
		Expect(ok).To(BeTrue())
		Expect(electric.StrokeWidth).To(BeEquivalentTo(3))
	})
})

var _ = Describe("MigrateSegmentedEdgeConfig", func() {
	It("Should store the stroke color as a fixed color and keep the width",
		func(ctx SpecContext) {
			out := MustSucceed(
				v14.MigrateSegmentedEdgeConfig(ctx, v13.SegmentedEdgeConfig{
					StrokeColor: shade(1),
					StrokeWidth: 3,
				}),
			)
			Expect(out.StrokeColor).To(Equal(fixed(1)))
			Expect(out.StrokeWidth).To(BeEquivalentTo(3))
		},
	)

	It("Should keep an absent stroke color absent", func(ctx SpecContext) {
		out := MustSucceed(
			v14.MigrateSegmentedEdgeConfig(
				ctx,
				v13.SegmentedEdgeConfig{StrokeWidth: 3},
			),
		)
		Expect(out.StrokeColor).To(BeNil())
		Expect(out.StrokeWidth).To(BeEquivalentTo(3))
	})

	It(
		"Should keep old lines unbound with the default timeout",
		func(ctx SpecContext) {
			out := MustSucceed(
				v14.MigrateSegmentedEdgeConfig(
					ctx,
					v13.SegmentedEdgeConfig{StrokeWidth: 3},
				),
			)
			Expect(out.States).To(BeEmpty())
			Expect(out.StalenessTimeout).To(Equal(30 * telem.Second))
			Expect(out.Validate()).To(Succeed())
		},
	)

	It("Should give the edge an empty label in the Note style", func(ctx SpecContext) {
		out := MustSucceed(
			v14.MigrateSegmentedEdgeConfig(
				ctx,
				v13.SegmentedEdgeConfig{StrokeWidth: 3},
			),
		)
		Expect(out.Label.Text).To(BeEmpty())
		Expect(out.Label.TextStyle).To(Equal(defaults.Fill(v14.EdgeLabel{}).TextStyle))
		Expect(out.Label.TextStyle.Variant).
			To(BeAssignableToTypeOf(servicetext.NamedRef{}))
		Expect(out.Label.TextColor).To(BeNil())
		Expect(out.Label.Positions).To(BeEmpty())
		Expect(out.Label.Validate()).To(Succeed())
	})
})

var _ = Describe("MigrateScaleIndicatorConfig", func() {
	It("Should store the level, axis, and text colors as fixed colors",
		func(ctx SpecContext) {
			out := MustSucceed(v14.MigrateScaleIndicatorConfig(
				ctx,
				v13.ScaleIndicatorConfig{
					LevelColor: shade(1),
					AxisColor:  shade(2),
					TextColor:  shade(3),
				},
			))
			Expect(out.LevelColor).To(Equal(fixed(1)))
			Expect(out.AxisColor).To(Equal(fixed(2)))
			Expect(out.TextColor).To(Equal(fixed(3)))
		},
	)

	DescribeTable("Should keep the size of its text at weight 400",
		func(ctx SpecContext, level text.Level, px int) {
			out := MustSucceed(v14.MigrateScaleIndicatorConfig(
				ctx,
				v13.ScaleIndicatorConfig{Level: level},
			))
			Expect(out.TextStyle).To(Equal(fixedText(px, 400)))
		},
		Entry("h3", text.LevelH3, 21),
		Entry("small", text.LevelSmall, 12),
		Entry("a level that is not valid", text.Level("h9"), 13),
	)

	DescribeTable("Should keep the ends of the bounds",
		func(ctx SpecContext, old spatial.Bounds) {
			out := MustSucceed(v14.MigrateScaleIndicatorConfig(
				ctx,
				v13.ScaleIndicatorConfig{Bounds: old},
			))
			Expect(out.Bounds).To(Equal(spatial.Endpoints(old)))
		},
		Entry("in order", spatial.Bounds{Lower: 1, Upper: 9}),
		Entry("reversed", spatial.Bounds{Lower: 9, Upper: 1}),
		Entry("equal", spatial.Bounds{Lower: 4, Upper: 4}),
	)
})

var _ = Describe("MigrateNode", func() {
	It("Should keep the node and store its colors as fixed colors",
		func(ctx SpecContext) {
			out := MustSucceed(v14.MigrateNode(ctx, v13.Node{
				Key:    "n",
				ZIndex: 2,
				Config: v13.NodeConfig{
					Variant: v13.BoxNodeConfig{StrokeColor: shade(1)},
				},
			}))
			Expect(out.Key).To(Equal("n"))
			Expect(out.ZIndex).To(BeEquivalentTo(2))
			box, ok := out.Config.Variant.(v14.BoxNodeConfig)
			Expect(ok).To(BeTrue())
			Expect(box.StrokeColor).To(Equal(fixed(1)))
			Expect(out.Locked).To(BeFalse())
		},
	)
	DescribeTable("Should move the lock of a group box onto its node",
		func(ctx SpecContext, locked bool) {
			out := MustSucceed(v14.MigrateNode(ctx, v13.Node{
				Key:    "g",
				ZIndex: -1,
				Config: v13.NodeConfig{
					Variant: v13.GroupBoxNodeConfig{Locked: locked},
				},
			}))
			Expect(out.Locked).To(Equal(locked))
			Expect(out.ZIndex).To(BeEquivalentTo(-1))
		},
		Entry("locked", true),
		Entry("unlocked", false),
	)
	It("Should keep the outline of a group box and hide its label", func(
		ctx SpecContext,
	) {
		out := MustSucceed(v14.MigrateNode(ctx, v13.Node{
			Key:      "g",
			Position: spatial.XY{X: 30, Y: -15},
			Config:   v13.NodeConfig{Variant: v13.GroupBoxNodeConfig{}},
		}))
		Expect(out.Position).To(Equal(spatial.XY{X: 30, Y: -15}))
		Expect(out.Config.Variant).To(Equal(v14.GroupBoxNodeConfig{
			Label: v14.LabelConfig{
				Hidden: true,
				TextStyle: servicetext.Ref{Variant: servicetext.NamedRef{
					Key: uuid.MustParse("d0db7361-03b0-458d-9949-a09db6eee12a"),
				}},
				Direction:     spatial.DirectionX,
				MaxInlineSize: 400,
				Align:         v14.FlexAlignmentStart,
			},
			Padding: &v14.Padding{Top: 40, Right: 20, Bottom: 20, Left: 20},
		}))
	})

	label := func(text string) v13.LabeledConfig {
		l := defaults.Fill(v13.LabeledConfig{})
		l.Label.Label = text
		return l
	}
	DescribeTable("Should name a node after its label, at each depth of the label",
		func(ctx SpecContext, cfg v13.NodeConfigVariant, name string) {
			out := MustSucceed(v14.MigrateNode(ctx, v13.Node{
				Key:    "n",
				Config: v13.NodeConfig{Variant: cfg},
			}))
			Expect(out.Name).To(Equal(name))
		},
		Entry("its own", v13.BoxNodeConfig{LabeledConfig: label("Bay 1")}, "Bay 1"),
		Entry("of a static symbol", v13.FilterNodeConfig{
			LabeledConfig: label("F-1"),
		}, "F-1"),
		Entry("of a toggle", v13.PumpNodeConfig{
			LabeledConfig: label("P-1"),
		}, "P-1"),
		Entry("with no text", v13.BoxNodeConfig{LabeledConfig: label("")}, ""),
		Entry("a text box, which never drew its label", v13.TextBoxNodeConfig{
			LabeledConfig: label("Text box"),
			Value:         "Close before start",
		}, ""),
		Entry("a group box, which has none", v13.GroupBoxNodeConfig{}, ""),
		Entry("a line, which has none", v13.LineNodeConfig{}, ""),
		Entry("no config", nil, ""),
	)
})

var _ = Describe("MigrateLabelConfig", func() {
	It(
		"Should keep the look of the label and drop its text and side",
		func(ctx SpecContext) {
			out := MustSucceed(v14.MigrateLabelConfig(ctx, v13.LabelConfig{
				Label:         "Vent",
				Level:         text.LevelH2,
				Orientation:   spatial.LocationLeft,
				Direction:     spatial.DirectionY,
				MaxInlineSize: 90,
				Align:         v13.FlexAlignmentStart,
			}))
			Expect(out).To(Equal(v14.LabelConfig{
				TextStyle:     fixedText(27, 500),
				Direction:     spatial.DirectionY,
				MaxInlineSize: 90,
				Align:         v14.FlexAlignmentStart,
			}))
		},
	)
})

var _ = Describe("MigrateLabeledConfig", func() {
	It(
		"Should keep the orientation and the look of the label and place no item",
		func(ctx SpecContext) {
			out := MustSucceed(v14.MigrateLabeledConfig(ctx, v13.LabeledConfig{
				Label:       v13.LabelConfig{Label: "Vent", MaxInlineSize: 90},
				Orientation: spatial.OuterLocationTop,
			}))
			Expect(out).To(Equal(v14.LabeledConfig{
				Label: v14.LabelConfig{
					TextStyle:     fixedText(13, 400),
					MaxInlineSize: 90,
				},
				Orientation: spatial.OuterLocationTop,
				Places:      unplaced,
			}))
		},
	)
})

var _ = Describe("MigrateEdge", func() {
	It("Should keep the edge and store its stroke color as a fixed color",
		func(ctx SpecContext) {
			out := MustSucceed(v14.MigrateEdge(ctx, v13.Edge{
				Key: "e",
				Config: v13.EdgeConfig{Variant: v13.PipeEdgeConfig{
					SegmentedEdgeConfig: v13.SegmentedEdgeConfig{StrokeColor: shade(1)},
				}},
			}))
			Expect(out.Key).To(Equal("e"))
			pipe, ok := out.Config.Variant.(v14.PipeEdgeConfig)
			Expect(ok).To(BeTrue())
			Expect(pipe.StrokeColor).To(Equal(fixed(1)))
		},
	)
})

var _ = Describe("MigrateSchematic", func() {
	It("Should store the colors of each node and edge as fixed colors",
		func(ctx SpecContext) {
			out := MustSucceed(v14.MigrateSchematic(ctx, v13.Schematic{
				Name: "Engine",
				Nodes: []v13.Node{
					{
						Key: "n",
						Config: v13.NodeConfig{
							Variant: v13.BoxNodeConfig{FillColor: shade(1)},
						},
					},
				},
				Edges: []v13.Edge{{
					Key: "e",
					Config: v13.EdgeConfig{Variant: v13.PipeEdgeConfig{
						SegmentedEdgeConfig: v13.SegmentedEdgeConfig{
							StrokeColor: shade(2),
						},
					}},
				}},
			}))
			Expect(out.Name).To(Equal("Engine"))
			box, ok := out.Nodes[0].Config.Variant.(v14.BoxNodeConfig)
			Expect(ok).To(BeTrue())
			Expect(box.FillColor).To(Equal(fixed(1)))
			pipe, ok := out.Edges[0].Config.Variant.(v14.PipeEdgeConfig)
			Expect(ok).To(BeTrue())
			Expect(pipe.StrokeColor).To(Equal(fixed(2)))
		},
	)
	It(
		"Should turn a switch that faced right or bottom upright and keep its edges",
		func(ctx SpecContext) {
			switchNode := func(key string, o spatial.OuterLocation) v13.Node {
				var cfg v13.SwitchNodeConfig
				cfg.Orientation = o
				return v13.Node{Key: key, Config: v13.NodeConfig{Variant: cfg}}
			}
			var valve v13.ValveNodeConfig
			valve.Orientation = spatial.OuterLocationRight
			end := func(node, param string) v13.Handle {
				return v13.Handle{Node: node, Param: param}
			}
			out := MustSucceed(v14.MigrateSchematic(ctx, v13.Schematic{
				Nodes: []v13.Node{
					switchNode("right", spatial.OuterLocationRight),
					switchNode("bottom", spatial.OuterLocationBottom),
					switchNode("left", spatial.OuterLocationLeft),
					{Key: "valve", Config: v13.NodeConfig{Variant: valve}},
				},
				Edges: []v13.Edge{
					{Key: "a", Source: end("right", "1"), Target: end("valve", "1")},
					{Key: "b", Source: end("valve", "2"), Target: end("bottom", "2")},
					{Key: "c", Source: end("left", "1"), Target: end("bottom", "1")},
				},
			}))
			orientations := lo.Map(
				out.Nodes,
				func(n v14.Node, _ int) spatial.OuterLocation {
					cfg, ok := n.Config.Variant.(v14.SymbolNodeConfig)
					Expect(ok).To(BeTrue())
					return cfg.Orientation
				},
			)
			Expect(orientations).To(Equal([]spatial.OuterLocation{
				spatial.OuterLocationLeft,
				spatial.OuterLocationTop,
				spatial.OuterLocationLeft,
				spatial.OuterLocationRight,
			}))
			ends := lo.Map(out.Edges, func(e v14.Edge, _ int) [2]v14.Handle {
				return [2]v14.Handle{e.Source, e.Target}
			})
			Expect(ends).To(Equal([][2]v14.Handle{
				{end("right", "2"), end("valve", "1")},
				{end("valve", "2"), end("bottom", "1")},
				{end("left", "1"), end("bottom", "2")},
			}))
		},
	)
	It(
		"Should give a repeated key a new key and keep each end on the first node "+
			"with the key",
		func(ctx SpecContext) {
			valve := v13.NodeConfig{Variant: v13.ValveNodeConfig{}}
			var turned v13.SwitchNodeConfig
			turned.Orientation = spatial.OuterLocationRight
			end := func(node, param string) v13.Handle {
				return v13.Handle{Node: node, Param: param}
			}
			out := MustSucceed(v14.MigrateSchematic(ctx, v13.Schematic{
				Nodes: []v13.Node{
					{Key: "a", Config: valve},
					{Key: "b", Config: valve},
					{Key: "b", Config: v13.NodeConfig{Variant: turned}},
				},
				Edges: []v13.Edge{
					{Key: "a", Source: end("a", "1"), Target: end("b", "1")},
					{Key: "e", Source: end("b", "2"), Target: end("a", "2")},
					{Key: "e", Source: end("a", "1"), Target: end("b", "2")},
				},
			}))
			keys := slices.Concat(
				lo.Map(out.Nodes, func(n v14.Node, _ int) string { return n.Key }),
				lo.Map(out.Edges, func(e v14.Edge, _ int) string { return e.Key }),
			)
			Expect(lo.Uniq(keys)).To(Equal(keys))
			Expect(keys[:2]).To(Equal([]string{"a", "b"}))
			Expect(keys[4]).To(Equal("e"))
			for _, k := range []string{keys[2], keys[3], keys[5]} {
				Expect(MustSucceed(uuid.Parse(k)).String()).To(Equal(k))
			}
			ends := lo.Map(out.Edges, func(e v14.Edge, _ int) [2]v14.Handle {
				return [2]v14.Handle{e.Source, e.Target}
			})
			Expect(ends).To(Equal([][2]v14.Handle{
				{end("a", "1"), end("b", "1")},
				{end("b", "2"), end("a", "2")},
				{end("a", "1"), end("b", "2")},
			}))
		},
	)
	It(
		"Should lift a schematic that 0.62.0 stored with no enumeration",
		func(ctx SpecContext) {
			var stored v13.Schematic
			Expect(
				orc.Codec.Decode(loadWire("v13_released.hex"), &stored),
			).To(Succeed())
			out := MustSucceed(v14.MigrateSchematic(ctx, stored))
			Expect(out.Key).To(Equal(stored.Key))
			Expect(out.Name).To(Equal("Valve panel"))
			Expect(out.Nodes).To(HaveLen(2))
			sel, ok := out.Nodes[0].Config.Variant.(v14.SelectNodeConfig)
			Expect(ok).To(BeTrue())
			Expect(sel.Enumeration).To(BeNil())
			Expect(sel.CommandChannel).To(BeEquivalentTo(1048577))
			ind, ok := out.Nodes[1].Config.Variant.(v14.ReadoutNodeConfig)
			Expect(ok).To(BeTrue())
			Expect(ind.Enumeration).To(BeNil())
			Expect(ind.Channel).To(BeEquivalentTo(1048578))
		},
	)

	It(
		"Should read the state overrides of the custom nodes that 0.62.0 stored",
		func(ctx SpecContext) {
			var stored v13.Schematic
			Expect(
				orc.Codec.Decode(loadWire("v13_released_custom.hex"), &stored),
			).To(Succeed())
			Expect(stored.Nodes).To(HaveLen(2))
			region := func(stroke, fill *xcolor.Color) symbolv4.Region {
				return symbolv4.Region{
					Key:         "body",
					Name:        "Body",
					Selectors:   []string{"#body"},
					StrokeColor: stroke,
					FillColor:   fill,
				}
			}
			oldAct, ok := stored.Nodes[0].Config.Variant.(v13.CustomActuatorNodeConfig)
			Expect(ok).To(BeTrue())
			Expect(oldAct.SpecKey).To(Equal("3e46d160-a00b-4224-8119-ffabc45cdc24"))
			Expect(oldAct.StateOverrides).To(Equal([]symbolv4.State{
				{
					Key:  "base",
					Name: "Base",
					Regions: []symbolv4.Region{region(
						&xcolor.Color{R: 220, G: 19, B: 108, A: 255},
						&xcolor.Color{R: 255, G: 107, B: 107, A: 128},
					)},
				},
				{
					Key:  "active",
					Name: "Active",
					Regions: []symbolv4.Region{
						region(nil, &xcolor.Color{R: 62, G: 142, B: 247, A: 255}),
					},
				},
			}))
			old, ok := stored.Nodes[1].Config.Variant.(v13.CustomStaticNodeConfig)
			Expect(ok).To(BeTrue())
			Expect(old.StateOverrides).To(Equal([]symbolv4.State{
				{
					Key:  "base",
					Name: "Base",
					Regions: []symbolv4.Region{
						region(&xcolor.Color{R: 1, G: 2, B: 3, A: 4}, nil),
					},
				},
			}))
			out := MustSucceed(v14.MigrateSchematic(ctx, stored))
			Expect(out.Nodes).To(HaveLen(2))
			act, ok := out.Nodes[0].Config.Variant.(v14.SymbolNodeConfig)
			Expect(ok).To(BeTrue())
			Expect(act.Spec.Variant).
				To(Equal(symbol.CustomRef{Key: uuid.MustParse(oldAct.SpecKey)}))
			static, ok := out.Nodes[1].Config.Variant.(v14.SymbolNodeConfig)
			Expect(ok).To(BeTrue())
			Expect(static.Spec.Variant).
				To(Equal(symbol.CustomRef{Key: uuid.MustParse(old.SpecKey)}))
		},
	)
})
