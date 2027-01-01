// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package versions_test

import (
	"slices"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	servicecolor "github.com/synnaxlabs/synnax/pkg/service/color"
	. "github.com/synnaxlabs/synnax/pkg/service/imex/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/schematic/symbol"
	"github.com/synnaxlabs/synnax/pkg/service/schematic/versions"
	texttestutil "github.com/synnaxlabs/synnax/pkg/service/text/testutil"
	vis "github.com/synnaxlabs/synnax/pkg/service/vis/versions/v0"
	"github.com/synnaxlabs/x/color"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/spatial"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("DecodeImExEnvelope", func() {
	decode := func(ctx SpecContext, path string) versions.Schematic {
		GinkgoHelper()
		return MustSucceed(versions.DecodeImExEnvelope(ctx, LoadEnvelope(path)))
	}

	nodeConfig := func(s versions.Schematic, key string) versions.NodeConfig {
		GinkgoHelper()
		i := slices.IndexFunc(
			s.Nodes,
			func(n versions.Node) bool { return n.Key == key },
		)
		Expect(i).ToNot(Equal(-1))
		return s.Nodes[i].Config
	}

	// valveConfig returns the symbol node that an imported valve node becomes.
	valveConfig := func(s versions.Schematic, node string) versions.SymbolNodeConfig {
		GinkgoHelper()
		cfg, ok := nodeConfig(s, node).Variant.(versions.SymbolNodeConfig)
		Expect(ok).To(BeTrue())
		Expect(cfg.Spec.Variant).To(Equal(symbol.BuiltinRef{Name: "valve"}))
		return cfg
	}

	defaultValve := versions.SymbolNodeConfig{
		Label: versions.LabelConfig{
			TextStyle:     texttestutil.Fixed(14, 450),
			Direction:     "x",
			MaxInlineSize: 150,
			Align:         "center",
		},
		Orientation: "left",
		Places: versions.Places{
			Items: []versions.PlacedItem{},
			Sides: []versions.SideLayout{},
		},
		Scale:            1,
		StalenessTimeout: 30 * telem.Second,
		Spec:             symbol.Ref{Variant: symbol.BuiltinRef{Name: "valve"}},
		States: []versions.StateBinding{{
			Key:    "active",
			Source: &versions.Source{Variant: versions.ChannelSource{}},
		}},
		Commands: []versions.CommandBinding{},
		Control:  &versions.ControlStateConfig{},
	}

	gaugeConfig := func(s versions.Schematic, node string) versions.GaugeNodeConfig {
		GinkgoHelper()
		cfg, ok := nodeConfig(s, node).Variant.(versions.GaugeNodeConfig)
		Expect(ok).To(BeTrue())
		return cfg
	}

	expectDefaultPipe := func(s versions.Schematic) {
		GinkgoHelper()
		Expect(s.Edges).To(HaveLen(1))
		Expect(s.Edges[0].Config).To(Equal(versions.EdgeConfig{
			Variant: versions.PipeEdgeConfig{
				SegmentedEdgeConfig: versions.SegmentedEdgeConfig{
					StalenessConfig: vis.StalenessConfig{
						StalenessTimeout: 30 * telem.Second,
					},
					Segments:    []versions.Segment{},
					StrokeWidth: 2,
					Label: versions.EdgeLabel{
						TextStyle: texttestutil.Builtin("Note"),
					},
				},
			},
		}))
	}

	expectNode := func(s versions.Schematic, key string, pos spatial.XY, z int16) {
		GinkgoHelper()
		Expect(s.Nodes).To(HaveLen(1))
		Expect(s.Nodes[0].Key).To(Equal(key))
		Expect(s.Nodes[0].Position).To(Equal(pos))
		Expect(s.Nodes[0].ZIndex).To(Equal(z))
	}

	It("Should lift a v8 envelope", func(ctx SpecContext) {
		sch := decode(ctx, "testdata/import_v8.json")
		expectNode(sch, "n1", spatial.XY{X: 1, Y: 2}, 4)
		// The file's only edge has no config and connects to a node it lacks.
		Expect(sch.Edges).To(BeEmpty())
		Expect(valveConfig(sch, "n1")).To(Equal(defaultValve))
	})

	It("Should lift a v11 envelope, moving configs onto nodes and edges", func(
		ctx SpecContext,
	) {
		sch := decode(ctx, "testdata/import_v11.json")
		Expect(sch.Nodes).To(HaveLen(2))
		Expect(valveConfig(sch, "n1").Scale).To(Equal(2.0))
		Expect(nodeConfig(sch, "n2").Variant).
			To(BeAssignableToTypeOf(versions.TankNodeConfig{}))
		Expect(sch.Edges).To(HaveLen(1))
		pipe, ok := sch.Edges[0].Config.Variant.(versions.PipeEdgeConfig)
		Expect(ok).To(BeTrue())
		Expect(pipe.StrokeColor).To(HaveValue(Equal(servicecolor.Ref{
			Variant: servicecolor.FixedRef{Value: MustSucceed(color.Parse("#ff0000"))},
		})))
	})

	It("Should decode a v0.62 export with its colors as fixed colors", func(
		ctx SpecContext,
	) {
		sch := decode(ctx, "testdata/import_v13.json")
		fixed := func(r uint8) servicecolor.Ref {
			return servicecolor.Ref{Variant: servicecolor.FixedRef{
				Value: color.Color{R: r, G: 29, B: 29, A: 255},
			}}
		}
		Expect(sch.Name).To(Equal("Test Schematic V13"))
		Expect(sch.Nodes).To(HaveLen(2))
		box, ok := sch.Nodes[0].Config.Variant.(versions.BoxNodeConfig)
		Expect(ok).To(BeTrue())
		Expect(box.StrokeColor).To(HaveValue(Equal(fixed(1))))
		Expect(box.FillColor).To(BeNil())
		value, ok := sch.Nodes[1].Config.Variant.(versions.ReadoutNodeConfig)
		Expect(ok).To(BeTrue())
		Expect(value.StrokeColor).To(HaveValue(Equal(fixed(2))))
		Expect(value.TextColor).To(HaveValue(Equal(fixed(3))))
		Expect(sch.Edges).To(HaveLen(1))
		pipe, ok := sch.Edges[0].Config.Variant.(versions.PipeEdgeConfig)
		Expect(ok).To(BeTrue())
		Expect(pipe.StrokeColor).To(HaveValue(Equal(fixed(5))))
	})

	It("Should move the lock of a group box in a v0.62 export onto its node", func(
		ctx SpecContext,
	) {
		sch := decode(ctx, "../testdata/released/v0.62.0/locked_groups.json")
		Expect(sch.Nodes).To(HaveLen(5))
		locked := set.New[string]()
		for _, n := range sch.Nodes {
			if n.Locked {
				locked.Add(n.Key)
			}
		}
		Expect(locked).To(Equal(set.New("locked")))
		var box versions.GroupBoxNodeConfig
		box.SetDefaults()
		box.Label.Hidden = true
		box.Padding = &versions.Padding{Top: 40, Right: 20, Bottom: 20, Left: 20}
		Expect(nodeConfig(sch, "locked").Variant).To(Equal(box))
	})

	It("Should lift a v7 envelope, dropping measured", func(ctx SpecContext) {
		sch := decode(ctx, "testdata/import_v7.json")
		expectNode(sch, "n1", spatial.XY{X: 1, Y: 2}, 4)
		// The file's only edge has no config and connects to a node it lacks.
		Expect(sch.Edges).To(BeEmpty())
		Expect(valveConfig(sch, "n1")).To(Equal(defaultValve))
	})

	DescribeTable("Should restate a legacy scale as a vertical bar without its gutter",
		func(ctx SpecContext, path string) {
			sch := decode(ctx, path)
			cfg, ok := nodeConfig(sch, "s1").Variant.(versions.ScaleNodeConfig)
			Expect(ok).To(BeTrue())
			Expect(cfg.Orientation).To(BeEquivalentTo("top"))
			Expect(cfg.BarWidth).To(HaveValue(BeEquivalentTo(34)))
			Expect(cfg.Length).To(BeEquivalentTo(160))
		},
		Entry("server v7 export", "testdata/import_v7_scale.json"),
		Entry("Console export", "testdata/import_console_scale.json"),
	)

	It("Should decode the camelCase Console export", func(ctx SpecContext) {
		sch := decode(ctx, "testdata/import_typed_console.json")
		Expect(sch.Nodes[0].ZIndex).To(Equal(int16(4)))
		Expect(sch.Edges).To(BeEmpty())
		Expect(valveConfig(sch, "n1").OnClickDelay).To(Equal(2 * telem.Millisecond))
	})

	It("Should lift a Console state through the legacy chain", func(ctx SpecContext) {
		sch := decode(ctx, "testdata/import_v3_state.json")
		Expect(sch.Nodes[0].ZIndex).To(Equal(int16(3)))
		Expect(sch.Edges).To(BeEmpty())
		Expect(valveConfig(sch, "n1").Color).To(HaveValue(Equal(servicecolor.Ref{
			Variant: servicecolor.FixedRef{Value: MustSucceed(color.Parse("#ff0000"))},
		})))
	})

	// The fixtures below are schematics a shipped Console exported.
	DescribeTable("Should lift a typed Console export through the legacy chain",
		func(ctx SpecContext, path string, nodes int) {
			s := decode(ctx, path)
			Expect(s.Nodes).To(HaveLen(nodes))
			// The Console's per-node render state — id, type, selected, measured — does
			// not survive: a stored node keeps only key, position, and z-index.
			for _, n := range s.Nodes {
				Expect(n.Key).ToNot(BeEmpty())
			}
		},
		Entry("version 3", "testdata/import_console_v3_typed.json", 3),
		Entry("version 4, which added authority",
			"testdata/import_console_v4_typed.json", 0),
		Entry("version 5, which added mode and toolbar",
			"testdata/import_console_v5_typed.json", 2),
	)

	It("Should move each node's config onto the node", func(ctx SpecContext) {
		s := decode(ctx, "testdata/import_console_v3_typed.json")
		for _, key := range []string{"fTQJC5PIv7u", "0hBxSpgF0u6", "KJl7SWknO4T"} {
			Expect(nodeConfig(s, key).Variant).ToNot(BeNil())
		}
	})

	It("Should carry a node's position and stacking order", func(ctx SpecContext) {
		s := decode(ctx, "testdata/import_console_v5_typed.json")
		Expect(s.Nodes[0].Key).To(Equal("eoK9e4MhHgb"))
		Expect(s.Nodes[0].Position.X).To(Equal(169.0))
		Expect(s.Nodes[0].Position.Y).To(Equal(474.0))
		Expect(s.Nodes[0].ZIndex).To(BeEquivalentTo(2))
	})

	// The Console wrote state versions 0 through 5. The fixtures below reproduce the
	// two earliest, whose schemas came out of the Console source at the release that
	// wrote them.
	It("Should lift the earliest Console state", func(ctx SpecContext) {
		s := decode(ctx, "testdata/import_v0_state.json")
		Expect(s.Nodes).To(HaveLen(2))
		Expect(s.Nodes[0].Key).To(Equal("n1"))
		Expect(s.Nodes[0].Position.X).To(Equal(120.0))
		Expect(s.Nodes[0].ZIndex).To(BeEquivalentTo(2))
		// The state's only edge carries no data bag, so it gets the default pipe.
		expectDefaultPipe(s)
		Expect(nodeConfig(s, "n1").Variant).ToNot(BeNil())
	})

	It("Should lift the Console state that added a legend", func(ctx SpecContext) {
		// A legend is Console render state, so it reaches no stored field; the rest of
		// the document must survive the version bump untouched.
		s := decode(ctx, "testdata/import_v1_state.json")
		Expect(s.Nodes).To(HaveLen(2))
		expectDefaultPipe(s)
		Expect(nodeConfig(s, "n1").Variant).ToNot(BeNil())
		Expect(nodeConfig(s, "n2").Variant).ToNot(BeNil())
	})

	DescribeTable("Should keep an explicit zero and default an omitted field", func(
		ctx SpecContext,
		path string,
	) {
		sch := decode(ctx, path)
		Expect(gaugeConfig(sch, "g1").Bounds).
			To(Equal(spatial.Endpoints{Lower: -10, Upper: 0}))
		Expect(gaugeConfig(sch, "g2").Bounds).
			To(Equal(spatial.Endpoints{Lower: 0, Upper: 100}))
	},
		Entry("current version", "testdata/import_v10_zeros.json"),
		Entry("older version", "testdata/import_v8_zeros.json"),
	)

	DescribeTable(
		"Should import a zero scale as 1, a zero timeout as 30s, and keep other zeros",
		func(ctx SpecContext, path string) {
			sch := decode(ctx, path)
			valve := valveConfig(sch, "v1")
			Expect(valve.Scale).To(Equal(1.0))
			Expect(valve.StalenessTimeout).To(Equal(30 * telem.Second))
			Expect(gaugeConfig(sch, "g1").Bounds).
				To(Equal(spatial.Endpoints{Lower: -10, Upper: 0}))
		},
		Entry("current version", "testdata/import_v10_zero_scale.json"),
		Entry("older version", "testdata/import_v8_zero_scale.json"),
	)

	It("Should drop the key on the wire", func(ctx SpecContext) {
		Expect(decode(ctx, "testdata/import_v7.json").Key).To(Equal(uuid.Nil()))
	})

	It("Should take the name from the envelope header", func(ctx SpecContext) {
		env := LoadEnvelope("testdata/import_v3_state.json")
		env.Name = "Renamed"
		Expect(MustSucceed(versions.DecodeImExEnvelope(ctx, env)).Name).
			To(Equal("Renamed"))
	})

	DescribeTable("Should set the wrap width of each symbol in a v10 envelope",
		func(ctx SpecContext, key string, width uint16) {
			sch := decode(ctx, "testdata/import_v10_button.json")
			i := slices.IndexFunc(sch.Nodes, func(n versions.Node) bool {
				return n.Key == key
			})
			Expect(i).ToNot(Equal(-1))
			Expect(sch.Nodes[i].Config.Variant).To(HaveField(
				"LabeledConfig.Label.MaxInlineSize", Equal(width),
			))
		},
		Entry("A button with no wrap width", "n1", uint16(65535)),
		Entry("A button with a wrap width", "n2", uint16(80)),
		Entry("An input", "n3", uint16(150)),
	)

	It("Should reject a v8 envelope holding a config the union rejects", func(
		ctx SpecContext,
	) {
		Expect(versions.DecodeImExEnvelope(
			ctx, LoadEnvelope("testdata/import_v8_rejected.json"),
		)).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("node n1")),
		))
	})

	It("Should reject a version newer than Latest", func(ctx SpecContext) {
		Expect(versions.DecodeImExEnvelope(
			ctx, LoadEnvelope("testdata/import_bad_version.json"),
		)).Error().To(SatisfyAll(
			MatchError(
				ContainSubstring(`this Core supports "schematic" up to version`),
			),
			MatchError(ContainSubstring("the file has version 99")),
		))
	})

	It("Should reject a body carrying no schematic structure", func(ctx SpecContext) {
		Expect(versions.DecodeImExEnvelope(
			ctx, LoadEnvelope("testdata/import_unrecognized.json"),
		)).Error().To(MatchError(ContainSubstring(
			`file is not a schematic: no "props" field`,
		)))
	})

	// The typed export names its per-node bag configs, so the state chain's props
	// marker would reject every valid one.
	It("Should reject a typed export carrying no schematic structure", func(
		ctx SpecContext,
	) {
		Expect(versions.DecodeImExEnvelope(
			ctx, LoadEnvelope("testdata/import_unrecognized_typed.json"),
		)).Error().To(MatchError(ContainSubstring(
			`file is not a schematic: no "configs" field`,
		)))
	})
})
