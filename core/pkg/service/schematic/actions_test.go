// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package schematic_test

import (
	"encoding/json/v2"
	"fmt"
	"slices"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/schematic"
	texttestutil "github.com/synnaxlabs/synnax/pkg/service/text/testutil"
	xcolor "github.com/synnaxlabs/x/color"
	"github.com/synnaxlabs/x/defaults"
	"github.com/synnaxlabs/x/spatial"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/union"
	"github.com/synnaxlabs/x/validate"
)

// tankCfg constructs a tank node config with its defaults. hex is optional.
func tankCfg(label, hex string) schematic.NodeConfig {
	GinkgoHelper()
	cfg := schematic.TankNodeConfig{
		Label:   schematic.LabelConfig{Text: label},
		Places:  noPlaces(),
		Nozzles: map[string]schematic.Nozzle{},
		Redline: xcolor.Scale{Bands: []xcolor.Band{}},
	}
	if hex != "" {
		cfg.StrokeColor = fixedColor(hex)
	}
	nc := schematic.NodeConfig{Variant: cfg}
	nc = defaults.Fill(nc)
	return nc
}

// noPlaces returns the places of a node whose items nobody moved, as the Core stores
// them.
func noPlaces() schematic.Places {
	return schematic.Places{
		Items: []schematic.PlacedItem{},
		Sides: []schematic.SideLayout{},
	}
}

// pipeCfg constructs a pipe edge config. hex is optional.
func pipeCfg(hex string) schematic.EdgeConfig {
	GinkgoHelper()
	cfg := schematic.SegmentedEdgeConfig{
		States:   []schematic.StateBinding{},
		Segments: []schematic.Segment{},
		Bends:    []spatial.XY{},
		Label:    schematic.EdgeLabel{Positions: []schematic.EdgeLabelPosition{}},
	}
	if hex != "" {
		cfg.StrokeColor = fixedColor(hex)
	}
	return defaults.Fill(schematic.EdgeConfig{
		Variant: schematic.PipeEdgeConfig{SegmentedEdgeConfig: cfg},
	})
}

// electricCfg constructs an electric edge config with no segments.
func electricCfg() schematic.EdgeConfig {
	return defaults.Fill(schematic.EdgeConfig{Variant: schematic.ElectricEdgeConfig{
		SegmentedEdgeConfig: schematic.SegmentedEdgeConfig{
			States:   []schematic.StateBinding{},
			Segments: []schematic.Segment{},
			Bends:    []spatial.XY{},
			Label:    schematic.EdgeLabel{Positions: []schematic.EdgeLabelPosition{}},
		},
	}})
}

// groupCfg constructs an unlocked group box config.
func groupCfg() schematic.NodeConfig {
	return schematic.NodeConfig{
		Variant: defaults.Fill(schematic.GroupBoxNodeConfig{}),
	}
}

// fields returns the JSON form of v, as a client sends a whole config.
func fields(v any) map[string]any {
	GinkgoHelper()
	var m map[string]any
	Expect(json.Unmarshal(MustSucceed(json.Marshal(v)), &m)).To(Succeed())
	return m
}

// node constructs a node with no config at the origin.
func node(key string) schematic.Node { return schematic.Node{Key: key} }

// configured returns n with the given config.
func configured(n schematic.Node, cfg schematic.NodeConfig) schematic.Node {
	n.Config = cfg
	return n
}

// in returns n with the given parent.
func in(n schematic.Node, parent string) schematic.Node {
	n.Parent = &parent
	return n
}

// edge constructs an edge with no config from a source handle to a target handle.
func edge(key, srcNode, srcParam, tgtNode, tgtParam string) schematic.Edge {
	return schematic.Edge{
		Key:    key,
		Source: schematic.Handle{Node: srcNode, Param: srcParam},
		Target: schematic.Handle{Node: tgtNode, Param: tgtParam},
	}
}

// pipe constructs a pipe edge from a source handle to a target handle.
func pipe(key, srcNode, srcParam, tgtNode, tgtParam string) schematic.Edge {
	GinkgoHelper()
	e := edge(key, srcNode, srcParam, tgtNode, tgtParam)
	e.Config = pipeCfg("")
	return e
}

