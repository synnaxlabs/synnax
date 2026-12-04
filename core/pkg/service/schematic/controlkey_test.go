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
	"encoding/json/v2"
	"os"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	. "github.com/synnaxlabs/synnax/pkg/service/actions/testutil"
	. "github.com/synnaxlabs/synnax/pkg/service/imex/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/schematic"
	"github.com/synnaxlabs/synnax/pkg/service/schematic/symbol"
	"github.com/synnaxlabs/x/defaults"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// The vectors pin the symbol change of the TypeScript client to the control keys that a
// symbol save removes.
const keyVectorsPath = "../../../testdata/orphans/key_vectors.json"

type keyCase struct {
	Name string `json:"name"`
	// After holds the interactions that the save sets, in their stored form.
	After []any `json:"after"`
	// Orphans holds the function keys of the control keys that the save removes.
	Orphans []int `json:"orphans"`
}

type keyVectors struct {
	Parts  []symbol.Part          `json:"parts"`
	Before []symbol.Interaction   `json:"before"`
	Keys   []schematic.ControlKey `json:"keys"`
	Cases  []keyCase              `json:"cases"`
}

// pressable returns the heater with a part lid, an interaction press on the whole
// drawing, and an interaction open on the lid.
func pressable() symbol.Symbol {
	sym := heater()
	sym.Data.Parts = []symbol.Part{
		{Key: "lid", Name: "Lid", Selectors: []string{"#lid"}},
	}
	sym.Data.Interactions = []symbol.Interaction{
		{Variant: symbol.FireInteraction{
			BaseInteraction: symbol.BaseInteraction{Key: "press"},
			Command:         "reset",
		}},
		{Variant: symbol.FireInteraction{
			BaseInteraction: symbol.BaseInteraction{Key: "open", Part: new("lid")},
			Command:         "reset",
		}},
	}
	return sym
}

// controlKey returns the key F<function> on node, which presses the part interaction
// that interaction names, or the whole drawing when interaction is empty.
func controlKey(function uint8, node, interaction string) schematic.ControlKey {
	k := schematic.ControlKey{Function: function, Node: node}
	if interaction != "" {
		k.Interaction = new(interaction)
	}
	return k
}

