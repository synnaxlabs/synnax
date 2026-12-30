// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package service_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/color"
	"github.com/synnaxlabs/synnax/pkg/service/enumeration"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/scale"
	"github.com/synnaxlabs/synnax/pkg/service/schematic"
	"github.com/synnaxlabs/synnax/pkg/service/schematic/symbol"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/synnax/pkg/service/text"
	xcolor "github.com/synnaxlabs/x/color"
	"github.com/synnaxlabs/x/curve"
	"github.com/synnaxlabs/x/defaults"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Shared items of a project", func() {
	var (
		db              *gorp.DB
		l               *service.Layer
		stand           project.Project
		palette, valves group.Group
		coolant         color.Named
		valve           symbol.Symbol
		modes           enumeration.Enumeration
		pressure        scale.Scale
		banner          text.Style
		flowMeter       icd.ICD
	)
	write := func(ctx SpecContext, f func(gorp.Tx) error) {
		GinkgoHelper()
		Expect(db.WithTx(ctx, f)).To(Succeed())
	}
	storedColor := func(ctx SpecContext) (n color.Named) {
		GinkgoHelper()
		Expect(l.Color.NewRetrieve().
			Where(color.MatchKeys(coolant.Key)).
			Entry(&n).
			Exec(ctx, db)).To(Succeed())
		return n
	}
	storedSymbol := func(ctx SpecContext) (s symbol.Symbol) {
		GinkgoHelper()
		Expect(l.Schematic.Symbol.NewRetrieve().
			Where(symbol.MatchKeys(valve.Key)).
			Entry(&s).
			Exec(ctx, db)).To(Succeed())
		return s
	}
	BeforeEach(func(ctx SpecContext) {
		node := testutil.NewNode(ctx)
		db = node.DB
		l = MustOpenContext(layer.Open(ctx, node))
		stand = project.Project{Name: "stand_3"}
		write(ctx, func(tx gorp.Tx) error {
			return l.Project.NewWriter(tx).Create(ctx, &stand)
		})
		palette = group.Group{
			Name:   "Coolants",
			Scope:  resource.TypeColor,
			Parent: new(stand.ResourceID()),
		}
		valves = group.Group{
			Name:   "Valves",
			Scope:  resource.TypeSchematicSymbol,
			Parent: new(stand.ResourceID()),
		}
		write(ctx, func(tx gorp.Tx) error {
			w := l.Group.NewWriter(tx)
			if err := w.Create(ctx, &palette); err != nil {
				return err
			}
			return w.Create(ctx, &valves)
		})
		coolant = color.Named{
			Name:  "Helium",
			Light: xcolor.Color{B: 255, A: 255},
			Group: &palette.Key,
		}
		valve = defaults.Fill(symbol.Symbol{
			Name: "Relief valve",
			Data: symbol.Spec{
				Drawing: symbol.Drawing{Variant: symbol.SVGDrawing{Markup: "<svg/>"}},
			},
			Group: &valves.Key,
		})
		created := []enumeration.Enumeration{{Name: "Mode", Project: &stand.Key}}
		scales := []scale.Scale{{
			Name:    "PT-104",
			Curve:   curve.Curve{Variant: curve.LinearCurve{Slope: 125}},
			Project: &stand.Key,
		}}
		styles := []text.Style{{
			Name:    "Banner",
			Size:    33,
			Weight:  600,
			Project: &stand.Key,
		}}
		flowMeter = icd.ICD{Name: "Flow meter", Project: &stand.Key}
		write(ctx, func(tx gorp.Tx) error {
			if err := l.Color.NewWriter(tx).Create(ctx, &coolant); err != nil {
				return err
			}
			if err := l.Schematic.Symbol.NewWriter(tx).Create(ctx, &valve); err != nil {
				return err
			}
			if err := l.Enumeration.NewWriter(tx).
				CreateMany(ctx, created); err != nil {
				return err
			}
			if err := l.Scale.NewWriter(tx).CreateMany(ctx, scales); err != nil {
				return err
			}
			if err := l.Text.NewWriter(tx).CreateMany(ctx, styles); err != nil {
				return err
			}
			return l.ICD.NewWriter(tx).Create(ctx, &flowMeter)
		})
		modes = created[0]
		pressure = scales[0]
		banner = styles[0]
	})

	It("Should move the colors and symbols of a group that moves to a project", func(
		ctx SpecContext,
	) {
		other := project.Project{Name: "stand_4"}
		write(ctx, func(tx gorp.Tx) error {
			if err := l.Project.NewWriter(tx).Create(ctx, &other); err != nil {
				return err
			}
			return l.Group.NewWriter(tx).
				SetParent(ctx, new(other.ResourceID()), palette.Key, valves.Key)
		})
		Expect(storedColor(ctx).Project).To(Equal(&other.Key))
		Expect(storedSymbol(ctx).Project).To(Equal(&other.Key))
	})

	It("Should make the colors and symbols of a group Core-wide with it", func(
		ctx SpecContext,
	) {
		write(ctx, func(tx gorp.Tx) error {
			return l.Group.NewWriter(tx).SetParent(ctx, nil, palette.Key, valves.Key)
		})
		Expect(storedColor(ctx)).To(SatisfyAll(
			HaveField("Project", BeNil()),
			HaveField("Group", Equal(&palette.Key)),
		))
		Expect(storedSymbol(ctx)).To(SatisfyAll(
			HaveField("Project", BeNil()),
			HaveField("Group", Equal(&valves.Key)),
		))
	})

	It("Should delete the shared items with their project", func(ctx SpecContext) {
		// The schematic uses the enumeration, which refuses a delete on its own.
		diagram := schematic.Schematic{
			Name:    "Cooling",
			Project: &stand.Key,
			Nodes: []schematic.Node{{
				Key: "mode",
				Config: defaults.Fill(schematic.NodeConfig{
					Variant: schematic.SelectNodeConfig{Enumeration: &modes.Key},
				}),
			}},
		}
		write(ctx, func(tx gorp.Tx) error {
			return l.Schematic.NewWriter(tx).Create(ctx, &diagram)
		})
		write(ctx, func(tx gorp.Tx) error {
			return l.Project.NewWriter(tx).Delete(ctx, stand.Key)
		})
		Expect(l.Color.NewRetrieve().
			Where(color.MatchKeys(coolant.Key)).Exists(ctx, db)).To(BeFalse())
		Expect(l.Schematic.Symbol.NewRetrieve().
			Where(symbol.MatchKeys(valve.Key)).Exists(ctx, db)).To(BeFalse())
		Expect(l.Enumeration.NewRetrieve().
			Where(enumeration.MatchKeys(modes.Key)).Exists(ctx, db)).To(BeFalse())
		Expect(l.ICD.NewRetrieve().
			Where(icd.MatchKeys(flowMeter.Key)).Exists(ctx, db)).To(BeFalse())
		Expect(l.Scale.NewRetrieve().
			Where(scale.MatchKeys(pressure.Key)).Exists(ctx, db)).To(BeFalse())
		Expect(l.Text.NewRetrieve().
			Where(text.MatchKeys(banner.Key)).Exists(ctx, db)).To(BeFalse())
	})
})