var _ = Describe("Action envelope", func() {
	It("Should error with a zero state when Type is unrecognized", func() {
		state := schematic.Schematic{Nodes: []schematic.Node{node("n1")}}
		Expect(schematic.Reduce(state, schematic.Action{Type: "made_up"})).
			Error().To(SatisfyAll(
			MatchError(union.ErrUnknownVariant),
			MatchError(ContainSubstring("made_up")),
		))
	})

	It("Should reject a set_config action", func() {
		state := schematic.Schematic{Nodes: []schematic.Node{node("n1")}}
		Expect(schematic.Reduce(state, schematic.Action{Type: "set_config"})).
			Error().To(SatisfyAll(
			MatchError(union.ErrUnknownVariant),
			MatchError(ContainSubstring("set_config")),
		))
	})

	DescribeTable(
		"Should error when Type names a variant whose payload pointer is nil",
		func(actionType string) {
			state := schematic.Schematic{Nodes: []schematic.Node{node("n1")}}
			Expect(schematic.Reduce(state, schematic.Action{Type: actionType})).
				Error().To(MatchError(union.ErrMissingPayload))
		},
		Entry("set", schematic.ActionTypeSet),
		Entry("set_node_position", schematic.ActionTypeSetNodePosition),
		Entry("set_node", schematic.ActionTypeSetNode),
		Entry("remove_node", schematic.ActionTypeRemoveNode),
		Entry("add_edge", schematic.ActionTypeAddEdge),
		Entry("remove_edge", schematic.ActionTypeRemoveEdge),
	)

	It(
		"Should dispatch on Type and ignore extra payload pointers when more than one is set",
		func() {
			state := schematic.Schematic{Nodes: []schematic.Node{node("n1")}}
			pos := schematic.SetNodePositionPayload{
				Key:      "n1",
				Position: spatial.XY{X: 50, Y: 60},
			}
			edge := schematic.AddEdgePayload{
				Edge: edge("e_extra", "n1", "o", "n2", "i"),
			}
			out := MustSucceed(schematic.Reduce(state, schematic.Action{
				Type:            schematic.ActionTypeSetNodePosition,
				SetNodePosition: &pos,
				AddEdge:         &edge,
			}))
			Expect(out.Nodes[0].Position).To(Equal(spatial.XY{X: 50, Y: 60}))
			Expect(out.Edges).To(BeEmpty())
		},
	)
})