var _ = Describe("Control keys", func() {
	var sym symbol.Symbol
	BeforeEach(func(ctx SpecContext) {
		sym = pressable()
		createSymbol(ctx, &sym)
	})
	diagram := func(keys ...schematic.ControlKey) schematic.Schematic {
		return schematic.Schematic{
			Project: &proj.Key,
			Name:    "keys",
			Nodes: []schematic.Node{
				configured(node("button", 0, 0), defaults.Fill(schematic.NodeConfig{
					Variant: schematic.ButtonNodeConfig{},
				})),
				symbolNode("custom", schematic.SymbolNodeConfig{Spec: customRef(sym)}),
				symbolNode("valve", schematic.SymbolNodeConfig{
					Spec: builtinRef("valve"),
				}),
				symbolNode("missing", schematic.SymbolNodeConfig{
					Spec: symbol.Ref{Variant: symbol.MissingRef{Key: "gone"}},
				}),
				configured(node("tank", 0, 0), tankCfg("Tank", "")),
			},
			ControlKeys: keys,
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
	stored := func(ctx SpecContext, key schematic.Key) schematic.Schematic {
		GinkgoHelper()
		var res schematic.Schematic
		Expect(svc.NewRetrieve().
			Where(schematic.MatchKeys(key)).
			Entry(&res).
			Exec(ctx, db)).To(Succeed())
		return res
	}
	setKeys := func(keys ...schematic.ControlKey) schematic.Action {
		return schematic.NewSetAction(schematic.SetPayload{
			Path:  []string{"control_keys"},
			Value: fields(map[string]any{"keys": keys})["keys"],
		})
	}
	every := []schematic.ControlKey{
		controlKey(1, "button", ""),
		controlKey(2, "custom", ""),
		controlKey(3, "custom", "open"),
		controlKey(4, "valve", ""),
		controlKey(5, "missing", "anything"),
		{Function: 5, Shifted: true, Node: "button"},
	}

	It("Should store a key on each node that can take one", func(ctx SpecContext) {
		s := diagram(every...)
		Expect(create(ctx, &s)).To(Succeed())
		Expect(stored(ctx, s.Key).ControlKeys).To(Equal(every))
	})

	DescribeTable(
		"Should refuse a key that the schematic cannot press",
		func(ctx SpecContext, k schematic.ControlKey, msg string) {
			s := diagram(controlKey(1, "button", ""), k)
			Expect(create(ctx, &s)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(msg)),
			))
		},
		Entry(
			"a function key below F1",
			controlKey(0, "custom", ""),
			"control_keys.1.function",
		),
		Entry(
			"a function key above F12",
			controlKey(13, "custom", ""),
			"control_keys.1.function",
		),
		Entry(
			"a function key that another key takes",
			controlKey(1, "custom", ""),
			"control_keys.1.function: another control key is F1",
		),
		Entry(
			"Shift+F10",
			schematic.ControlKey{Function: 10, Shifted: true, Node: "custom"},
			"control_keys.1.shifted: Shift+F10 opens the context menu",
		),
		Entry(
			"a node that the schematic lacks",
			controlKey(2, "gone", ""),
			`control_keys.1.node: "gone" is not a node of the schematic`,
		),
		Entry(
			"a node that is neither a button nor a symbol",
			controlKey(2, "tank", ""),
			`control_keys.1.node: "tank" is neither a button nor a symbol`,
		),
		Entry(
			"an interaction on a button",
			controlKey(2, "button", "open"),
			`control_keys.1.interaction: button "button" has no part interactions`,
		),
		Entry(
			"an interaction on a built-in symbol",
			controlKey(2, "valve", "open"),
			`control_keys.1.interaction: the built-in symbol of "valve" has no part`,
		),
		Entry(
			"an interaction that the custom symbol lacks",
			controlKey(2, "custom", "gone"),
			`control_keys.1.interaction: "gone" names no part interaction of the `+
				`symbol of "custom"`,
		),
		Entry(
			"the whole-drawing interaction by its key",
			controlKey(2, "custom", "press"),
			`control_keys.1.interaction: "press" names no part interaction`,
		),
	)

	It("Should refuse a key on the whole drawing of a symbol with no such interaction",
		func(ctx SpecContext) {
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Symbol.NewWriter(tx).Apply(
					ctx,
					sym.Key,
					symbol.NewRemoveAction(symbol.RemovePayload{
						Path: []string{"data", "interactions"},
						Key:  "press",
					}),
				)
			})).To(Succeed())
			s := diagram(controlKey(2, "custom", ""))
			Expect(create(ctx, &s)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(
					`control_keys.0.node: the symbol of "custom" has no whole-drawing `+
						`interaction`,
				)),
			))
		},
	)

	It("Should remove the keys of a removed node", func(ctx SpecContext) {
		s := diagram(controlKey(1, "button", ""), controlKey(2, "custom", ""))
		Expect(create(ctx, &s)).To(Succeed())
		Expect(dispatch(ctx, s.Key, "session-1", []schematic.Action{
			schematic.NewRemoveNodeAction(schematic.RemoveNodePayload{Key: "button"}),
		})).To(Succeed())
		Expect(stored(ctx, s.Key).ControlKeys).
			To(Equal([]schematic.ControlKey{controlKey(2, "custom", "")}))
	})

	It("Should restore a removed node with its key", func(ctx SpecContext) {
		s := diagram(controlKey(1, "button", ""), controlKey(2, "custom", ""))
		Expect(create(ctx, &s)).To(Succeed())
		Expect(dispatch(ctx, s.Key, "session-1", []schematic.Action{
			schematic.NewRemoveNodeAction(schematic.RemoveNodePayload{Key: "button"}),
		})).To(Succeed())
		Expect(dispatch(ctx, s.Key, "session-1", []schematic.Action{
			schematic.NewSetNodeAction(schematic.SetNodePayload{Node: s.Nodes[0]}),
			schematic.NewAddControlKeyAction(schematic.AddControlKeyPayload{
				Key: controlKey(1, "button", ""),
			}),
		})).To(Succeed())
		Expect(stored(ctx, s.Key).ControlKeys).To(Equal([]schematic.ControlKey{
			controlKey(2, "custom", ""),
			controlKey(1, "button", ""),
		}))
	})

	It("Should remove a key", func(ctx SpecContext) {
		s := diagram(controlKey(1, "button", ""))
		Expect(create(ctx, &s)).To(Succeed())
		Expect(dispatch(ctx, s.Key, "session-1", []schematic.Action{
			schematic.NewRemoveControlKeyAction(
				schematic.RemoveControlKeyPayload{Function: 1},
			),
		})).To(Succeed())
		Expect(stored(ctx, s.Key).ControlKeys).To(BeEmpty())
	})

	It("Should refuse an added key the schematic cannot press", func(ctx SpecContext) {
		s := diagram(controlKey(1, "button", ""))
		Expect(create(ctx, &s)).To(Succeed())
		Expect(dispatch(ctx, s.Key, "session-1", []schematic.Action{
			schematic.NewAddControlKeyAction(schematic.AddControlKeyPayload{
				Key: controlKey(2, "custom", "gone"),
			}),
		})).To(MatchError(ContainSubstring(
			`control_keys.1.interaction: "gone" names no part interaction`,
		)))
	})

	Describe(
		"A schematic with a key that a change outside a save leaves stale",
		func() {
			var s schematic.Schematic
			BeforeEach(func(ctx SpecContext) {
				s = diagram(controlKey(1, "custom", "open"))
				Expect(create(ctx, &s)).To(Succeed())
				// A raw update skips the symbol Writer, so no save drops the key.
				Expect(gorp.NewUpdate[symbol.Key, symbol.Symbol]().
					Where(gorp.MatchKeys[symbol.Key, symbol.Symbol](sym.Key)).
					Change(func(_ gorp.Context, sym symbol.Symbol) symbol.Symbol {
						sym.Data.Interactions = sym.Data.Interactions[:1]
						return sym
					}).
					Exec(ctx, db)).To(Succeed())
			})
			refused := MatchError(ContainSubstring(
				`control_keys.0.interaction: "open" names no part interaction`,
			))

			DescribeTable(
				"Should check the stale key only when an action changes it or its node",
				func(ctx SpecContext, act func() schematic.Action, ok bool) {
					want := refused
					if ok {
						want = Succeed()
					}
					Expect(
						dispatch(ctx, s.Key, "session-1", []schematic.Action{act()}),
					).
						To(want)
				},
				Entry("a rename", func() schematic.Action {
					return schematic.NewSetAction(schematic.SetPayload{
						Path:  []string{"name"},
						Value: "renamed",
					})
				}, true),
				Entry("a set of the keys that adds a key", func() schematic.Action {
					return setKeys(
						controlKey(1, "custom", "open"),
						controlKey(2, "button", ""),
					)
				}, true),
				Entry(
					"a set of the keys that changes the stale key",
					func() schematic.Action {
						k := controlKey(1, "custom", "open")
						k.Shifted = true
						return setKeys(k)
					},
					false,
				),
				Entry("a set of the node of the stale key", func() schematic.Action {
					return schematic.NewSetNodeAction(schematic.SetNodePayload{
						Node: s.Nodes[1],
					})
				}, false),
			)
		},
	)

	It("Should refuse a set of the keys that adds a key the schematic cannot press",
		func(ctx SpecContext) {
			s := diagram(controlKey(1, "button", ""))
			Expect(create(ctx, &s)).To(Succeed())
			Expect(dispatch(ctx, s.Key, "session-1", []schematic.Action{
				setKeys(controlKey(1, "button", ""), controlKey(2, "custom", "gone")),
			})).To(MatchError(ContainSubstring(
				`control_keys.1.interaction: "gone" names no part interaction`,
			)))
		},
	)

	Describe("A symbol save", func() {
		It("Should drop the keys that the save orphans through one set action", func(
			ctx SpecContext,
		) {
			s := diagram(
				controlKey(1, "custom", "open"),
				controlKey(2, "custom", ""),
				controlKey(3, "button", ""),
			)
			Expect(create(ctx, &s)).To(Succeed())
			rec := &Recorder[schematic.Key, schematic.Action]{}
			DeferCleanup(svc.OnAction(rec.Record))
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Symbol.NewWriter(tx).Apply(
					ctx,
					sym.Key,
					symbol.NewRemoveAction(symbol.RemovePayload{
						Path: []string{"data", "interactions"},
						Key:  "open",
					}),
				)
			})).To(Succeed())
			kept := []schematic.ControlKey{
				controlKey(2, "custom", ""),
				controlKey(3, "button", ""),
			}
			Expect(stored(ctx, s.Key).ControlKeys).To(Equal(kept))
			seen := rec.Snapshot()
			Expect(seen).To(HaveLen(1))
			Expect(seen[0].Key).To(Equal(s.Key))
			Expect(seen[0].Actions).To(HaveExactElements(
				schematic.NewSetAction(schematic.SetPayload{
					Path:  []string{"control_keys"},
					Value: kept,
				}),
			))
		})
	})

	Describe("Import", func() {
		// reimport exports a schematic with keys, lets edit change the file, and
		// imports it.
		reimport := func(
			ctx SpecContext,
			edit func(*schematic.Schematic),
		) schematic.Schematic {
			GinkgoHelper()
			s := diagram(every...)
			Expect(create(ctx, &s)).To(Succeed())
			env := WireRoundTrip(
				MustSucceed(svc.Export(ctx, db, schematic.ResourceID(s.Key))),
			)
			file := MustSucceed(env.Decode[schematic.Schematic]())
			edit(&file)
			Expect(env.Encode(file)).To(Succeed())
			return importSchematic(ctx, WireRoundTrip(env))
		}

		It("Should keep the keys of an export", func(ctx SpecContext) {
			Expect(reimport(ctx, func(*schematic.Schematic) {}).ControlKeys).
				To(Equal(every))
		})

		It("Should drop a key whose interaction the local symbol lacks", func(
			ctx SpecContext,
		) {
			res := reimport(ctx, func(f *schematic.Schematic) {
				f.ControlKeys[2].Interaction = new("gone")
			})
			Expect(res.ControlKeys).To(HaveLen(len(every) - 1))
			Expect(
				res.ControlKeys,
			).ToNot(ContainElement(HaveField("Function", BeEquivalentTo(3))))
		})

		It("Should keep the key of a node whose custom symbol the Core lacks", func(
			ctx SpecContext,
		) {
			gone := uuid.New()
			res := reimport(ctx, func(f *schematic.Schematic) {
				cfg := as[schematic.SymbolNodeConfig](f.Nodes[1].Config.Variant)
				cfg.Spec = symbol.Ref{Variant: symbol.CustomRef{Key: gone}}
				f.Nodes[1].Config.Variant = cfg
			})
			cfg := as[schematic.SymbolNodeConfig](res.Nodes[1].Config.Variant)
			Expect(cfg.Spec.Variant).
				To(Equal(symbol.MissingRef{Key: gone.String()}))
			Expect(res.ControlKeys).To(Equal(every))
		})
	})
})

