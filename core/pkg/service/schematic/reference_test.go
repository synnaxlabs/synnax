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
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	. "github.com/synnaxlabs/synnax/pkg/service/actions/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/color"
	colortestutil "github.com/synnaxlabs/synnax/pkg/service/color/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/schematic"
	"github.com/synnaxlabs/synnax/pkg/service/schematic/symbol"
	"github.com/synnaxlabs/synnax/pkg/service/text"
	texttestutil "github.com/synnaxlabs/synnax/pkg/service/text/testutil"
	"github.com/synnaxlabs/x/defaults"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Color references", func() {
	It(
		"Should inline a deleted named color into the nodes and edges that use it",
		func(ctx SpecContext) {
			gone := colortestutil.CreateNamed(ctx, db, colorSvc, "Fault", "#ff0000")
			kept := colortestutil.CreateNamed(ctx, db, colorSvc, "Nominal", "#00ff00")
			box := defaults.Fill(schematic.NodeConfig{Variant: schematic.BoxNodeConfig{
				StrokeColor: colortestutil.Ref(gone),
				FillColor:   colortestutil.Ref(kept),
			}})
			scale := defaults.Fill(schematic.NodeConfig{
				Variant: schematic.ScaleNodeConfig{
					ScaleIndicatorConfig: schematic.ScaleIndicatorConfig{
						LevelColor: colortestutil.Ref(gone),
					},
				},
			})
			valve := defaults.Fill(schematic.NodeConfig{
				Variant: schematic.SymbolNodeConfig{
					Spec:  symbol.Ref{Variant: symbol.BuiltinRef{Name: "valve"}},
					Color: colortestutil.Ref(gone),
				},
			})
			e := edge("e", "a", "o", "b", "i")
			e.Config = pipeCfg("")
			pipe := as[schematic.PipeEdgeConfig](e.Config.Variant)
			pipe.StrokeColor = colortestutil.Ref(gone)
			e.Config.Variant = pipe
			s := schematic.Schematic{
				Project: &proj.Key,
				Name:    "colored",
				Nodes: []schematic.Node{
					configured(node("a"), box),
					configured(node("b"), scale),
					configured(node("c"), valve),
				},
				Edges: []schematic.Edge{e},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Create(ctx, &s)
			})).To(Succeed())
			DeferCleanup(func(ctx SpecContext) {
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					if err := svc.NewWriter(tx).Delete(ctx, s.Key); err != nil {
						return err
					}
					return colorSvc.NewWriter(tx).Delete(ctx, kept.Key)
				})).To(Succeed())
			})
			rec := &Recorder[schematic.Key, schematic.Action]{}
			DeferCleanup(svc.OnAction(rec.Record))
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return colorSvc.NewWriter(tx).Delete(ctx, gone.Key)
			})).To(Succeed())
			var res schematic.Schematic
			Expect(svc.NewRetrieve().
				Where(schematic.MatchKeys(s.Key)).
				Entry(&res).
				Exec(ctx, db)).To(Succeed())
			fixed := &color.Ref{Variant: color.FixedRef{Value: gone.Light}}
			b := as[schematic.BoxNodeConfig](res.Nodes[0].Config.Variant)
			Expect(b.StrokeColor).To(Equal(fixed))
			Expect(b.FillColor).To(Equal(colortestutil.Ref(kept)))
			sc := as[schematic.ScaleNodeConfig](res.Nodes[1].Config.Variant)
			Expect(sc.LevelColor).To(Equal(fixed))
			v := as[schematic.SymbolNodeConfig](res.Nodes[2].Config.Variant)
			Expect(v.Color).To(Equal(fixed))
			p := as[schematic.PipeEdgeConfig](res.Edges[0].Config.Variant)
			Expect(p.StrokeColor).To(Equal(fixed))
			seen := rec.Snapshot()
			Expect(seen).To(HaveLen(1))
			Expect(seen[0].Key).To(Equal(s.Key))
			Expect(seen[0].Actions).To(HaveLen(1))
			Expect(seen[0].Actions[0].Create).ToNot(BeNil())
			Expect(seen[0].Actions[0].Create.Schematic).To(Equal(res))
		},
	)
})