// An older Console dispatches configs without the fields it never knew, so a decoded
// payload fills the schema defaults for those and keeps every value it did carry.
var _ = Describe("Payload decoding", func() {
	decodeConfig := func(config string) schematic.NodeConfig {
		GinkgoHelper()
		var a schematic.Action
		Expect(json.Unmarshal([]byte(`{"type": "set_node", "set_node": {"node":
			{"key": "n1", "position": {"x": 1, "y": 2}, "config": `+config+`}}}`), &a,
		)).To(Succeed())
		Expect(a.SetNode.Node.Position).To(Equal(spatial.XY{X: 1, Y: 2}))
		return a.SetNode.Node.Config
	}

	It("Should fill the defaults a node config omits", func() {
		cfg, ok := decodeConfig(
			`{"variant": "symbol", "spec": {"type": "builtin", "name": "switch"}}`,
		).Variant.(schematic.SymbolNodeConfig)
		Expect(ok).To(BeTrue())
		Expect(cfg.Scale).To(BeEquivalentTo(1))
		Expect(cfg.StalenessTimeout).To(Equal(30 * telem.Second))
		Expect(cfg.Label.TextStyle).To(Equal(texttestutil.Builtin("Label")))
	})

	It("Should keep a zero the payload carries", func() {
		cfg, ok := decodeConfig(`{"variant": "line", "end": {"x": 0, "y": 40}}`).
			Variant.(schematic.LineNodeConfig)
		Expect(ok).To(BeTrue())
		Expect(cfg.End).To(Equal(spatial.XY{X: 0, Y: 40}))
		Expect(cfg.StrokeWidth).To(BeEquivalentTo(2))
	})

	invalidTimeout := MatchError(ContainSubstring("staleness_timeout"))
	DescribeTable("Should validate a span against its bounds",
		func(field string, span int64, matcher OmegaMatcher) {
			cfg := decodeConfig(fmt.Sprintf(
				`{"variant": "symbol", "spec": {"type": "builtin", "name": "valve"}, %q: %d}`,
				field,
				span,
			))
			Expect(cfg.Validate()).To(matcher)
		},
		Entry("staleness timeout at 0", "staleness_timeout", int64(0), invalidTimeout),
		Entry("staleness timeout below 1 s", "staleness_timeout", int64(999999999),
			invalidTimeout),
		Entry("staleness timeout at 1 s", "staleness_timeout", int64(1000000000),
			Succeed()),
		Entry("staleness timeout above 2^53 ns", "staleness_timeout", int64(1)<<53,
			invalidTimeout),
		Entry("click delay at the timer limit", "on_click_delay",
			int64(2147483647000000), Succeed()),
		Entry("click delay above the timer limit", "on_click_delay",
			int64(2147483647000001), MatchError(ContainSubstring("on_click_delay"))),
		Entry("negative click delay", "on_click_delay", int64(-1),
			MatchError(ContainSubstring("on_click_delay"))),
	)

	DescribeTable(
		"Should validate a count against its lower bound",
		func(variant, field string, count int, matcher OmegaMatcher) {
			cfg := decodeConfig(
				fmt.Sprintf(`{"variant": %q, %q: %d}`, variant, field, count),
			)
			Expect(cfg.Validate()).To(matcher)
		},
		Entry("polygon sides below 3", "polygon", "num_sides", 2,
			MatchError(ContainSubstring("num_sides"))),
		Entry("polygon sides at 3", "polygon", "num_sides", 3, Succeed()),
		Entry("readout rolling average at 0", "readout", "rolling_average", 0,
			MatchError(ContainSubstring("rolling_average"))),
		Entry(
			"readout rolling average at 1",
			"readout",
			"rolling_average",
			1,
			Succeed(),
		),
		Entry("tank rolling average at 0", "tank", "rolling_average", 0,
			MatchError(ContainSubstring("rolling_average"))),
		Entry("tank rolling average at 1", "tank", "rolling_average", 1, Succeed()),
		Entry("readout inline size at 0", "readout", "inline_size", 0,
			MatchError(ContainSubstring("inline_size"))),
		Entry("readout inline size at 1", "readout", "inline_size", 1, Succeed()),
		Entry("input inline size at 0", "input", "inline_size", 0,
			MatchError(ContainSubstring("inline_size"))),
		Entry("text box inline size at 0", "text_box", "inline_size", 0,
			MatchError(ContainSubstring("inline_size"))),
		Entry("circle radius at 0", "circle", "radius", 0,
			MatchError(ContainSubstring("radius"))),
		Entry("circle radius at 1", "circle", "radius", 1, Succeed()),
		Entry("polygon side length at 0", "polygon", "side_length", 0,
			MatchError(ContainSubstring("side_length"))),
		Entry("gauge bar width at 0", "gauge", "bar_width", 0,
			MatchError(ContainSubstring("bar_width"))),
		Entry("gauge bar width at 1", "gauge", "bar_width", 1, Succeed()),
		Entry("gauge redline width at 0", "gauge", "redline_width", 0,
			MatchError(ContainSubstring("redline_width"))),
		Entry("gauge redline width at 1", "gauge", "redline_width", 1, Succeed()),
		Entry("scale length at 0", "scale", "length", 0,
			MatchError(ContainSubstring("length"))),
		Entry("scale length at 1", "scale", "length", 1, Succeed()),
	)

	DescribeTable("Should validate a scale above 0",
		func(config string, matcher OmegaMatcher) {
			Expect(decodeConfig(config).Validate()).To(matcher)
		},
		Entry(
			"symbol at 0",
			`{"variant": "symbol", "spec": {"type": "builtin", "name": "valve"}, `+
				`"scale": 0}`,
			MatchError(ContainSubstring("scale")),
		),
		Entry(
			"symbol below 0",
			`{"variant": "symbol", "spec": {"type": "builtin", "name": "light"}, `+
				`"scale": -1}`,
			MatchError(ContainSubstring("scale")),
		),
		Entry("cylinder above 0", `{"variant": "cylinder", "scale": 0.5}`, Succeed()),
	)

	DescribeTable("Should validate a tank staleness timeout against its bounds",
		func(span int64, matcher OmegaMatcher) {
			cfg := decodeConfig(
				fmt.Sprintf(`{"variant": "tank", "staleness_timeout": %d}`, span),
			)
			Expect(cfg.Validate()).To(matcher)
		},
		Entry("below 1 s", int64(999999999), invalidTimeout),
		Entry("at 1 s", int64(1000000000), Succeed()),
	)

	It("Should fill the wrap width a payload omits", func() {
		cfg, ok := decodeConfig(`{"variant": "button"}`).Variant.(schematic.ButtonNodeConfig)
		Expect(ok).To(BeTrue())
		Expect(cfg.Label.MaxInlineSize).To(BeEquivalentTo(150))
	})

	DescribeTable("Should validate a wrap width against its bounds",
		func(width int, matcher OmegaMatcher) {
			cfg := decodeConfig(fmt.Sprintf(`{"variant": "button", "label": {
				"text": "P1", "max_inline_size": %d}}`, width))
			Expect(cfg.Validate()).To(matcher)
		},
		Entry("at 0", 0, MatchError(ContainSubstring("max_inline_size"))),
		Entry("at 1", 1, Succeed()),
	)

	It("Should keep an empty string the payload carries", func() {
		cfg, ok := decodeConfig(`{"variant": "readout", "units": ""}`).
			Variant.(schematic.ReadoutNodeConfig)
		Expect(ok).To(BeTrue())
		Expect(cfg.Units).To(Equal(""))
	})

	It("Should keep a zero precision", func() {
		cfg, ok := decodeConfig(`{"variant": "readout", "precision": 0}`).
			Variant.(schematic.ReadoutNodeConfig)
		Expect(ok).To(BeTrue())
		Expect(cfg.Precision).To(HaveValue(BeZero()))
	})

	It("Should leave an omitted shape stroke width absent", func() {
		cfg, ok := decodeConfig(`{"variant": "circle"}`).
			Variant.(schematic.CircleNodeConfig)
		Expect(ok).To(BeTrue())
		Expect(cfg.StrokeWidth).To(BeNil())
	})

	It("Should give an omitted text box value the empty string", func() {
		cfg, ok := decodeConfig(`{"variant": "text_box"}`).
			Variant.(schematic.TextBoxNodeConfig)
		Expect(ok).To(BeTrue())
		Expect(cfg.Value).To(BeEmpty())
	})

	It("Should leave an omitted precision absent", func() {
		cfg, ok := decodeConfig(`{"variant": "readout"}`).Variant.(schematic.ReadoutNodeConfig)
		Expect(ok).To(BeTrue())
		Expect(cfg.Precision).To(BeNil())
	})

	It("Should show an omitted control state", func() {
		cfg, ok := decodeConfig(`{"variant": "button"}`).
			Variant.(schematic.ButtonNodeConfig)
		Expect(ok).To(BeTrue())
		Expect(cfg.Control.Hidden).To(BeFalse())
		Expect(cfg.CommandChannel).To(BeZero())
	})

	DescribeTable("Should reject a precision that is not a byte", func(p string) {
		var a schematic.Action
		Expect(json.Unmarshal([]byte(`{"type": "set_node", "set_node": {"node":
			{"key": "v1", "config": {"variant": "readout", "precision": `+p+`}}}}`), &a)).
			To(MatchError(ContainSubstring("precision")))
	},
		Entry("fraction", "2.6"),
		Entry("negative", "-1"),
		Entry("above the byte range", "300"),
	)

	It("Should reject a precision above 17", func() {
		cfg := decodeConfig(`{"variant": "readout", "precision": 18}`)
		Expect(cfg.Validate()).To(MatchError(ContainSubstring("precision")))
	})

	It("Should reject a config naming an unknown variant", func() {
		var a schematic.Action
		Expect(json.Unmarshal([]byte(`{"type": "set_node", "set_node": {"node":
			{"key": "n1", "config": {"scale": 2}}}}`), &a)).To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring(`NodeConfig: unknown variant ""`)),
		))
	})

	It("Should reject a config naming a removed equipment variant", func() {
		var a schematic.Action
		Expect(json.Unmarshal([]byte(`{"type": "set_node", "set_node": {"node":
			{"key": "n1", "config": {"variant": "valve"}}}}`), &a)).To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring(`NodeConfig: unknown variant "valve"`)),
		))
	})
})

