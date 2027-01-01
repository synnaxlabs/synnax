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
	"github.com/onsi/gomega/types"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	. "github.com/synnaxlabs/synnax/pkg/service/imex/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/schematic"
	"github.com/synnaxlabs/synnax/pkg/service/schematic/symbol"
	"github.com/synnaxlabs/x/defaults"
	"github.com/synnaxlabs/x/spatial"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// wall returns a sealed wall 300 by 200 pixels that outline draws.
func wall(outline symbol.Ref) *schematic.Wall {
	return &schematic.Wall{
		Kind:       schematic.WallKindSealed,
		Outline:    outline,
		Dimensions: spatial.Dimensions{Width: 300, Height: 200},
	}
}

// container returns a group box node that w makes a container.
func container(key string, w *schematic.Wall) schematic.Node {
	cfg := defaults.Fill(schematic.GroupBoxNodeConfig{})
	cfg.Wall = w
	return configured(node(key), schematic.NodeConfig{Variant: cfg})
}

var _ = Describe("Containers", func() {
	var sym symbol.Symbol
	BeforeEach(func(ctx SpecContext) {
		sym = heater()
		createSymbol(ctx, &sym)
	})
	diagram := func(nodes ...schematic.Node) schematic.Schematic {
		return schematic.Schematic{
			Project: &proj.Key,
			Name:    uuid.New().String(),
			Nodes:   nodes,
		}
	}
	create := func(ctx SpecContext, s *schematic.Schematic) error {
		GinkgoHelper()
		err := db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, s)
		})
		if err == nil {
			DeferCleanup(func(ctx SpecContext) {
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).Delete(ctx, s.Key)
				})).To(Succeed())
			})
		}
		return err
	}
	retrieve := func(ctx SpecContext, key schematic.Key) schematic.Schematic {
		GinkgoHelper()
		var res schematic.Schematic
		Expect(svc.NewRetrieve().
			Where(schematic.MatchKeys(key)).
			Entry(&res).
			Exec(ctx, db)).To(Succeed())
		return res
	}
	// wallOf returns the wall of the first node of s.
	wallOf := func(s schematic.Schematic) *schematic.Wall {
		GinkgoHelper()
		return as[schematic.GroupBoxNodeConfig](s.Nodes[0].Config.Variant).Wall
	}
	refused := func(msg string, args ...any) types.GomegaMatcher {
		return SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring(msg, args...)),
		)
	}

	Describe("Create", func() {
		DescribeTable(
			"Should store the wall of each outline",
			func(ctx SpecContext, outline func() symbol.Ref) {
				s := diagram(container("c", wall(outline())))
				Expect(create(ctx, &s)).To(Succeed())
				Expect(wallOf(retrieve(ctx, s.Key))).To(Equal(wall(outline())))
			},
			Entry("a built-in box", func() symbol.Ref {
				return builtinRef("outline_box")
			}),
			Entry("a built-in can", func() symbol.Ref {
				return builtinRef("outline_can")
			}),
			Entry("a built-in cabinet", func() symbol.Ref {
				return builtinRef("outline_cabinet")
			}),
			Entry("a custom symbol", func() symbol.Ref { return customRef(sym) }),
			Entry("a missing symbol", func() symbol.Ref {
				return symbol.Ref{Variant: symbol.MissingRef{Key: "gone"}}
			}),
		)

		It("Should store a group box with no wall as a group", func(ctx SpecContext) {
			s := diagram(container("c", nil))
			Expect(create(ctx, &s)).To(Succeed())
			Expect(wallOf(retrieve(ctx, s.Key))).To(BeNil())
		})

		It("Should store the look and the layout of a group", func(ctx SpecContext) {
			box := container("g", nil)
			cfg := as[schematic.GroupBoxNodeConfig](box.Config.Variant)
			cfg.FillColor = fixedColor("#ff0000")
			cfg.BorderRadius = new(uint16(4))
			cfg.Padding = &schematic.Padding{Top: 8, Left: 24}
			cfg.Layout = &schematic.GroupLayout{
				Variant: defaults.Fill(schematic.GridGroupLayout{Columns: 3}),
			}
			box.Config.Variant = cfg
			s := diagram(box)
			Expect(create(ctx, &s)).To(Succeed())
			Expect(retrieve(ctx, s.Key).Nodes[0].Config.Variant).To(Equal(cfg))
		})

		It("Should refuse a grid with no columns", func(ctx SpecContext) {
			box := container("g", nil)
			cfg := as[schematic.GroupBoxNodeConfig](box.Config.Variant)
			cfg.Layout = &schematic.GroupLayout{Variant: schematic.GridGroupLayout{
				BaseGroupLayout: defaults.Fill(schematic.BaseGroupLayout{}),
			}}
			box.Config.Variant = cfg
			s := diagram(box)
			Expect(create(ctx, &s)).To(refused("nodes.0.config.layout.columns"))
		})

		It("Should refuse a built-in that draws no outline", func(ctx SpecContext) {
			s := diagram(container("c", wall(builtinRef("valve"))))
			Expect(create(ctx, &s)).To(refused(
				`nodes.0.config.wall.outline.name: "valve" names no built-in outline`,
			))
		})

		It("Should refuse a built-in name that the Core lacks", func(ctx SpecContext) {
			s := diagram(container("c", wall(builtinRef("warp_drive"))))
			Expect(create(ctx, &s)).To(refused(
				`nodes.0.config.wall.outline.name: "warp_drive" names no built-in outline`,
			))
		})

		It("Should refuse a custom outline that does not exist", func(ctx SpecContext) {
			gone := uuid.New()
			s := diagram(container(
				"c",
				wall(symbol.Ref{Variant: symbol.CustomRef{Key: gone}}),
			))
			Expect(create(ctx, &s)).To(refused(
				"nodes.0.config.wall.outline.key: schematic_symbol %s does not exist",
				gone,
			))
		})

		It("Should refuse a wall kind that does not exist", func(ctx SpecContext) {
			w := wall(builtinRef("outline_box"))
			w.Kind = "airlock"
			s := diagram(container("c", w))
			Expect(create(ctx, &s)).To(MatchError(validate.ErrValidation))
		})
	})

	Describe("Apply", func() {
		var s schematic.Schematic
		BeforeEach(func(ctx SpecContext) {
			s = diagram(container("c", nil))
			Expect(create(ctx, &s)).To(Succeed())
		})

		It("Should set a wall on a group box", func(ctx SpecContext) {
			Expect(dispatch(ctx, s.Key, "session-1", []schematic.Action{
				schematic.NewSetAction(schematic.SetPayload{
					Path:  []string{"nodes", "c", "config", "wall"},
					Value: fields(wall(builtinRef("outline_can"))),
				}),
			})).To(Succeed())
			Expect(wallOf(retrieve(ctx, s.Key))).
				To(Equal(wall(builtinRef("outline_can"))))
		})

		It("Should refuse a path that sets a built-in that draws no outline", func(
			ctx SpecContext,
		) {
			Expect(dispatch(ctx, s.Key, "session-1", []schematic.Action{
				schematic.NewSetAction(schematic.SetPayload{
					Path:  []string{"nodes", "c", "config", "wall"},
					Value: fields(wall(builtinRef("outline_box"))),
				}),
				schematic.NewSetAction(schematic.SetPayload{
					Path:  []string{"nodes", "c", "config", "wall", "outline", "name"},
					Value: "pump",
				}),
			})).To(refused(
				`nodes.0.config.wall.outline.name: "pump" names no built-in outline`,
			))
			Expect(wallOf(retrieve(ctx, s.Key))).To(BeNil())
		})

		It("Should remove the wall of a container", func(ctx SpecContext) {
			Expect(dispatch(ctx, s.Key, "session-1", []schematic.Action{
				schematic.NewSetAction(schematic.SetPayload{
					Path:  []string{"nodes", "c", "config", "wall"},
					Value: fields(wall(builtinRef("outline_can"))),
				}),
			})).To(Succeed())
			Expect(dispatch(ctx, s.Key, "session-1", []schematic.Action{
				schematic.NewRemoveAction(schematic.RemovePayload{
					Path: []string{"nodes", "c", "config"},
					Key:  "wall",
				}),
			})).To(Succeed())
			Expect(wallOf(retrieve(ctx, s.Key))).To(BeNil())
		})
	})

	Describe("Copy", func() {
		var s schematic.Schematic
		BeforeEach(func(ctx SpecContext) {
			s = diagram()
			Expect(create(ctx, &s)).To(Succeed())
		})

		It("Should paste a container that a custom symbol outlines", func(
			ctx SpecContext,
		) {
			Expect(dispatch(ctx, s.Key, "session-1", []schematic.Action{
				schematic.NewSetNodeAction(schematic.SetNodePayload{
					Node: container("copy", wall(customRef(sym))),
				}),
			})).To(Succeed())
			Expect(wallOf(retrieve(ctx, s.Key))).To(Equal(wall(customRef(sym))))
		})

		It("Should refuse a pasted container whose custom outline does not exist", func(
			ctx SpecContext,
		) {
			gone := uuid.New()
			Expect(dispatch(ctx, s.Key, "session-1", []schematic.Action{
				schematic.NewSetNodeAction(schematic.SetNodePayload{
					Node: container(
						"copy",
						wall(symbol.Ref{Variant: symbol.CustomRef{Key: gone}}),
					),
				}),
			})).To(refused(
				"nodes.0.config.wall.outline.key: schematic_symbol %s does not exist",
				gone,
			))
		})

		It("Should refuse a pasted container that a built-in symbol outlines", func(
			ctx SpecContext,
		) {
			Expect(dispatch(ctx, s.Key, "session-1", []schematic.Action{
				schematic.NewSetNodeAction(schematic.SetNodePayload{
					Node: container("copy", wall(builtinRef("tank"))),
				}),
			})).To(refused(
				`nodes.0.config.wall.outline.name: "tank" names no built-in outline`,
			))
		})
	})

	Describe("Delete", func() {
		It(
			"Should refuse the delete of a custom symbol that outlines a container",
			func(
				ctx SpecContext,
			) {
				s := diagram(container("c", wall(customRef(sym))))
				Expect(create(ctx, &s)).To(Succeed())
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.Symbol.NewWriter(tx).Delete(ctx, sym.Key)
				})).To(MatchError(gorp.RestrictError{
					Target:    gorp.NewTarget("schematic_symbol", sym.Key),
					Holder:    gorp.NewTarget("schematic", s.Key),
					Reference: "nodes.config.wall.outline.key",
				}))
			},
		)

		It("Should return the schematics whose containers it outlines as uses", func(
			ctx SpecContext,
		) {
			s := diagram(container("c", wall(customRef(sym))))
			Expect(create(ctx, &s)).To(Succeed())
			other := diagram(container("c", wall(builtinRef("outline_box"))))
			Expect(create(ctx, &other)).To(Succeed())
			Expect(svc.Symbol.Uses(ctx, db, sym.Key)).
				To(Equal([]resource.ID{schematic.ResourceID(s.Key)}))
		})

		It("Should list a schematic once when a container and a node both use it", func(
			ctx SpecContext,
		) {
			s := diagram(
				container("c", wall(customRef(sym))),
				symbolNode("n", schematic.SymbolNodeConfig{Spec: customRef(sym)}),
			)
			Expect(create(ctx, &s)).To(Succeed())
			Expect(svc.Symbol.Uses(ctx, db, sym.Key)).
				To(Equal([]resource.ID{schematic.ResourceID(s.Key)}))
		})

		It("Should delete a custom symbol once no container outlines it", func(
			ctx SpecContext,
		) {
			other := heater()
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Symbol.NewWriter(tx).Create(ctx, &other)
			})).To(Succeed())
			s := diagram(container("c", wall(customRef(other))))
			Expect(create(ctx, &s)).To(Succeed())
			Expect(dispatch(ctx, s.Key, "session-1", []schematic.Action{
				schematic.NewSetAction(schematic.SetPayload{
					Path:  []string{"nodes", "c", "config", "wall"},
					Value: fields(wall(builtinRef("outline_box"))),
				}),
			})).To(Succeed())
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Symbol.NewWriter(tx).Delete(ctx, other.Key)
			})).To(Succeed())
		})
	})

	Describe("Import", func() {
		exportOf := func(ctx SpecContext, s schematic.Schematic) imex.Envelope {
			GinkgoHelper()
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Create(ctx, &s)
			})).To(Succeed())
			env := MustSucceed(svc.Export(ctx, db, schematic.ResourceID(s.Key)))
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Delete(ctx, s.Key)
			})).To(Succeed())
			return WireRoundTrip(env)
		}
		// holding returns a container that outline draws, with a valve inside it.
		holding := func(outline symbol.Ref) schematic.Schematic {
			return diagram(
				container("c", wall(outline)),
				in(symbolNode("v", schematic.SymbolNodeConfig{
					Spec: builtinRef("valve"),
				}), "c"),
			)
		}

		It(
			"Should draw a missing outline for a custom symbol that the Core lacks",
			func(
				ctx SpecContext,
			) {
				gone := heater()
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.Symbol.NewWriter(tx).Create(ctx, &gone)
				})).To(Succeed())
				env := exportOf(ctx, holding(customRef(gone)))
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.Symbol.NewWriter(tx).Delete(ctx, gone.Key)
				})).To(Succeed())
				res := importSchematic(ctx, env)
				Expect(res.Nodes).To(HaveLen(2))
				Expect(wallOf(res)).To(Equal(wall(symbol.Ref{
					Variant: symbol.MissingRef{Key: gone.Key.String()},
				})))
				Expect(res.Nodes[1].Parent).To(Equal(new("c")))
			},
		)

		It("Should keep a custom outline that the Core has", func(ctx SpecContext) {
			res := importSchematic(ctx, exportOf(ctx, holding(customRef(sym))))
			Expect(wallOf(res)).To(Equal(wall(customRef(sym))))
		})

		It("Should keep a built-in outline", func(ctx SpecContext) {
			res := importSchematic(
				ctx,
				exportOf(ctx, holding(builtinRef("outline_can"))),
			)
			Expect(wallOf(res)).To(Equal(wall(builtinRef("outline_can"))))
		})
	})
})