var _ = Describe("Text style references", func() {
	It(
		"Should inline a deleted text style into the nodes and edges that use it",
		func(ctx SpecContext) {
			gone := texttestutil.Create(ctx, db, textSvc, text.Style{
				Name: "Alarm", Size: 20, Weight: 700, Project: &proj.Key,
			})
			styled := texttestutil.Ref(gone)
			indicator := schematic.ScaleIndicatorConfig{TextStyle: styled}
			label := schematic.LabeledConfig{
				Label: schematic.LabelConfig{TextStyle: styled},
			}
			nodes := []schematic.NodeConfigVariant{
				schematic.TextBoxNodeConfig{TextStyle: styled},
				schematic.ReadoutNodeConfig{TextStyle: styled},
				schematic.TankNodeConfig{TextStyle: styled},
				schematic.ScaleNodeConfig{ScaleIndicatorConfig: indicator},
				schematic.BoxNodeConfig{LabeledConfig: label},
			}
			s := schematic.Schematic{Project: &proj.Key, Name: "styled"}
			for i, variant := range nodes {
				s.Nodes = append(s.Nodes, configured(
					node(string(rune('a'+i))),
					defaults.Fill(schematic.NodeConfig{Variant: variant}),
				))
			}
			e := edge("pipe", "a", "o", "b", "i")
			e.Config = pipeCfg("")
			pipe := as[schematic.PipeEdgeConfig](e.Config.Variant)
			pipe.Label.TextStyle = styled
			e.Config.Variant = pipe
			s.Edges = []schematic.Edge{e}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Create(ctx, &s)
			})).To(Succeed())
			Expect(db.WithSnapshot(ctx, func(snap gorp.Snapshot) error {
				Expect(textSvc.Uses(ctx, snap, gone.Key)).
					To(Equal([]resource.ID{s.ResourceID()}))
				return nil
			})).To(Succeed())
			rec := &Recorder[schematic.Key, schematic.Action]{}
			DeferCleanup(svc.OnAction(rec.Record))
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return textSvc.NewWriter(tx).Delete(ctx, gone.Key)
			})).To(Succeed())
			var res schematic.Schematic
			Expect(svc.NewRetrieve().
				Where(schematic.MatchKeys(s.Key)).
				Entry(&res).
				Exec(ctx, db)).To(Succeed())
			fixed := texttestutil.Fixed(20, 700)
			for _, n := range res.Nodes[:4] {
				Expect(n.Config.Variant).To(HaveField("TextStyle", Equal(fixed)))
			}
			box := as[schematic.BoxNodeConfig](res.Nodes[4].Config.Variant)
			Expect(box.Label.TextStyle).To(Equal(fixed))
			p := as[schematic.PipeEdgeConfig](res.Edges[0].Config.Variant)
			Expect(p.Label.TextStyle).To(Equal(fixed))
			seen := rec.Snapshot()
			Expect(seen).ToNot(BeEmpty())
			last := seen[len(seen)-1]
			Expect(last.Key).To(Equal(s.Key))
			Expect(last.Actions).To(HaveLen(1))
			Expect(last.Actions[0].Create).ToNot(BeNil())
			Expect(last.Actions[0].Create.Schematic).To(Equal(res))
		},
	)

	It("Should refuse a text style of another project", func(ctx SpecContext) {
		other := project.Project{Name: "other text styles"}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return projectSvc.NewWriter(tx).Create(ctx, &other)
		})).To(Succeed())
		style := texttestutil.Create(ctx, db, textSvc, text.Style{
			Name: "Alarm", Size: 20, Weight: 700, Project: &other.Key,
		})
		s := schematic.Schematic{
			Project: &proj.Key,
			Name:    "styled",
			Nodes: []schematic.Node{configured(node("a"), defaults.Fill(
				schematic.NodeConfig{Variant: schematic.TextBoxNodeConfig{
					TextStyle: texttestutil.Ref(style),
				}},
			))},
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &s)
		})).To(MatchError(validate.ErrValidation))
	})
})

// as returns v as a T and fails the spec when v is not a T.
func as[T any](v any) T {
	GinkgoHelper()
	t, ok := v.(T)
	Expect(ok).To(BeTrue())
	return t
}