// The TypeScript reducer keeps such a value in its cache until the Core refuses it.
var _ = Describe("Values that only the Core refuses", func() {
	set := func(path []string, value any) schematic.Action {
		return schematic.NewSetAction(schematic.SetPayload{Path: path, Value: value})
	}
	DescribeTable("Should refuse", func(a schematic.Action, msg string) {
		state := schematic.Schematic{
			Name:  "Engine",
			Nodes: []schematic.Node{configured(node("n1"), tankCfg("T1", ""))},
		}
		Expect(schematic.Reduce(state, a)).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring(msg)),
		))
	},
		Entry("a name that is not a string", set([]string{"name"}, 1),
			"[name]: decoding value"),
		Entry(
			"a remove of the name",
			schematic.NewRemoveAction(schematic.RemovePayload{Key: "name"}),
			"[name]: the document requires a value",
		),
		Entry(
			"a field that the schematic does not have",
			set([]string{"configs", "n1"}, nil),
			"[configs]: the path names no editable field",
		),
		Entry(
			"a field that the config does not declare",
			set([]string{"nodes", "n1", "config", "tags"}, []any{}),
			"[nodes, n1, config, tags]: the path names no editable field",
		),
		Entry(
			"a whole config that leaves out a field",
			set([]string{"nodes", "n1", "config"}, map[string]any{"variant": "circle"}),
			"the document requires a value",
		),
	)
})

