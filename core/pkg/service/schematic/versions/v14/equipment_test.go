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
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	channel "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v0"
	enumerationv1 "github.com/synnaxlabs/synnax/pkg/service/enumeration/versions/v1"
	symbolv4 "github.com/synnaxlabs/synnax/pkg/service/schematic/symbol/versions/v4"
	symbol "github.com/synnaxlabs/synnax/pkg/service/schematic/symbol/versions/v5"
	v13 "github.com/synnaxlabs/synnax/pkg/service/schematic/versions/v13"
	v14 "github.com/synnaxlabs/synnax/pkg/service/schematic/versions/v14"
	"github.com/synnaxlabs/x/defaults"
	"github.com/synnaxlabs/x/errors"
	spatial "github.com/synnaxlabs/x/spatial/versions/v0"
	telem "github.com/synnaxlabs/x/telem/versions/v0"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("SymbolNode", func() {
	convert := func(ctx SpecContext, v v13.NodeConfigVariant) v14.SymbolNodeConfig {
		GinkgoHelper()
		n, ok := MustSucceed2(v14.SymbolNode(ctx, v13.NodeConfig{Variant: v}))
		Expect(ok).To(BeTrue())
		return n
	}

	// expected returns a node of the named built-in with no bindings, the defaults of a
	// stored node, and a label in the look it had.
	expected := func(name string) v14.SymbolNodeConfig {
		n := defaults.Fill(v14.SymbolNodeConfig{})
		n.Spec = symbol.Ref{Variant: symbol.BuiltinRef{Name: name}}
		n.States, n.Commands = []v14.StateBinding{}, []v14.CommandBinding{}
		n.Places = unplaced
		n.Label.TextStyle = fixedText(14, 450)
		return n
	}

	active := func(source v14.SourceVariant) []v14.StateBinding {
		return []v14.StateBinding{{Key: "active", Source: &v14.Source{Variant: source}}}
	}

	within := func(lower, upper float64) *symbol.Matcher {
		b := spatial.Bounds{Lower: lower, Upper: upper}
		return &symbol.Matcher{Variant: symbol.WithinMatcher{Bounds: b}}
	}

	It(
		"Should draw a static picture as its built-in with no bindings",
		func(ctx SpecContext) {
			in := defaults.Fill(v13.FilterNodeConfig{})
			in.Scale, in.StrokeColor = 1.5, shade(1)
			want := expected("filter")
			want.Scale, want.Color = 1.5, fixed(1)
			Expect(convert(ctx, in)).To(Equal(want))
		},
	)

	It(
		"Should bind the active state of a toggle to its channels",
		func(ctx SpecContext) {
			in := defaults.Fill(v13.PumpNodeConfig{})
			in.StateChannel, in.CommandChannel = 1, 2
			in.StalenessTimeout, in.StalenessColor = 10*telem.Second, shade(3)
			in.OnClickDelay = 500 * telem.Millisecond
			in.Control.ChipHidden, in.Control.IndicatorHidden = true, true
			in.StrokeColor = shade(2)
			want := expected("pump")
			want.StalenessTimeout = 10 * telem.Second
			want.OnClickDelay = 500 * telem.Millisecond
			want.Control = &v14.ControlStateConfig{Hidden: true}
			want.Color = fixed(2)
			state, command := channel.Key(1), channel.Key(2)
			want.States = active(v14.ChannelSource{Key: &state, Command: &command})
			Expect(convert(ctx, in)).To(Equal(want))
		},
	)

	It(
		"Should give a toggle with no channels a source with no keys",
		func(ctx SpecContext) {
			in := defaults.Fill(v13.ValveNodeConfig{})
			Expect(convert(ctx, in).States).To(Equal(active(v14.ChannelSource{})))
		},
	)

	DescribeTable(
		"Should draw a solenoid valve as the built-in of its kind",
		func(ctx SpecContext,
			normallyOpen bool,
			name string,
		) {
			in := defaults.Fill(v13.SolenoidValveNodeConfig{NormallyOpen: normallyOpen})
			in.StateChannel = 1
			n := convert(ctx, in)
			Expect(n.Spec.Variant).To(Equal(symbol.BuiltinRef{Name: name}))
			state := channel.Key(1)
			Expect(n.States).To(Equal(active(v14.ChannelSource{Key: &state})))
		},
		Entry("normally closed", false, "solenoid_valve"),
		Entry("normally open", true, "normally_open_solenoid_valve"),
	)

	DescribeTable(
		"Should hold the state of a local valve in the node",
		func(ctx SpecContext,
			enabled, clickable bool,
			value float64,
		) {
			in := defaults.Fill(v13.ManualValveNodeConfig{})
			in.Enabled, in.Clickable = enabled, clickable
			want := expected("manual_valve")
			want.States = active(v14.LocalSource{Value: value})
			want.Disabled = !clickable
			Expect(convert(ctx, in)).To(Equal(want))
		},
		Entry("off and fixed", false, false, 0.0),
		Entry("off and clickable", false, true, 0.0),
		Entry("on and fixed", true, false, 1.0),
		Entry("on and clickable", true, true, 1.0),
	)

	DescribeTable(
		"Should bind a light to its channel with a differing threshold",
		func(ctx SpecContext,
			threshold *spatial.Bounds,
			match *symbol.Matcher,
		) {
			in := defaults.Fill(v13.LightNodeConfig{Channel: 1, Threshold: threshold})
			want := expected("light")
			value := channel.Key(1)
			want.States = active(v14.ChannelSource{Key: &value})
			want.States[0].Match = match
			Expect(convert(ctx, in)).To(Equal(want))
		},
		Entry("no threshold", nil, nil),
		Entry("the built-in's threshold", &spatial.Bounds{Lower: 0.9, Upper: 1.1}, nil),
		Entry(
			"a differing threshold",
			&spatial.Bounds{Lower: 10, Upper: 20},
			within(10, 20),
		),
		Entry(
			"an inverted threshold",
			&spatial.Bounds{Lower: 20, Upper: 10},
			within(10, 20),
		),
		Entry("an empty threshold", &spatial.Bounds{Lower: 5, Upper: 5}, nil),
	)

	It(
		"Should draw a custom actuator as its symbol, bound as a toggle",
		func(ctx SpecContext) {
			key := uuid.New()
			in := defaults.Fill(v13.CustomActuatorNodeConfig{SpecKey: key.String()})
			in.StateChannel, in.CommandChannel = 1, 2
			n := convert(ctx, in)
			Expect(n.Spec.Variant).To(Equal(symbol.CustomRef{Key: key}))
			state, command := channel.Key(1), channel.Key(2)
			Expect(
				n.States,
			).To(Equal(active(v14.ChannelSource{Key: &state, Command: &command})))
			Expect(n.Color).To(BeNil())
		},
	)

	It(
		"Should draw a custom static as its symbol, with no source",
		func(ctx SpecContext) {
			key := uuid.New()
			n := convert(
				ctx,
				defaults.Fill(v13.CustomStaticNodeConfig{SpecKey: key.String()}),
			)
			Expect(n.Spec.Variant).To(Equal(symbol.CustomRef{Key: key}))
			Expect(n.States).To(Equal([]v14.StateBinding{{Key: "active"}}))
		},
	)

	It(
		"Should give a custom node whose spec key is not a key a missing symbol",
		func(ctx SpecContext) {
			n := convert(
				ctx,
				defaults.Fill(v13.CustomStaticNodeConfig{SpecKey: "tank"}),
			)
			Expect(n.Spec.Variant).To(Equal(symbol.MissingRef{Key: "tank"}))
		},
	)

	DescribeTable(
		"Should drop what only the records of a migration draw",
		func(ctx SpecContext, drawn, plain v13.NodeConfigVariant) {
			Expect(convert(ctx, drawn)).To(Equal(convert(ctx, plain)))
		},
		Entry(
			"the on color of a light",
			v13.LightNodeConfig{OnColor: shade(1)},
			v13.LightNodeConfig{},
		),
		Entry(
			"the overrides of a custom actuator",
			v13.CustomActuatorNodeConfig{StateOverrides: []symbolv4.State{{Key: "on"}}},
			v13.CustomActuatorNodeConfig{},
		),
		Entry(
			"the overrides of a custom static",
			v13.CustomStaticNodeConfig{StateOverrides: []symbolv4.State{{Key: "on"}}},
			v13.CustomStaticNodeConfig{},
		),
	)

	DescribeTable(
		"Should leave a node with no symbol",
		func(ctx SpecContext, v v13.NodeConfigVariant) {
			_, ok := MustSucceed2(v14.SymbolNode(ctx, v13.NodeConfig{Variant: v}))
			Expect(ok).To(BeFalse())
		},
		Entry("a box", v13.BoxNodeConfig{}),
		Entry("a group box with one field", v13.GroupBoxNodeConfig{Locked: true}),
	)
})