var _ = Describe("Control key orphan vectors", func() {
	var v keyVectors
	Expect(json.Unmarshal(
		MustSucceed(os.ReadFile(keyVectorsPath)),
		&v,
		json.RejectUnknownMembers(true),
	)).To(Succeed())
	DescribeTable(
		"Should remove the control keys that a save orphans",
		func(ctx SpecContext, c keyCase) {
			sym := heater()
			sym.Data.Parts, sym.Data.Interactions = v.Parts, v.Before
			createSymbol(ctx, &sym)
			s := schematic.Schematic{
				Project: &proj.Key,
				Name:    "key orphans",
				Nodes: []schematic.Node{
					symbolNode("n", schematic.SymbolNodeConfig{Spec: customRef(sym)}),
				},
				ControlKeys: v.Keys,
			}
			createSchematic(ctx, &s)
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Symbol.NewWriter(tx).Apply(
					ctx,
					sym.Key,
					symbol.NewSetAction(symbol.SetPayload{
						Path:  []string{"data", "interactions"},
						Value: c.After,
					}),
				)
			})).To(Succeed())
			var stored schematic.Schematic
			Expect(svc.NewRetrieve().
				Where(schematic.MatchKeys(s.Key)).
				Entry(&stored).
				Exec(ctx, db)).To(Succeed())
			removed := lo.FilterMap(
				v.Keys,
				func(k schematic.ControlKey, _ int) (int, bool) {
					return int(k.Function), !lo.ContainsBy(
						stored.ControlKeys,
						func(o schematic.ControlKey) bool { return o.Function == k.Function },
					)
				},
			)
			Expect(removed).To(Equal(c.Orphans))
		},
		lo.Map(v.Cases, func(c keyCase, _ int) TableEntry {
			return Entry(c.Name, c)
		}),
	)
})
