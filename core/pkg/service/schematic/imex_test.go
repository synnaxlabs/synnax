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
	"fmt"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	servicecolor "github.com/synnaxlabs/synnax/pkg/service/color"
	"github.com/synnaxlabs/synnax/pkg/service/enumeration"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	. "github.com/synnaxlabs/synnax/pkg/service/imex/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/schematic"
	"github.com/synnaxlabs/synnax/pkg/service/schematic/versions"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/text"
	texttestutil "github.com/synnaxlabs/synnax/pkg/service/text/testutil"
	"github.com/synnaxlabs/x/color"
	"github.com/synnaxlabs/x/defaults"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("ImEx", func() {
	DescribeTable("Match",
		func(body map[string]any, expected bool) {
			Expect(svc.Match(body)).To(Equal(expected))
		},
		Entry("nodes and props", map[string]any{"nodes": nil, "props": nil}, true),
		Entry("nodes without props", map[string]any{"nodes": nil}, false),
		Entry("props without nodes", map[string]any{"props": nil}, false),
		Entry("empty body", map[string]any{}, false),
		Entry("table markers", map[string]any{"layout": nil, "cells": nil}, false),
	)

	It("Should not require its channel links", func() {
		Expect(svc.RequiresLinks()).To(BeFalse())
	})

	Describe("Export", func() {
		It("Should export a schematic as a versioned envelope", func(ctx SpecContext) {
			s := schematic.Schematic{Project: &proj.Key, Name: "exported"}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Create(ctx, &s)
			})).To(Succeed())
			env := MustSucceed(svc.Export(ctx, db, schematic.ResourceID(s.Key)))
			Expect(env.Version).To(Equal(versions.Latest))
			Expect(env.Type).To(Equal("schematic"))
			Expect(env.Name).To(Equal("exported"))

			wire := WireRoundTrip(env)
			decoded := MustSucceed(
				wire.Decode[schematic.Schematic](),
			)
			Expect(decoded.Name).To(Equal("exported"))
		})

		It("Should return not found for a missing key", func(ctx SpecContext) {
			id := resource.ID{
				Type: resource.TypeSchematic,
				Key:  uuid.New().String(),
			}
			Expect(svc.Export(ctx, db, id)).Error().To(MatchError(query.ErrNotFound))
		})

		It("Should error on an invalid UUID key", func(ctx SpecContext) {
			id := resource.ID{Type: resource.TypeSchematic, Key: "not-a-uuid"}
			Expect(
				svc.Export(ctx, db, id),
			).Error().
				To(MatchError(ContainSubstring("uuid")))
		})
	})

	Describe("Import", func() {
		importAndRetrieve := func(
			ctx SpecContext, path string, opts imex.ImportOptions,
		) schematic.Schematic {
			GinkgoHelper()
			var id resource.ID
			Expect(db.WithTx(ctx, func(tx gorp.Tx) (err error) {
				id, err = imexSvc.Import(ctx, tx, LoadEnvelope(path), opts)
				return err
			})).To(Succeed())
			Expect(id.Type).To(Equal(resource.TypeSchematic))
			key := MustSucceed(uuid.Parse(id.Key))
			var res schematic.Schematic
			Expect(svc.NewRetrieve().
				Where(schematic.MatchKeys(key)).
				Entry(&res).
				Exec(ctx, db)).To(Succeed())
			return res
		}

		It("Should import a current snake_case envelope", func(ctx SpecContext) {
			res := importAndRetrieve(
				ctx,
				"versions/testdata/import_v7.json",
				imex.ImportOptions{Parent: proj.ResourceID()},
			)
			Expect(res.Name).To(Equal("Server Typed"))
			Expect(res.Nodes).To(HaveLen(1))
			Expect(res.Nodes[0].ZIndex).To(Equal(int16(4)))
			Expect(res.Nodes[0].Config.Variant).
				To(BeAssignableToTypeOf(schematic.SymbolNodeConfig{}))
			// The file's only edge connects to a node it lacks.
			Expect(res.Edges).To(BeEmpty())
		})

		It("Should give the selects and indicators of an old file one enumeration "+
			"for equal options", func(ctx SpecContext) {
			res := importAndRetrieve(
				ctx,
				"versions/testdata/import_v13_states.json",
				imex.ImportOptions{Parent: proj.ResourceID()},
			)
			sel, ok := res.Nodes[0].Config.Variant.(schematic.SelectNodeConfig)
			Expect(ok).To(BeTrue())
			Expect(sel.Enumeration).ToNot(BeNil())
			lamp, ok := res.Nodes[1].Config.Variant.(schematic.ReadoutNodeConfig)
			Expect(ok).To(BeTrue())
			Expect(lamp.Enumeration).To(Equal(sel.Enumeration))
			var states enumeration.Enumeration
			Expect(enumSvc.NewRetrieve().
				Where(enumeration.MatchKeys(*sel.Enumeration)).
				Entry(&states).
				Exec(ctx, db)).To(Succeed())
			// Other specs import the same file, so the name can hold a number.
			Expect(states.Name).To(HavePrefix("Select: Mode"))
			Expect(states.Entries).To(HaveLen(2))
		})

		It("Should name each node of an old file by its label", func(ctx SpecContext) {
			res := importAndRetrieve(
				ctx,
				"versions/testdata/import_v13_states.json",
				imex.ImportOptions{Parent: proj.ResourceID()},
			)
			names := lo.Map(res.Nodes, func(n schematic.Node, _ int) string {
				return n.Name
			})
			Expect(names).To(Equal([]string{"Mode", "", "Pump"}))
			Expect(
				as[schematic.SymbolNodeConfig](res.Nodes[2].Config.Variant).Label.Text,
			).
				To(BeEmpty())
		})

		It(
			"Should give each light of an old file with an on color an enumeration with "+
				"On in that color",
			func(ctx SpecContext) {
				res := importAndRetrieve(
					ctx,
					"versions/testdata/import_v13_states.json",
					imex.ImportOptions{Parent: proj.ResourceID()},
				)
				light := as[schematic.SymbolNodeConfig](res.Nodes[2].Config.Variant)
				Expect(light.States[0].Enumeration).ToNot(BeNil())
				var states enumeration.Enumeration
				Expect(enumSvc.NewRetrieve().
					Where(enumeration.MatchKeys(*light.States[0].Enumeration)).
					Entry(&states).
					Exec(ctx, db)).To(Succeed())
				Expect(states.Name).To(HavePrefix("Light: Pump"))
				Expect(states.Entries[1].Color).To(Equal(&servicecolor.Ref{
					Variant: servicecolor.FixedRef{Value: color.Color{B: 255, A: 255}},
				}))
			},
		)

		It(
			"Should import a v6 Console typed export carrying camelCase keys",
			func(ctx SpecContext) {
				res := importAndRetrieve(
					ctx,
					"versions/testdata/import_typed_console.json",
					imex.ImportOptions{Parent: proj.ResourceID()},
				)
				Expect(res.Name).To(Equal("Console Typed"))
				Expect(res.Nodes[0].ZIndex).To(Equal(int16(4)))
				cfg, ok := res.Nodes[0].Config.Variant.(schematic.SymbolNodeConfig)
				Expect(ok).To(BeTrue())
				Expect(cfg.OnClickDelay).To(Equal(2 * telem.Millisecond))
			},
		)

		It(
			"Should import a v3 Console state through the legacy chain",
			func(ctx SpecContext) {
				res := importAndRetrieve(
					ctx,
					"versions/testdata/import_v3_state.json",
					imex.ImportOptions{
						Filename: "Legacy Schematic.json",
						Parent:   proj.ResourceID(),
					},
				)
				Expect(res.Name).To(Equal("Legacy Schematic"))
				Expect(res.Nodes[0].ZIndex).To(Equal(int16(3)))
				// The file's only edge connects to a node it lacks.
				Expect(res.Edges).To(BeEmpty())
				cfg, ok := res.Nodes[0].Config.Variant.(schematic.SymbolNodeConfig)
				Expect(ok).To(BeTrue())
				Expect(cfg.Color).To(HaveValue(Equal(servicecolor.Ref{
					Variant: servicecolor.FixedRef{
						Value: MustSucceed(color.Parse("#ff0000")),
					},
				})))
			},
		)

		It("Should reject a file of no tree with no project", func(ctx SpecContext) {
			env := LoadEnvelope("versions/testdata/import_v7.json")
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				_, err := imexSvc.Import(ctx, tx, env, imex.ImportOptions{})
				return err
			})).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("parent: must be a project")),
			))
		})

		It(
			"Should refuse a group that is not in the parent project",
			func(ctx SpecContext) {
				g := svctestutil.CreateGroupInNewProject(ctx, db, projectSvc, groupSvc)
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					_, err := imexSvc.Import(
						ctx,
						tx,
						LoadEnvelope("versions/testdata/import_v7.json"),
						imex.ImportOptions{Parent: proj.ResourceID(), Group: &g.Key},
					)
					return err
				})).To(SatisfyAll(
					MatchError(ContainSubstring(fmt.Sprintf(
						"group: group %s is not in project %s", g.Key, proj.Key,
					))),
					MatchError(ContainSubstring("validation error")),
				))
				Expect(svc.NewRetrieve().
					Where(schematic.MatchGroups(g.Key)).
					Count(ctx, db)).To(BeZero())
			},
		)

		It("Should import a zero scale as the default", func(ctx SpecContext) {
			res := importAndRetrieve(
				ctx,
				"versions/testdata/import_v10_zero_scale.json",
				imex.ImportOptions{Parent: proj.ResourceID()},
			)
			valve, ok := res.Nodes[0].Config.Variant.(schematic.SymbolNodeConfig)
			Expect(ok).To(BeTrue())
			Expect(valve.Scale).To(Equal(1.0))
		})

		It("Should import group members as valid parents", func(ctx SpecContext) {
			res := importAndRetrieve(
				ctx,
				"versions/testdata/import_v11_groups.json",
				imex.ImportOptions{Parent: proj.ResourceID()},
			)
			Expect(res.Nodes).To(HaveLen(3))
			Expect(res.Nodes[0].Parent).To(BeNil())
			Expect(res.Nodes[1].Parent).To(HaveValue(Equal("g1")))
			Expect(res.Nodes[2].Parent).To(HaveValue(Equal("g1")))
		})

		It("Should give each line of a v0.62.0 file that has the key of a valve a "+
			"new key", func(ctx SpecContext) {
			res := importAndRetrieve(
				ctx,
				"testdata/released/v0.62.0/colliding_keys.json",
				imex.ImportOptions{Parent: proj.ResourceID()},
			)
			keys := elementKeys(res)
			Expect(keys).To(HaveLen(12))
			Expect(lo.Uniq(keys)).To(Equal(keys))
			Expect(res.Edges[3].Target).
				To(Equal(schematic.Handle{Node: "drain_a", Param: "2"}))
			Expect(res.Edges[4].Source).
				To(Equal(schematic.Handle{Node: "drain_b", Param: "1"}))
		})

		ItImports(func() Imports {
			return Imports{
				DB:      db,
				Service: imexSvc,
				Type:    "schematic",
				Path:    "versions/testdata/import_v7.json",
				Parent:  proj.ResourceID(),
			}
		})
	})

	Describe("Round trip", func() {
		It(
			"Should preserve schematic content through export then import",
			func(ctx SpecContext) {
				original := schematic.Schematic{
					Project: &proj.Key,
					Name:    "round-trip",
					Nodes: []schematic.Node{
						{Key: "n1", ZIndex: 5, Config: tankCfg("Pump", "#ff0000")},
						{Key: "n2", Config: tankCfg("Tank", "")},
					},
					Edges: []schematic.Edge{{
						Key:    "e1",
						Source: schematic.Handle{Node: "n1", Param: "out"},
						Target: schematic.Handle{Node: "n2", Param: "in"},
						Config: pipeCfg("#00ff00"),
					}},
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).Create(ctx, &original)
				})).To(Succeed())
				env := MustSucceed(
					svc.Export(ctx, db, schematic.ResourceID(original.Key)),
				)
				var id resource.ID
				Expect(db.WithTx(ctx, func(tx gorp.Tx) (err error) {
					id, err = imexSvc.Import(ctx, tx, WireRoundTrip(env),
						imex.ImportOptions{
							Parent:        proj.ResourceID(),
							RenameIfTaken: true,
						})
					return err
				})).To(Succeed())
				key := MustSucceed(uuid.Parse(id.Key))
				Expect(key).ToNot(Equal(original.Key))
				var res schematic.Schematic
				Expect(svc.NewRetrieve().
					Where(schematic.MatchKeys(key)).
					Entry(&res).
					Exec(ctx, db)).To(Succeed())
				Expect(res.Name).To(Equal("round-trip (1)"))
				Expect(res.Handle).To(Equal("round_trip_2"))
				Expect(res.Nodes).To(Equal(original.Nodes))
				Expect(res.Edges).To(Equal(original.Edges))
			},
		)

		DescribeTable(
			"Should keep a node's named color only when the Core holds it",
			func(ctx SpecContext, held bool) {
				named := servicecolor.Named{
					Name:    "Custom",
					Project: &proj.Key,
					Light:   MustSucceed(color.Parse("#123456")),
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return colorSvc.NewWriter(tx).Create(ctx, &named)
				})).To(Succeed())
				ref := &servicecolor.Ref{Variant: servicecolor.NamedRef{Key: named.Key}}
				original := schematic.Schematic{
					Project: &proj.Key,
					Name:    "colored",
					Nodes: []schematic.Node{{
						Key: "n1",
						Config: defaults.Fill(schematic.NodeConfig{
							Variant: schematic.BoxNodeConfig{FillColor: ref},
						}),
					}},
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).Create(ctx, &original)
				})).To(Succeed())
				env := MustSucceed(
					svc.Export(ctx, db, schematic.ResourceID(original.Key)),
				)
				if !held {
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return colorSvc.NewWriter(tx).Delete(ctx, named.Key)
					})).To(Succeed())
				}
				var id resource.ID
				Expect(db.WithTx(ctx, func(tx gorp.Tx) (err error) {
					id, err = imexSvc.Import(ctx, tx, WireRoundTrip(env),
						imex.ImportOptions{
							Parent:        proj.ResourceID(),
							RenameIfTaken: true,
						})
					return err
				})).To(Succeed())
				var res schematic.Schematic
				Expect(svc.NewRetrieve().
					Where(schematic.MatchKeys(MustSucceed(uuid.Parse(id.Key)))).
					Entry(&res).
					Exec(ctx, db)).To(Succeed())
				fill := as[schematic.BoxNodeConfig](
					res.Nodes[0].Config.Variant,
				).FillColor
				if held {
					Expect(fill).To(Equal(ref))
				} else {
					Expect(fill).To(BeNil())
				}
			},
			Entry("held", true),
			Entry("missing", false),
		)

		It(
			"Should give text whose style is missing the default of its place",
			func(ctx SpecContext) {
				style := texttestutil.Create(ctx, db, textSvc, text.Style{
					Name: "Alarm", Size: 20, Weight: 700, Project: &proj.Key,
				})
				ref := texttestutil.Ref(style)
				original := schematic.Schematic{
					Project: &proj.Key,
					Name:    "styled",
					Nodes: []schematic.Node{{
						Key: "n1",
						Config: defaults.Fill(schematic.NodeConfig{
							Variant: schematic.ReadoutNodeConfig{
								TextStyle: ref,
								LabeledConfig: schematic.LabeledConfig{
									Label: schematic.LabelConfig{TextStyle: ref},
								},
							},
						}),
					}},
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).Create(ctx, &original)
				})).To(Succeed())
				env := MustSucceed(svc.Export(ctx, db, original.ResourceID()))
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return textSvc.NewWriter(tx).Delete(ctx, style.Key)
				})).To(Succeed())
				var id resource.ID
				Expect(db.WithTx(ctx, func(tx gorp.Tx) (err error) {
					id, err = imexSvc.Import(ctx, tx, WireRoundTrip(env),
						imex.ImportOptions{
							Parent:        proj.ResourceID(),
							RenameIfTaken: true,
						})
					return err
				})).To(Succeed())
				var res schematic.Schematic
				Expect(svc.NewRetrieve().
					Where(schematic.MatchKeys(MustSucceed(uuid.Parse(id.Key)))).
					Entry(&res).
					Exec(ctx, db)).To(Succeed())
				readout := as[schematic.ReadoutNodeConfig](res.Nodes[0].Config.Variant)
				Expect(readout.TextStyle).To(Equal(texttestutil.Builtin("Readout")))
				Expect(readout.Label.TextStyle).To(Equal(texttestutil.Builtin("Label")))
			},
		)
	})
})