var _ = Describe("InternLights", func() {
	var (
		calls []interned
		keys  []enumerationv1.Key
	)
	BeforeEach(func() { calls, keys = nil, nil })
	var intern symbol.Intern = func(
		_ context.Context,
		name string,
		entries []enumerationv1.Entry,
	) (enumerationv1.Enumeration, error) {
		key := uuid.New()
		calls = append(calls, interned{name: name, entries: entries})
		keys = append(keys, key)
		return enumerationv1.Enumeration{Key: key}, nil
	}
	// lift returns a schematic named Panel with a light for each config, lifted to v14.
	lift := func(ctx SpecContext, lights ...v13.LightNodeConfig) (v14.Schematic, v13.Schematic) {
		GinkgoHelper()
		old := v13.Schematic{Name: "Panel"}
		for i, l := range lights {
			old.Nodes = append(old.Nodes, v13.Node{
				Key:    []string{"pump", "fan"}[i],
				Config: v13.NodeConfig{Variant: defaults.Fill(l)},
			})
		}
		return MustSucceed(v14.MigrateSchematic(ctx, old)), old
	}

	It("Should give each light with an on color an enumeration with On in that "+
		"color, named for its label or the schematic", func(ctx SpecContext) {
		pump := v13.LightNodeConfig{OnColor: shade(1)}
		pump.Label.Label = "Pump"
		s, old := lift(ctx, pump, v13.LightNodeConfig{OnColor: shade(2)})
		Expect(v14.InternLights(ctx, &s, old, intern)).To(Succeed())
		Expect(calls).To(HaveLen(2))
		Expect(calls[0].name).To(Equal("Light: Pump"))
		Expect(calls[1].name).To(Equal("Light: Panel"))
		Expect(calls[0].entries).To(Equal([]enumerationv1.Entry{
			{Key: "off", Value: 0, Name: "Off"},
			{Key: "on", Value: 1, Name: "On", Color: fixed(1)},
		}))
		n, ok := s.Nodes[0].Config.Variant.(v14.SymbolNodeConfig)
		Expect(ok).To(BeTrue())
		Expect(n.Spec.Variant).To(Equal(symbol.BuiltinRef{Name: "light"}))
		Expect(n.States[0].Enumeration).To(HaveValue(Equal(keys[0])))
	})

	It("Should keep the side of a label that a person moved", func(ctx SpecContext) {
		pump := defaults.Fill(v13.LightNodeConfig{OnColor: shade(1)})
		pump.Label.Orientation = spatial.LocationRight
		s, old := lift(ctx, pump)
		Expect(v14.InternLights(ctx, &s, old, intern)).To(Succeed())
		n, ok := s.Nodes[0].Config.Variant.(v14.SymbolNodeConfig)
		Expect(ok).To(BeTrue())
		Expect(n.States[0].Enumeration).To(HaveValue(Equal(keys[0])))
		Expect(n.Places.Items).To(Equal([]v14.PlacedItem{
			{Item: v14.ItemKindLabel, Side: spatial.LocationRight},
		}))
	})

	It("Should leave a light with no on color", func(ctx SpecContext) {
		s, old := lift(ctx, v13.LightNodeConfig{})
		before := s.Nodes[0]
		Expect(v14.InternLights(ctx, &s, old, intern)).To(Succeed())
		Expect(calls).To(BeEmpty())
		Expect(s.Nodes[0]).To(Equal(before))
	})

	It("Should name the node of a light whose enumeration the intern refuses",
		func(ctx SpecContext) {
			s, old := lift(ctx, v13.LightNodeConfig{OnColor: shade(1)})
			refused := errors.New("refused")
			Expect(v14.InternLights(ctx, &s, old, func(
				context.Context,
				string,
				[]enumerationv1.Entry,
			) (enumerationv1.Enumeration, error) {
				return enumerationv1.Enumeration{}, refused
			})).To(And(
				MatchError(refused),
				MatchError(ContainSubstring("node pump")),
			))
		})
})