var _ = Describe("Path actions on defaulted fields", func() {
	symbol := func(variant string) schematic.Schematic {
		GinkgoHelper()
		var cfg schematic.NodeConfig
		Expect(json.Unmarshal([]byte(`{"variant": "`+variant+`"}`), &cfg)).
			To(Succeed())
		return schematic.Schematic{
			Name:  "Engine",
			Nodes: []schematic.Node{configured(node("n1"), cfg)},
		}
	}
	configPath := []string{"nodes", "n1", "config"}
	set := func(path []string, value any) schematic.Action {
		return schematic.NewSetAction(schematic.SetPayload{
			Path:  slices.Concat(configPath, path),
			Value: value,
		})
	}
	remove := func(key string) schematic.Action {
		return schematic.NewRemoveAction(
			schematic.RemovePayload{Path: configPath, Key: key},
		)
	}
	DescribeTable("Should reject emptying a field that has a schema default",
		func(variant string, a schematic.Action) {
			Expect(schematic.Reduce(symbol(variant), a)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("the document requires a value")),
			))
		},
		Entry("a removed page", "off_page_reference", remove("page")),
		Entry("a page set to no value", "off_page_reference",
			set([]string{"page"}, nil)),
		Entry("a removed control state", "button", remove("control")),
	)

	DescribeTable("Should clear an optional field to absent",
		func(
			variant, key string,
			value any,
			clearAction schematic.Action,
			field string,
		) {
			state := MustSucceed(
				schematic.Reduce(symbol(variant), set([]string{key}, value)),
			)
			Expect(state.Nodes[0].Config.Variant).To(HaveField(field, Not(BeNil())))
			next := MustSucceed(schematic.Reduce(state, clearAction))
			Expect(next.Nodes[0].Config.Variant).To(HaveField(field, BeNil()))
		},
		Entry("a removed precision", "readout", "precision", 5, remove("precision"),
			"Precision"),
		Entry("a precision set to no value", "readout", "precision", 5,
			set([]string{"precision"}, nil), "Precision"),
		Entry("a removed symbol color", "symbol", "color",
			map[string]any{"type": "fixed", "value": "#ff0000"}, remove("color"),
			"Color"),
		Entry("a removed cylinder border radius", "cylinder", "border_radius", 4,
			remove("border_radius"), "BorderRadius"),
		Entry("a removed tank border radius", "tank", "border_radius", 4,
			remove("border_radius"), "BorderRadius"),
		Entry("a removed box border radius", "box", "border_radius", 5,
			remove("border_radius"), "BorderRadius"),
		Entry("a removed box stroke width", "box", "stroke_width", 0,
			remove("stroke_width"), "StrokeWidth"),
		Entry("a polygon stroke width set to no value", "polygon", "stroke_width", 4,
			set([]string{"stroke_width"}, nil), "StrokeWidth"),
	)

	DescribeTable("Should set a field inside a struct the symbol did not store",
		func(variant string, path []string, value any, want OmegaMatcher) {
			next := MustSucceed(schematic.Reduce(symbol(variant), set(path, value)))
			Expect(next.Nodes[0].Config.Variant).To(want)
		},
		Entry("a control state field", "button", []string{"control", "hidden"}, true,
			HaveField("Control.Hidden", BeTrue())),
		Entry("the items of the places", "button", []string{"places", "items"},
			[]map[string]any{
				{"item": "control", "side": "right"},
				{
					"item":  "label",
					"side":  "right",
					"nudge": map[string]any{"x": 4, "y": -2},
				},
			},
			HaveField("Places.Items", Equal([]schematic.PlacedItem{
				{Item: schematic.ItemKindControl, Side: spatial.LocationRight},
				{
					Item:  schematic.ItemKindLabel,
					Side:  spatial.LocationRight,
					Nudge: spatial.XY{X: 4, Y: -2},
				},
			}))),
		Entry("the sides of the places", "button", []string{"places", "sides"},
			[]map[string]any{{"side": "right", "direction": "y"}},
			HaveField("Places.Sides", Equal([]schematic.SideLayout{{
				Side:      spatial.LocationRight,
				Direction: spatial.DirectionY,
				Align:     schematic.SideAlignCenter,
			}}))),
		Entry("a dimensions field", "box", []string{"dimensions", "width"}, 3,
			SatisfyAll(
				HaveField("Dimensions.Width", BeEquivalentTo(3)),
				HaveField("Dimensions.Height", BeEquivalentTo(200)),
			)),
	)
})
