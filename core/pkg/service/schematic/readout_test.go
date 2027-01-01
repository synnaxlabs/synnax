// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package schematic_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	servicecolor "github.com/synnaxlabs/synnax/pkg/service/color"
	"github.com/synnaxlabs/synnax/pkg/service/enumeration"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	. "github.com/synnaxlabs/synnax/pkg/service/imex/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/schematic"
	v13 "github.com/synnaxlabs/synnax/pkg/service/schematic/versions/v13"
	"github.com/synnaxlabs/synnax/pkg/service/text"
	texttestutil "github.com/synnaxlabs/synnax/pkg/service/text/testutil"
	"github.com/synnaxlabs/x/color"
	"github.com/synnaxlabs/x/defaults"
	"github.com/synnaxlabs/x/notation"
	"github.com/synnaxlabs/x/spatial"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Readouts that core/v0.62.0 stored", func() {
	const (
		number = 1048583
		words  = 1048584
		states = 1048585
	)
	paint := func(r, g, b uint8) *servicecolor.Ref {
		return &servicecolor.Ref{Variant: servicecolor.FixedRef{
			Value: color.Color{R: r, G: g, B: b, A: 255},
		}}
	}
	blue := paint(0x37, 0x74, 0xd0)
	readout := func(set func(*schematic.ReadoutNodeConfig)) schematic.ReadoutNodeConfig {
		cfg := defaults.Fill(schematic.ReadoutNodeConfig{})
		cfg.TextStyle = texttestutil.Fixed(16, 400)
		cfg.Label.TextStyle = texttestutil.Fixed(14, 450)
		cfg.Places = noPlaces()
		set(&cfg)
		return cfg
	}
	indicator := func(
		style text.Ref,
		set func(*schematic.ReadoutNodeConfig),
	) schematic.ReadoutNodeConfig {
		return readout(func(c *schematic.ReadoutNodeConfig) {
			c.Channel = states
			c.TextStyle = style
			c.InlineSize = new(uint16(98))
			set(c)
		})
	}
	// outlined is an indicator of the fixture that differs from the next only in size.
	outlined := func(size uint8, weight uint16) schematic.ReadoutNodeConfig {
		return indicator(
			texttestutil.Fixed(size, weight),
			func(c *schematic.ReadoutNodeConfig) {
				c.StrokeColor = blue
				c.StalenessTimeout = 6 * telem.Second
			},
		)
	}
	placed := func(side spatial.Location) schematic.Places {
		p := noPlaces()
		p.Items = append(
			p.Items,
			schematic.PlacedItem{Item: schematic.ItemKindLabel, Side: side},
		)
		return p
	}
	medium := texttestutil.Fixed(16, 500)
	// expected holds the readout of each node of the fixture, with no enumeration.
	expected := map[string]schematic.ReadoutNodeConfig{
		"value-full": readout(func(c *schematic.ReadoutNodeConfig) {
			c.Places = placed(spatial.LocationBottom)
			c.Label.TextStyle = texttestutil.Fixed(13, 400)
			c.Label.MaxInlineSize = 90
			c.Label.Align = schematic.FlexAlignmentStart
			c.Orientation = spatial.OuterLocationRight
			c.Channel = number
			c.RollingAverage = 5
			c.Precision = new(uint8(3))
			c.Notation = notation.NotationScientific
			c.StalenessTimeout = 10 * telem.Second
			c.StrokeColor = blue
			c.TextColor = paint(0xd0, 0x37, 0x2f)
			c.Units = "kPa"
			c.InlineSize = new(uint16(161))
			c.TextStyle = texttestutil.Fixed(21, 400)
			c.Redline = color.Scale{Smooth: true, Bands: []color.Band{
				{Key: "low", Threshold: 0, Color: color.Color{G: 255, A: 0x40}},
				{
					Key:       "high",
					Threshold: 80,
					Color:     color.Color{R: 255, A: 0x80},
					Flashing:  true,
				},
			}}
		}),
		"value-plain": readout(func(*schematic.ReadoutNodeConfig) {}),
		"value-turned": readout(func(c *schematic.ReadoutNodeConfig) {
			c.Orientation = spatial.OuterLocationTop
			c.Channel = number
			c.Units = "psi"
		}),
		"value-narrow": readout(func(c *schematic.ReadoutNodeConfig) {
			c.Channel = number
			c.InlineSize = new(uint16(1))
			c.TextStyle = texttestutil.Fixed(12, 400)
		}),
		"text-full": readout(func(c *schematic.ReadoutNodeConfig) {
			c.Places = placed(spatial.LocationLeft)
			c.Label.Direction = spatial.DirectionY
			c.Orientation = spatial.OuterLocationBottom
			c.Channel = words
			c.StalenessTimeout = 7 * telem.Second
			c.StrokeColor = paint(0x1a, 0x7f, 0x37)
			c.TextColor = paint(0x82, 0x50, 0xdf)
			c.InlineSize = new(uint16(158))
			c.TextStyle = texttestutil.Fixed(27, 400)
		}),
		"text-plain": readout(func(c *schematic.ReadoutNodeConfig) {
			c.InlineSize = new(uint16(98))
		}),
		"text-narrow": readout(func(c *schematic.ReadoutNodeConfig) {
			c.Channel = words
			c.InlineSize = new(uint16(1))
		}),
		"text-two": readout(func(c *schematic.ReadoutNodeConfig) {
			c.Channel = words
			c.InlineSize = new(uint16(1))
		}),
		"state-tiny":   outlined(12, 400),
		"state-small":  outlined(14, 450),
		"state-medium": outlined(16, 500),
		"state-large":  outlined(21, 500),
		"state-huge":   outlined(27, 500),
		"state-turned": indicator(medium, func(c *schematic.ReadoutNodeConfig) {
			c.InlineSize = new(uint16(138))
		}),
		"state-empty": indicator(medium, func(*schematic.ReadoutNodeConfig) {}),
		"state-narrow": indicator(medium, func(c *schematic.ReadoutNodeConfig) {
			c.InlineSize = new(uint16(1))
		}),
	}
	// options holds how many options each state indicator of the fixture had.
	options := map[string]int{
		"state-tiny":   4,
		"state-small":  4,
		"state-medium": 4,
		"state-large":  4,
		"state-huge":   4,
		"state-turned": 2,
		"state-narrow": 2,
	}
	// expectReadouts asserts that s holds the readouts of the fixture and returns the
	// enumeration of each one that has any. An import keeps a channel only when the
	// Core holds its key, and the specs of this suite share one Core.
	expectReadouts := func(
		s schematic.Schematic,
		imported bool,
	) map[string]enumeration.Key {
		GinkgoHelper()
		keys := make(map[string]enumeration.Key, len(options))
		found := 0
		for _, n := range s.Nodes {
			want, ok := expected[n.Key]
			if !ok {
				continue
			}
			found++
			got, ok := n.Config.Variant.(schematic.ReadoutNodeConfig)
			Expect(ok).To(BeTrue(), n.Key)
			if _, ok := options[n.Key]; ok {
				Expect(got.Enumeration).ToNot(BeNil(), n.Key)
				keys[n.Key] = *got.Enumeration
				got.Enumeration = nil
			}
			if len(got.Redline.Bands) == 0 {
				got.Redline.Bands = nil
			}
			if imported {
				Expect(got.Channel).To(BeElementOf(want.Channel, channel.Key(0)), n.Key)
				want.Channel = got.Channel
			}
			Expect(got).To(Equal(want), n.Key)
		}
		Expect(found).To(Equal(len(expected)))
		return keys
	}

	// expectGauges asserts that s holds the gauge and the scale of the fixture, which
	// stored no colors. The bar of the scale was 34 by 160 at (220, 480).
	expectGauges := func(s schematic.Schematic) {
		GinkgoHelper()
		at := func(key string) schematic.Node {
			GinkgoHelper()
			n, ok := lo.Find(
				s.Nodes,
				func(n schematic.Node) bool { return n.Key == key },
			)
			Expect(ok).To(BeTrue(), key)
			return n
		}
		pink := &servicecolor.Ref{Variant: servicecolor.NamedRef{
			Key: servicecolor.Builtins()[0].Key,
		}}
		label := func(c *schematic.LabeledConfig) {
			c.Label.TextStyle = texttestutil.Fixed(14, 450)
			c.Places = noPlaces()
		}
		node := at("gauge")
		Expect(node.Position).To(Equal(spatial.XY{X: 0, Y: 480}))
		gauge := as[schematic.GaugeNodeConfig](node.Config.Variant)
		wantGauge := defaults.Fill(schematic.GaugeNodeConfig{})
		label(&wantGauge.LabeledConfig)
		wantGauge.Channel, wantGauge.Units = gauge.Channel, "%"
		wantGauge.Shape = schematic.GaugeShapeThreeQuarters
		wantGauge.Size = schematic.ComponentSizeSmall
		wantGauge.BarWidth, wantGauge.BarColor = new(uint16(10)), pink
		Expect(gauge).To(Equal(wantGauge))
		node = at("scale")
		Expect(node.Position).To(Equal(spatial.XY{X: 172, Y: 450}))
		scale := as[schematic.ScaleNodeConfig](node.Config.Variant)
		wantScale := defaults.Fill(schematic.ScaleNodeConfig{})
		label(&wantScale.LabeledConfig)
		wantScale.Channel = scale.Channel
		wantScale.BarWidth, wantScale.BarColor = new(uint16(34)), pink
		wantScale.Length = 160
		Expect(scale).To(Equal(wantScale))
		Expect([]channel.Key{gauge.Channel, scale.Channel}).
			To(HaveEach(BeElementOf(channel.Key(number), channel.Key(0))))
	}

	It("Should turn each value, string display, and state indicator into a readout",
		func(ctx SpecContext) {
			db := openShipped(ctx)
			stored := decodeReleased[v13.Schematic]("readouts.hex")
			Expect(gorp.NewCreate[v13.Key, *v13.Schematic]().
				Entry(&stored).
				Exec(ctx, db)).To(Succeed())
			openService(ctx, db)
			s := retrieveSchematic(ctx, db, stored.Key)
			keys := expectReadouts(s, false)
			expectGauges(s)
			for node, count := range options {
				var e enumeration.Enumeration
				Expect(gorp.BindValue(
					gorp.NewRetrieve[enumeration.Key, *enumeration.Enumeration]().
						Where(gorp.MatchKeys[enumeration.Key, *enumeration.Enumeration](
							keys[node],
						)), &e,
				).Exec(ctx, db)).To(Succeed())
				Expect(e.Entries).To(HaveLen(count), node)
				Expect(e.Name).To(HavePrefix("Readout: "), node)
			}
			Expect(s.Edges).To(HaveLen(len(stored.Edges)))
			for i, e := range s.Edges {
				Expect(e.Source).To(Equal(stored.Edges[i].Source))
				Expect(e.Target).To(Equal(stored.Edges[i].Target))
			}
		})

	It("Should turn each one in an exported file into a readout",
		func(ctx SpecContext) {
			var id resource.ID
			Expect(db.WithTx(ctx, func(tx gorp.Tx) (err error) {
				id, err = imexSvc.Import(
					ctx,
					tx,
					LoadEnvelope("testdata/released/v0.62.0/readouts.json"),
					imex.ImportOptions{
						Parent:        proj.ResourceID(),
						RenameIfTaken: true,
					},
				)
				return err
			})).To(Succeed())
			s := retrieveSchematic(ctx, db, MustSucceed(uuid.Parse(id.Key)))
			expectReadouts(s, true)
			expectGauges(s)
		})
})
