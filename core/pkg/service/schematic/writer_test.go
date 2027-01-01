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
	"context"
	"encoding/json/v2"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	. "github.com/synnaxlabs/synnax/pkg/service/actions/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/schematic"
	"github.com/synnaxlabs/synnax/pkg/service/schematic/symbol"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/spatial"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/union"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Writer", func() {
	Describe("Create", func() {
		It("Should create a Schematic", func(ctx SpecContext) {
			tx := DeferClose(db.OpenTx())
			s := schematic.Schematic{Project: &proj.Key, Name: "test"}
			Expect(svc.NewWriter(tx).Create(ctx, &s)).To(Succeed())
			Expect(s.Key).ToNot(Equal(uuid.Nil()))
		})

		It("Should create a global schematic", func(ctx SpecContext) {
			tx := DeferClose(db.OpenTx())
			s := schematic.Schematic{Name: "global"}
			Expect(svc.NewWriter(tx).Create(ctx, &s)).To(Succeed())
			var res schematic.Schematic
			Expect(svc.NewRetrieve().
				Where(schematic.MatchKeys(s.Key)).
				Entry(&res).
				Exec(ctx, tx)).To(Succeed())
			Expect(res.Project).To(BeNil())
		})

		// create stores a schematic with one node, decoded from the JSON of its config.
		create := func(
			ctx context.Context,
			tx gorp.Tx,
			config string,
		) (schematic.Key, error) {
			GinkgoHelper()
			var s schematic.Schematic
			Expect(json.Unmarshal([]byte(
				`{"name":"decoded","nodes":[{"key":"n1","config":`+config+`}]}`,
			), &s)).To(Succeed())
			s.Project = &proj.Key
			if err := svc.NewWriter(tx).Create(ctx, &s); err != nil {
				return schematic.Key{}, err
			}
			return s.Key, nil
		}

		DescribeTable("Should keep a decoded config",
			func(ctx SpecContext, config string, matcher OmegaMatcher) {
				tx := DeferClose(db.OpenTx())
				key := MustSucceed(create(ctx, tx, config))
				var res schematic.Schematic
				Expect(svc.NewRetrieve().
					Where(schematic.MatchKeys(key)).
					Entry(&res).
					Exec(ctx, tx)).To(Succeed())
				Expect(res.Nodes[0].Config.Variant).To(matcher)
			},
			Entry(
				"an omitted scale takes the default",
				`{"variant":"symbol","spec":{"type":"builtin","name":"valve"}}`,
				HaveField("Scale", BeEquivalentTo(1)),
			),
			Entry(
				"an explicit zero upper bound stays",
				`{"variant":"gauge","bounds":{"lower":-10,"upper":0}}`,
				HaveField("Bounds", spatial.Endpoints{Lower: -10, Upper: 0}),
			),
			Entry(
				"omitted bounds take the default",
				`{"variant":"gauge"}`,
				HaveField("Bounds", spatial.Endpoints{Lower: 0, Upper: 100}),
			),
			Entry(
				"inverted bounds stay",
				`{"variant":"gauge","bounds":{"lower":100,"upper":0}}`,
				HaveField("Bounds", spatial.Endpoints{Lower: 100, Upper: 0}),
			),
			Entry(
				"a tank keeps its shape, heads, and supports",
				`{"variant":"tank","shape":"horizontal","heads":"dished",`+
					`"supports":"saddles"}`,
				SatisfyAll(
					HaveField(
						"Shape",
						HaveValue(Equal(schematic.VesselShapeHorizontal)),
					),
					HaveField("Heads", HaveValue(Equal(schematic.VesselHeadsDished))),
					HaveField(
						"Supports",
						HaveValue(Equal(schematic.VesselSupportsSaddles)),
					),
				),
			),
			Entry(
				"heads and supports that the shape does not take stay",
				`{"variant":"tank","shape":"sphere","heads":"cone","supports":"saddles"}`,
				SatisfyAll(
					HaveField("Shape", HaveValue(Equal(schematic.VesselShapeSphere))),
					HaveField("Heads", HaveValue(Equal(schematic.VesselHeadsCone))),
					HaveField(
						"Supports",
						HaveValue(Equal(schematic.VesselSupportsSaddles)),
					),
				),
			),
			Entry(
				"legs stay",
				`{"variant":"tank","supports":"legs"}`,
				HaveField("Supports", HaveValue(Equal(schematic.VesselSupportsLegs))),
			),
			Entry(
				"a skirt stays",
				`{"variant":"tank","supports":"skirt"}`,
				HaveField("Supports", HaveValue(Equal(schematic.VesselSupportsSkirt))),
			),
			Entry(
				"lugs stay",
				`{"variant":"tank","supports":"lugs"}`,
				HaveField("Supports", HaveValue(Equal(schematic.VesselSupportsLugs))),
			),
			Entry(
				"a plain tank keeps no shape, heads, supports, or nozzles",
				`{"variant":"tank"}`,
				SatisfyAll(
					HaveField("Shape", BeNil()),
					HaveField("Heads", BeNil()),
					HaveField("Supports", BeNil()),
					HaveField("Nozzles", BeEmpty()),
				),
			),
			Entry(
				"nozzles stay under their keys",
				`{"variant":"tank","nozzles":{"1":{"edge":"top","at":0.5},`+
					`"n":{"edge":"left","at":1,"blind":true,"ends":"welded"}}}`,
				HaveField("Nozzles", map[string]schematic.Nozzle{
					"1": {Edge: spatial.OuterLocationTop, At: 0.5},
					"n": {
						Edge:  spatial.OuterLocationLeft,
						At:    1,
						Blind: true,
						Ends:  new(schematic.EndsWelded),
					},
				}),
			),
			Entry(
				"an empty map of nozzles stays empty",
				`{"variant":"tank","nozzles":{}}`,
				HaveField("Nozzles", BeEmpty()),
			),
		)

		DescribeTable("Should reject a decoded config",
			func(ctx SpecContext, config, msg string) {
				tx := DeferClose(db.OpenTx())
				Expect(create(ctx, tx, config)).Error().To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(msg)),
				))
			},
			Entry(
				"with a zero scale",
				`{"variant":"symbol","spec":{"type":"builtin","name":"valve"},"scale":0}`,
				"nodes.0.config.scale: must be greater than 0",
			),
			Entry(
				"with a step that changes nothing",
				`{"variant":"setpoint","step":0}`,
				"nodes.0.config.step: must be greater than 0",
			),
			Entry(
				"with supports that no vessel stands on",
				`{"variant":"tank","supports":"stilts"}`,
				"nodes.0.config.supports: invalid supports: stilts",
			),
			Entry(
				"with a shape that no vessel takes",
				`{"variant":"tank","shape":"kettle"}`,
				"nodes.0.config.shape: invalid shape: kettle",
			),
			Entry(
				"with a nozzle before the start of its edge",
				`{"variant":"tank","nozzles":{"1":{"edge":"top","at":-0.1}}}`,
				"nodes.0.config.nozzles.1.at: must be greater than or equal to 0",
			),
			Entry(
				"with a nozzle past the end of its edge",
				`{"variant":"tank","nozzles":{"1":{"edge":"right","at":1.5}}}`,
				"nodes.0.config.nozzles.1.at: must be less than or equal to 1",
			),
			Entry(
				"with a nozzle on an edge that a tank does not have",
				`{"variant":"tank","nozzles":{"1":{"edge":"center","at":0}}}`,
				"nodes.0.config.nozzles.1.edge: invalid edge: center",
			),
			Entry(
				"with a nozzle whose ends no part takes",
				`{"variant":"tank","nozzles":{"1":{"edge":"top","at":0.5,"ends":"glued"}}}`,
				"nodes.0.config.nozzles.1.ends: invalid ends: glued",
			),
			Entry(
				"with a nozzle under an empty key",
				`{"variant":"tank","nozzles":{"":{"edge":"top","at":0.5}}}`,
				"nodes.0.config.nozzles: a nozzle needs a key",
			),
		)

		It(
			"Should return a validation error when the name is empty",
			func(ctx SpecContext) {
				tx := DeferClose(db.OpenTx())
				s := schematic.Schematic{Project: &proj.Key}
				Expect(svc.NewWriter(tx).Create(ctx, &s)).
					To(MatchError(ContainSubstring("name: required")))
			},
		)
		It("Should refuse a schematic whose key exists", func(ctx SpecContext) {
			tx := DeferClose(db.OpenTx())
			stored := schematic.Schematic{Project: &proj.Key, Name: "stored"}
			Expect(svc.NewWriter(tx).Create(ctx, &stored)).To(Succeed())
			again := schematic.Schematic{
				Key:     stored.Key,
				Project: &proj.Key,
				Name:    "refused",
			}
			Expect(svc.NewWriter(tx).Create(ctx, &again)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("schematic %s already exists", stored.Key)),
			))
			var res schematic.Schematic
			Expect(svc.NewRetrieve().
				Where(schematic.MatchKeys(stored.Key)).
				Entry(&res).
				Exec(ctx, tx)).To(Succeed())
			Expect(res).To(Equal(stored))
		})

		DescribeTable("Should refuse a schematic whose elements share a key",
			func(ctx SpecContext, nodes, edges []string, msg string) {
				tx := DeferClose(db.OpenTx())
				s := schematic.Schematic{Project: &proj.Key, Name: "shared"}
				for _, k := range nodes {
					s.Nodes = append(
						s.Nodes,
						schematic.Node{Key: k, Config: groupCfg()},
					)
				}
				for _, k := range edges {
					s.Edges = append(s.Edges, schematic.Edge{
						Key:    k,
						Source: schematic.Handle{Node: nodes[0]},
						Target: schematic.Handle{Node: nodes[1]},
						Config: electricCfg(),
					})
				}
				Expect(svc.NewWriter(tx).Create(ctx, &s)).To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(msg)),
				))
			},
			Entry(
				"a node and an edge",
				[]string{"a", "b"},
				[]string{"b"},
				"the key \"b\" of edges.0 is the key of another element",
			),
			Entry(
				"two nodes",
				[]string{"a", "b", "a"},
				nil,
				"the key \"a\" of nodes.2 is the key of another element",
			),
			Entry(
				"two edges",
				[]string{"a", "b"},
				[]string{"e1", "e2", "e1"},
				"the key \"e1\" of edges.2 is the key of another element",
			),
		)

		It(
			"Should broadcast the create with the writer's dispatch key after commit",
			func(ctx SpecContext) {
				tx := DeferClose(db.OpenTx())
				rec := &Recorder[schematic.Key, schematic.Action]{}
				DeferCleanup(svc.OnAction(rec.Record))
				v := schematic.Schematic{Project: &proj.Key, Name: "broadcast"}
				Expect(
					svc.NewWriter(tx).WithDispatchKey("dk-1").Create(ctx, &v),
				).To(Succeed())
				Expect(rec.Snapshot()).To(BeEmpty())
				Expect(tx.Commit(ctx)).To(Succeed())
				seen := rec.Snapshot()
				Expect(seen).To(HaveLen(1))
				Expect(seen[0].Key).To(Equal(v.Key))
				Expect(seen[0].DispatchKey).To(Equal("dk-1"))
				Expect(seen[0].Actions).To(HaveLen(1))
				Expect(seen[0].Actions[0].Type).To(Equal(schematic.ActionTypeCreate))
			},
		)

		It(
			"Should not broadcast a create whose transaction closes uncommitted",
			func(ctx SpecContext) {
				rec := &Recorder[schematic.Key, schematic.Action]{}
				DeferCleanup(svc.OnAction(rec.Record))
				uncommitted := db.OpenTx()
				v := schematic.Schematic{Project: &proj.Key, Name: "discarded"}
				Expect(
					svc.NewWriter(uncommitted).Create(ctx, &v),
				).To(Succeed())
				Expect(uncommitted.Close()).To(Succeed())
				Expect(rec.Snapshot()).To(BeEmpty())
			},
		)
	})
	Describe("CreateMany", func() {
		It("Should create multiple schematics", func(ctx SpecContext) {
			tx := DeferClose(db.OpenTx())
			schematics := []schematic.Schematic{
				{Name: "schematic-1", Project: &proj.Key},
				{Name: "schematic-2", Project: &proj.Key},
			}
			Expect(
				svc.NewWriter(tx).CreateMany(ctx, &schematics),
			).To(Succeed())

			var retrieved []schematic.Schematic
			Expect(svc.NewRetrieve().Where(schematic.MatchKeys(
				schematics[0].Key,
				schematics[1].Key,
			)).Entries(&retrieved).Exec(ctx, tx)).To(Succeed())
			Expect(retrieved).To(HaveLen(2))
		})
	})
	Describe("Apply of a project move", func() {
		It("Should move the schematic into the project", func(ctx SpecContext) {
			tx := DeferClose(db.OpenTx())
			dest := project.Project{Name: uuid.New().String()}
			Expect(projectSvc.NewWriter(tx).Create(ctx, &dest)).To(Succeed())
			v := schematic.Schematic{Project: &proj.Key, Name: "moved"}
			Expect(svc.NewWriter(tx).Create(ctx, &v)).To(Succeed())
			Expect(svc.NewWriter(tx).Apply(ctx, v.Key, setProject(dest.Key))).
				To(BeEmpty())
			var res schematic.Schematic
			Expect(svc.NewRetrieve().
				Where(schematic.MatchKeys(v.Key)).
				Entry(&res).
				Exec(ctx, tx)).To(Succeed())
			Expect(res.Project).To(HaveValue(Equal(dest.Key)))
		})

		It("Should reject a project that does not exist", func(ctx SpecContext) {
			tx := DeferClose(db.OpenTx())
			v := schematic.Schematic{Project: &proj.Key, Name: "stuck"}
			Expect(svc.NewWriter(tx).Create(ctx, &v)).To(Succeed())
			Expect(svc.NewWriter(tx).Apply(ctx, v.Key, setProject(uuid.New()))).
				Error().To(MatchError(ContainSubstring("does not exist")))
		})
	})

	Describe("Dispatch", func() {
		It(
			"Should reject an action that leaves the schematic invalid",
			func(ctx SpecContext) {
				s := schematic.Schematic{Project: &proj.Key, Name: "test"}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).Create(ctx, &s)
				})).To(Succeed())
				Expect(
					dispatch(ctx, s.Key, "session-1", []schematic.Action{
						schematic.NewSetAction(schematic.SetPayload{
							Path:  []string{"name"},
							Value: "",
						}),
					}),
				).To(MatchError(ContainSubstring("name: required")))
				var res schematic.Schematic
				Expect(
					svc.NewRetrieve().
						Where(schematic.MatchKeys(s.Key)).
						Entry(&res).
						Exec(ctx, db),
				).To(Succeed())
				Expect(res.Name).To(Equal("test"))
			},
		)
		It("Should reject a dispatch that sets a zero scale", func(ctx SpecContext) {
			var s schematic.Schematic
			Expect(json.Unmarshal([]byte(
				`{"name":"valves","nodes":[{"key":"v1",`+
					`"config":{"variant":"symbol",`+
					`"spec":{"type":"builtin","name":"valve"}}}]}`,
			), &s)).To(Succeed())
			s.Project = &proj.Key
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Create(ctx, &s)
			})).To(Succeed())
			Expect(dispatch(ctx, s.Key, "session-1", []schematic.Action{
				schematic.NewSetAction(schematic.SetPayload{
					Path:  []string{"nodes", "v1", "config", "scale"},
					Value: 0.0,
				}),
			})).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(
					ContainSubstring("scale"),
				),
			))
		})

		It("Should reject a create that sets a stored positive scale to zero", func(
			ctx SpecContext,
		) {
			var s schematic.Schematic
			Expect(json.Unmarshal([]byte(
				`{"name":"valves","nodes":[{"key":"v1",`+
					`"config":{"variant":"symbol",`+
					`"spec":{"type":"builtin","name":"valve"}}}]}`,
			), &s)).To(Succeed())
			s.Project = &proj.Key
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Create(ctx, &s)
			})).To(Succeed())
			var edited schematic.Schematic
			Expect(json.Unmarshal([]byte(
				`{"name":"valves","nodes":[{"key":"v1",`+
					`"config":{"variant":"symbol",`+
					`"spec":{"type":"builtin","name":"valve"},"scale":0}}]}`,
			), &edited)).To(Succeed())
			edited.Key = s.Key
			edited.Project = &proj.Key
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Create(ctx, &edited)
			})).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(
					ContainSubstring("scale"),
				),
			))
		})

		DescribeTable("Should reject a create whose config has no variant",
			func(ctx SpecContext, s schematic.Schematic, msg string) {
				s.Project = &proj.Key
				s.Name = "unconfigured"
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).Create(ctx, &s)
				})).To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(msg)),
				))
			},
			Entry(
				"on a node",
				schematic.Schematic{Nodes: []schematic.Node{{Key: "n1"}}},
				"nodes.0.config.variant: required",
			),
			Entry(
				"on an edge",
				schematic.Schematic{
					Nodes: []schematic.Node{
						{Key: "n1", Config: groupCfg()},
						{Key: "n2", Config: groupCfg()},
					},
					Edges: []schematic.Edge{{
						Key:    "e1",
						Source: schematic.Handle{Node: "n1"},
						Target: schematic.Handle{Node: "n2"},
					}},
				},
				"edges.0.config.variant: required",
			),
		)

		Describe("A dispatch to a stored valve", func() {
			var s schematic.Schematic
			BeforeEach(func(ctx SpecContext) {
				s = schematic.Schematic{}
				Expect(json.Unmarshal([]byte(
					`{"name":"valves","nodes":[`+
						`{"key":"v0","config":{"variant":"tank"}},`+
						`{"key":"v1","config":{"variant":"symbol",`+
						`"spec":{"type":"builtin","name":"valve"}}}]}`,
				), &s)).To(Succeed())
				s.Project = &proj.Key
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).Create(ctx, &s)
				})).To(Succeed())
			})

			DescribeTable("Should be rejected when it",
				func(ctx SpecContext, a schematic.Action, msg string) {
					Expect(dispatch(ctx, s.Key, "session-1", []schematic.Action{a})).
						To(SatisfyAll(
							MatchError(validate.ErrValidation),
							MatchError(ContainSubstring(msg)),
						))
				},
				Entry(
					"clears the config",
					schematic.NewSetAction(schematic.SetPayload{
						Path: []string{"nodes", "v1", "config"},
					}),
					"[nodes, v1, config]: the document requires a value",
				),
				Entry(
					"sets a node with no config",
					schematic.NewSetNodeAction(schematic.SetNodePayload{
						Node: schematic.Node{Key: "v1"},
					}),
					"nodes.1.config.variant: required",
				),
				Entry(
					"sets a value that fails the config's schema",
					schematic.NewSetAction(schematic.SetPayload{
						Path: []string{"nodes", "v0", "config", "text_style"},
						Value: map[string]any{
							"type": "fixed", "size": 7, "weight": 400,
						},
					}),
					"nodes.0.config.text_style.size: must be greater than or equal to 8",
				),
			)
		})

		Describe("A dispatch to a stored edge", func() {
			var s schematic.Schematic
			BeforeEach(func(ctx SpecContext) {
				s = schematic.Schematic{}
				Expect(json.Unmarshal([]byte(
					`{"name":"edges","nodes":[`+
						`{"key":"a","config":{"variant":"symbol",`+
						`"spec":{"type":"builtin","name":"cap"}}},`+
						`{"key":"b","config":{"variant":"symbol",`+
						`"spec":{"type":"builtin","name":"cap"}}}],"edges":[`+
						`{"key":"e1","source":{"node":"a","param":"o"},`+
						`"target":{"node":"b","param":"i"},`+
						`"config":{"variant":"pipe",`+
						`"stroke_color":{"type":"fixed","value":"#ff0000"}}}]}`,
				), &s)).To(Succeed())
				s.Project = &proj.Key
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).Create(ctx, &s)
				})).To(Succeed())
			})

			retrieve := func(ctx SpecContext) schematic.SegmentedEdgeConfig {
				GinkgoHelper()
				var res schematic.Schematic
				Expect(svc.NewRetrieve().
					Where(schematic.MatchKeys(s.Key)).
					Entry(&res).
					Exec(ctx, db)).To(Succeed())
				pipe, ok := res.Edges[0].Config.Variant.(schematic.PipeEdgeConfig)
				Expect(ok).To(BeTrue())
				return pipe.SegmentedEdgeConfig
			}

			setStrokeWidth := func(w uint8) schematic.Action {
				return schematic.NewSetAction(schematic.SetPayload{
					Path:  []string{"edges", "e1", "config", "stroke_width"},
					Value: w,
				})
			}

			DescribeTable("Should refuse an element with the key of another element",
				func(ctx SpecContext, a schematic.Action, msg string) {
					Expect(dispatch(ctx, s.Key, "session-1", []schematic.Action{a})).
						To(SatisfyAll(
							MatchError(validate.ErrValidation),
							MatchError(ContainSubstring(msg)),
						))
				},
				Entry(
					"in a node set with the key of an edge",
					schematic.NewSetNodeAction(schematic.SetNodePayload{
						Node: schematic.Node{Key: "e1", Config: groupCfg()},
					}),
					"the key \"e1\" of edges.0 is the key of another element",
				),
				Entry(
					"in an edge added with the key of a node",
					schematic.NewAddEdgeAction(schematic.AddEdgePayload{
						Edge: schematic.Edge{
							Key:    "a",
							Source: schematic.Handle{Node: "a", Param: "o"},
							Target: schematic.Handle{Node: "b", Param: "i"},
							Config: electricCfg(),
						},
					}),
					"the key \"a\" of edges.1 is the key of another element",
				),
			)

			It("Should set the stacking rank of the edge", func(ctx SpecContext) {
				Expect(dispatch(ctx, s.Key, "session-1", []schematic.Action{
					schematic.NewSetAction(schematic.SetPayload{
						Path:  []string{"edges", "e1", "z_index"},
						Value: 3,
					}),
				})).To(Succeed())
				var res schematic.Schematic
				Expect(svc.NewRetrieve().
					Where(schematic.MatchKeys(s.Key)).
					Entry(&res).
					Exec(ctx, db)).To(Succeed())
				Expect(res.Edges[0].ZIndex).To(BeEquivalentTo(3))
			})

			It("Should store the default stroke width", func(ctx SpecContext) {
				Expect(retrieve(ctx).StrokeWidth).To(BeEquivalentTo(2))
			})

			DescribeTable("Should set a stroke width within bounds",
				func(ctx SpecContext, w uint8) {
					Expect(dispatch(ctx, s.Key, "session-1", []schematic.Action{
						setStrokeWidth(w),
					})).To(Succeed())
					Expect(retrieve(ctx).StrokeWidth).To(Equal(w))
				},
				Entry("at 1", uint8(1)),
				Entry("at 20", uint8(20)),
			)

			DescribeTable("Should reject a stroke width out of bounds",
				func(ctx SpecContext, w uint8) {
					Expect(dispatch(ctx, s.Key, "session-1", []schematic.Action{
						setStrokeWidth(w),
					})).To(SatisfyAll(
						MatchError(validate.ErrValidation),
						MatchError(ContainSubstring("stroke_width")),
					))
					Expect(retrieve(ctx).StrokeWidth).To(BeEquivalentTo(2))
				},
				Entry("at 0", uint8(0)),
				Entry("at 21", uint8(21)),
			)

			It("Should clear the stroke color", func(ctx SpecContext) {
				Expect(retrieve(ctx).StrokeColor).To(Equal(fixedColor("#ff0000")))
				Expect(dispatch(ctx, s.Key, "session-1", []schematic.Action{
					schematic.NewSetAction(schematic.SetPayload{
						Path: []string{"edges", "e1", "config", "stroke_color"},
					}),
				})).To(Succeed())
				Expect(retrieve(ctx).StrokeColor).To(BeNil())
			})

			setLabelPosition := func(along float64) schematic.Action {
				return schematic.NewSetAction(schematic.SetPayload{
					Path:  []string{"edges", "e1", "config", "label", "positions"},
					Value: []schematic.EdgeLabelPosition{{Along: along}},
				})
			}

			DescribeTable("Should set a label position on the edge",
				func(ctx SpecContext, along float64) {
					Expect(dispatch(ctx, s.Key, "session-1", []schematic.Action{
						setLabelPosition(along),
					})).To(Succeed())
					Expect(retrieve(ctx).Label.Positions).To(Equal(
						[]schematic.EdgeLabelPosition{{Along: along}},
					))
				},
				Entry("at the source", 0.0),
				Entry("at the target", 1.0),
			)

			DescribeTable("Should reject a label position off the edge",
				func(ctx SpecContext, along float64) {
					Expect(dispatch(ctx, s.Key, "session-1", []schematic.Action{
						setLabelPosition(along),
					})).To(SatisfyAll(
						MatchError(validate.ErrValidation),
						MatchError(ContainSubstring("along")),
					))
					Expect(retrieve(ctx).Label.Positions).To(BeEmpty())
				},
				Entry("before the source", -0.1),
				Entry("past the target", 1.1),
			)
		})

		Describe("A dispatch to a stored tank", func() {
			var s schematic.Schematic
			BeforeEach(func(ctx SpecContext) {
				s = schematic.Schematic{}
				Expect(json.Unmarshal([]byte(
					`{"name":"tanks","nodes":[{"key":"t1","config":`+
						`{"variant":"tank","nozzles":{"4":{"edge":"bottom","at":0.5}}}}]}`,
				), &s)).To(Succeed())
				s.Project = &proj.Key
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).Create(ctx, &s)
				})).To(Succeed())
			})

			retrieve := func(ctx SpecContext) map[string]schematic.Nozzle {
				GinkgoHelper()
				var res schematic.Schematic
				Expect(svc.NewRetrieve().
					Where(schematic.MatchKeys(s.Key)).
					Entry(&res).
					Exec(ctx, db)).To(Succeed())
				tank, ok := res.Nodes[0].Config.Variant.(schematic.TankNodeConfig)
				Expect(ok).To(BeTrue())
				return tank.Nozzles
			}

			nozzlePath := func(key string) []string {
				return []string{"nodes", "t1", "config", "nozzles", key}
			}

			It("Should add a nozzle and keep the others", func(ctx SpecContext) {
				Expect(dispatch(ctx, s.Key, "session-1", []schematic.Action{
					schematic.NewSetAction(schematic.SetPayload{
						Path: nozzlePath("n1"),
						Value: schematic.Nozzle{
							Edge: spatial.OuterLocationRight,
							At:   0.3,
						},
					}),
				})).To(Succeed())
				Expect(retrieve(ctx)).To(Equal(map[string]schematic.Nozzle{
					"4":  {Edge: spatial.OuterLocationBottom, At: 0.5},
					"n1": {Edge: spatial.OuterLocationRight, At: 0.3},
				}))
			})

			It("Should remove one nozzle", func(ctx SpecContext) {
				Expect(dispatch(ctx, s.Key, "session-1", []schematic.Action{
					schematic.NewRemoveAction(schematic.RemovePayload{
						Path: []string{"nodes", "t1", "config", "nozzles"},
						Key:  "4",
					}),
				})).To(Succeed())
				Expect(retrieve(ctx)).To(BeEmpty())
			})

			It("Should replace a nozzle whole", func(ctx SpecContext) {
				Expect(dispatch(ctx, s.Key, "session-1", []schematic.Action{
					schematic.NewSetAction(schematic.SetPayload{
						Path: nozzlePath("4"),
						Value: schematic.Nozzle{
							Edge:  spatial.OuterLocationBottom,
							At:    0.5,
							Blind: true,
						},
					}),
				})).To(Succeed())
				Expect(retrieve(ctx)["4"].Blind).To(BeTrue())
			})

			It("Should refuse a path into a nozzle", func(ctx SpecContext) {
				Expect(dispatch(ctx, s.Key, "session-1", []schematic.Action{
					schematic.NewSetAction(schematic.SetPayload{
						Path:  append(nozzlePath("4"), "blind"),
						Value: true,
					}),
				})).To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring("the value takes only a whole set")),
				))
				Expect(retrieve(ctx)["4"].Blind).To(BeFalse())
			})

			It("Should refuse a nozzle off its edge", func(ctx SpecContext) {
				Expect(dispatch(ctx, s.Key, "session-1", []schematic.Action{
					schematic.NewSetAction(schematic.SetPayload{
						Path:  nozzlePath("n1"),
						Value: schematic.Nozzle{Edge: spatial.OuterLocationTop, At: 2},
					}),
				})).To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring("at")),
				))
				Expect(retrieve(ctx)).To(HaveLen(1))
			})
		})

		Describe("A dispatch to the bounds of a stored state", func() {
			var s schematic.Schematic
			BeforeEach(func(ctx SpecContext) {
				s = schematic.Schematic{}
				Expect(json.Unmarshal([]byte(
					`{"name":"pumps","nodes":[{"key":"p1","config":`+
						`{"variant":"symbol","spec":{"type":"builtin","name":"pump"},`+
						`"states":[{"key":"rate","bounds":{"lower":-1,"upper":0}}]}}]}`,
				), &s)).To(Succeed())
				s.Project = &proj.Key
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).Create(ctx, &s)
				})).To(Succeed())
			})

			retrieve := func(ctx SpecContext) spatial.ClosedBounds {
				GinkgoHelper()
				var res schematic.Schematic
				Expect(svc.NewRetrieve().
					Where(schematic.MatchKeys(s.Key)).
					Entry(&res).
					Exec(ctx, db)).To(Succeed())
				pump, ok := res.Nodes[0].Config.Variant.(schematic.SymbolNodeConfig)
				Expect(ok).To(BeTrue())
				return *pump.States[0].Bounds
			}

			setEnd := func(end string, value float64) schematic.Action {
				return schematic.NewSetAction(schematic.SetPayload{
					Path: []string{
						"nodes",
						"p1",
						"config",
						"states",
						"rate",
						"bounds",
						end,
					},
					Value: value,
				})
			}

			It("Should set one end and keep the other", func(ctx SpecContext) {
				Expect(dispatch(ctx, s.Key, "session-1", []schematic.Action{
					setEnd("upper", 20),
				})).To(Succeed())
				Expect(
					retrieve(ctx),
				).To(Equal(spatial.ClosedBounds{Lower: -1, Upper: 20}))
			})

			It(
				"Should set both ends in an order that passes through empty bounds",
				func(ctx SpecContext) {
					Expect(dispatch(ctx, s.Key, "session-1", []schematic.Action{
						setEnd("lower", 0),
						setEnd("upper", 20),
					})).To(Succeed())
					Expect(
						retrieve(ctx),
					).To(Equal(spatial.ClosedBounds{Lower: 0, Upper: 20}))
				},
			)

			It(
				"Should refuse an end that leaves the bounds empty",
				func(ctx SpecContext) {
					Expect(dispatch(ctx, s.Key, "session-1", []schematic.Action{
						setEnd("lower", 5),
					})).To(SatisfyAll(
						MatchError(validate.ErrValidation),
						MatchError(ContainSubstring("must be less than upper")),
					))
					Expect(
						retrieve(ctx),
					).To(Equal(spatial.ClosedBounds{Lower: -1, Upper: 0}))
				},
			)
		})

		Describe("A dispatch to the readout of a stored symbol", func() {
			var s schematic.Schematic
			BeforeEach(func(ctx SpecContext) {
				s = schematic.Schematic{}
				Expect(json.Unmarshal([]byte(
					`{"name":"valves","nodes":[{"key":"v1","config":`+
						`{"variant":"symbol","spec":{"type":"builtin","name":"valve"}}}]}`,
				), &s)).To(Succeed())
				s.Project = &proj.Key
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).Create(ctx, &s)
				})).To(Succeed())
			})

			retrieve := func(ctx SpecContext) schematic.ReadoutConfig {
				GinkgoHelper()
				var res schematic.Schematic
				Expect(svc.NewRetrieve().
					Where(schematic.MatchKeys(s.Key)).
					Entry(&res).
					Exec(ctx, db)).To(Succeed())
				valve, ok := res.Nodes[0].Config.Variant.(schematic.SymbolNodeConfig)
				Expect(ok).To(BeTrue())
				return valve.Readout
			}

			set := func(field string, value any) schematic.Action {
				return schematic.NewSetAction(schematic.SetPayload{
					Path:  []string{"nodes", "v1", "config", "readout", field},
					Value: value,
				})
			}

			It("Should show the readout of a symbol that stores none", func(
				ctx SpecContext,
			) {
				Expect(retrieve(ctx)).To(BeZero())
			})

			It("Should hide the readout and clear the choice", func(ctx SpecContext) {
				Expect(dispatch(ctx, s.Key, "session-1", []schematic.Action{
					set("hidden", true),
				})).To(Succeed())
				Expect(
					retrieve(ctx),
				).To(Equal(schematic.ReadoutConfig{Hidden: new(true)}))
				Expect(dispatch(ctx, s.Key, "session-1", []schematic.Action{
					set("hidden", nil),
				})).To(Succeed())
				Expect(retrieve(ctx)).To(BeZero())
			})

			It("Should store a readout that shows", func(ctx SpecContext) {
				Expect(dispatch(ctx, s.Key, "session-1", []schematic.Action{
					set("hidden", false),
				})).To(Succeed())
				Expect(retrieve(ctx)).
					To(Equal(schematic.ReadoutConfig{Hidden: new(false)}))
			})
		})

		It("Should set one end of the bounds of a stored matcher", func(
			ctx SpecContext,
		) {
			var s schematic.Schematic
			Expect(json.Unmarshal([]byte(
				`{"name":"pumps","nodes":[{"key":"p1","config":`+
					`{"variant":"symbol","spec":{"type":"builtin","name":"pump"},`+
					`"states":[{"key":"active","match":{"type":"within",`+
					`"bounds":{"lower":1,"upper":2}}}]}}]}`,
			), &s)).To(Succeed())
			s.Project = &proj.Key
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Create(ctx, &s)
			})).To(Succeed())
			Expect(dispatch(ctx, s.Key, "session-1", []schematic.Action{
				schematic.NewSetAction(schematic.SetPayload{
					Path: []string{
						"nodes",
						"p1",
						"config",
						"states",
						"active",
						"match",
						"bounds",
						"upper",
					},
					Value: float64(9),
				}),
			})).To(Succeed())
			var res schematic.Schematic
			Expect(svc.NewRetrieve().
				Where(schematic.MatchKeys(s.Key)).
				Entry(&res).
				Exec(ctx, db)).To(Succeed())
			pump, ok := res.Nodes[0].Config.Variant.(schematic.SymbolNodeConfig)
			Expect(ok).To(BeTrue())
			Expect(pump.States[0].Match.Variant).To(Equal(symbol.WithinMatcher{
				Bounds: spatial.Bounds{Lower: 1, Upper: 9},
			}))
		})

		Describe("A dispatch to a stored group", func() {
			var s schematic.Schematic
			BeforeEach(func(ctx SpecContext) {
				s = schematic.Schematic{}
				Expect(json.Unmarshal([]byte(
					`{"name":"groups","nodes":[`+
						`{"key":"g1","config":{"variant":"group_box"}},`+
						`{"key":"g2","config":{"variant":"group_box"},"parent":"g1"},`+
						`{"key":"v1","config":{"variant":"symbol",`+
						`"spec":{"type":"builtin","name":"valve"}}}]}`,
				), &s)).To(Succeed())
				s.Project = &proj.Key
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).Create(ctx, &s)
				})).To(Succeed())
			})
			setParent := func(key, parent string) schematic.Action {
				return schematic.NewSetAction(schematic.SetPayload{
					Path:  []string{"nodes", key, "parent"},
					Value: parent,
				})
			}

			It("Should lock and unlock a group box", func(ctx SpecContext) {
				lock := func(locked bool) bool {
					GinkgoHelper()
					Expect(dispatch(ctx, s.Key, "session-1", []schematic.Action{
						schematic.NewSetAction(schematic.SetPayload{
							Path:  []string{"nodes", "g1", "locked"},
							Value: locked,
						}),
					})).To(Succeed())
					var res schematic.Schematic
					Expect(svc.NewRetrieve().
						Where(schematic.MatchKeys(s.Key)).
						Entry(&res).
						Exec(ctx, db)).To(Succeed())
					return res.Nodes[0].Locked
				}
				Expect(lock(true)).To(BeTrue())
				Expect(lock(false)).To(BeFalse())
			})

			It("Should accept a parent that is a group box", func(ctx SpecContext) {
				Expect(dispatch(ctx, s.Key, "session-1", []schematic.Action{
					setParent("v1", "g2"),
				})).To(Succeed())
			})

			DescribeTable("Should be rejected when it",
				func(ctx SpecContext, a schematic.Action, msg string) {
					Expect(dispatch(ctx, s.Key, "session-1", []schematic.Action{a})).
						To(SatisfyAll(
							MatchError(validate.ErrValidation),
							MatchError(ContainSubstring(msg)),
						))
				},
				Entry(
					"sets a parent that is not a group box",
					setParent("g1", "v1"),
					"nodes.0.parent: v1 is not a group box of the schematic",
				),
				Entry(
					"sets a parent that is not a node",
					setParent("v1", "ghost"),
					"nodes.2.parent: ghost is not a group box of the schematic",
				),
				Entry(
					"sets a node as its own parent",
					setParent("g1", "g1"),
					"nodes.0.parent: the parents of g1 form a cycle",
				),
				Entry(
					"closes a cycle of parents",
					setParent("g1", "g2"),
					"nodes.0.parent: the parents of g1 form a cycle",
				),
			)
		})

		It("Should reject a create whose parent is not a group box", func(
			ctx SpecContext,
		) {
			var s schematic.Schematic
			Expect(json.Unmarshal([]byte(
				`{"name":"valves","nodes":[`+
					`{"key":"v0","config":{"variant":"symbol",`+
					`"spec":{"type":"builtin","name":"valve"}}},`+
					`{"key":"v1","config":{"variant":"symbol",`+
					`"spec":{"type":"builtin","name":"valve"}},"parent":"v0"}]}`,
			), &s)).To(Succeed())
			s.Project = &proj.Key
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Create(ctx, &s)
			})).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(
					ContainSubstring("nodes.1.parent: v0 is not a group box"),
				),
			))
		})

		It("Should reject an action with no payload", func(ctx SpecContext) {
			s := schematic.Schematic{Project: &proj.Key, Name: "test"}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Create(ctx, &s)
			})).To(Succeed())
			Expect(
				dispatch(ctx, s.Key, "session-1", []schematic.Action{
					{Type: schematic.ActionTypeSet},
				}),
			).To(MatchError(union.ErrMissingPayload))
		})

		It(
			"Should reject a create without changing the schematic it names",
			func(ctx SpecContext) {
				target := schematic.Schematic{Project: &proj.Key, Name: "target"}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).Create(ctx, &target)
				})).To(Succeed())
				other := schematic.Schematic{Project: &proj.Key, Name: "other"}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).Create(ctx, &other)
				})).To(Succeed())
				Expect(dispatch(ctx, target.Key, "d1", []schematic.Action{
					schematic.NewCreateAction(schematic.CreatePayload{
						Schematic: schematic.Schematic{
							Key:  other.Key,
							Name: "overwritten",
						},
					}),
				})).To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(
						ContainSubstring("only the Core dispatches a schematic create"),
					),
				))
				var res schematic.Schematic
				Expect(svc.NewRetrieve().
					Where(schematic.MatchKeys(other.Key)).
					Entry(&res).
					Exec(ctx, db)).To(Succeed())
				Expect(res.Name).To(Equal("other"))
			},
		)

		It("Should apply a single SetNodePosition action", func(ctx SpecContext) {
			s := schematic.Schematic{
				Project: &proj.Key,
				Name:    "test",
				Nodes: []schematic.Node{
					{Key: "n1", Config: tankCfg("", "")},
				},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Create(ctx, &s)
			})).To(Succeed())
			Expect(
				dispatch(ctx, s.Key, "session-1", []schematic.Action{
					schematic.NewSetNodePositionAction(schematic.SetNodePositionPayload{
						Key:      "n1",
						Position: spatial.XY{X: 100, Y: 200},
					}),
				}),
			).To(Succeed())
			var res schematic.Schematic
			Expect(
				svc.NewRetrieve().
					Where(schematic.MatchKeys(s.Key)).
					Entry(&res).
					Exec(ctx, db),
			).To(Succeed())
			Expect(res.Nodes).To(HaveLen(1))
			Expect(res.Nodes[0].Position).To(Equal(spatial.XY{X: 100, Y: 200}))
		})
		It(
			"Should apply a sequence of mixed actions atomically",
			func(ctx SpecContext) {
				s := schematic.Schematic{Project: &proj.Key, Name: "test"}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).Create(ctx, &s)
				})).To(Succeed())
				Expect(
					dispatch(ctx, s.Key, "session-1", []schematic.Action{
						schematic.NewSetNodeAction(schematic.SetNodePayload{
							Node: schematic.Node{
								Key:      "n1",
								Position: spatial.XY{X: 1, Y: 2},
								Config:   tankCfg("", ""),
							},
						}),
						schematic.NewSetNodeAction(schematic.SetNodePayload{
							Node: schematic.Node{
								Key:      "n2",
								Position: spatial.XY{X: 3, Y: 4},
								Config:   tankCfg("", ""),
							},
						}),
						schematic.NewAddEdgeAction(schematic.AddEdgePayload{
							Edge: schematic.Edge{
								Key:    "e1",
								Source: schematic.Handle{Node: "n1"},
								Target: schematic.Handle{Node: "n2"},
								Config: pipeCfg(""),
							},
						}),
					}),
				).To(Succeed())
				var res schematic.Schematic
				Expect(
					svc.NewRetrieve().
						Where(schematic.MatchKeys(s.Key)).
						Entry(&res).
						Exec(ctx, db),
				).To(Succeed())
				Expect(res.Nodes).To(HaveLen(2))
				Expect(res.Edges).To(HaveLen(1))
			},
		)
		It(
			"Should be a no-op when actions reference non-existent keys",
			func(ctx SpecContext) {
				s := schematic.Schematic{Project: &proj.Key, Name: "test"}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).Create(ctx, &s)
				})).To(Succeed())
				Expect(
					dispatch(ctx, s.Key, "session-1", []schematic.Action{
						schematic.NewRemoveNodeAction(
							schematic.RemoveNodePayload{Key: "ghost"},
						),
						schematic.NewRemoveEdgeAction(
							schematic.RemoveEdgePayload{Key: "ghost-edge"},
						),
					}),
				).To(Succeed())
				var res schematic.Schematic
				Expect(
					svc.NewRetrieve().
						Where(schematic.MatchKeys(s.Key)).
						Entry(&res).
						Exec(ctx, db),
				).To(Succeed())
				Expect(res.Nodes).To(BeEmpty())
				Expect(res.Edges).To(BeEmpty())
			},
		)

		It(
			"Should notify subscribers with the dispatched ScopedAction on success",
			func(ctx SpecContext) {
				s := schematic.Schematic{Project: &proj.Key, Name: "observed"}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).Create(ctx, &s)
				})).To(Succeed())
				rec := &Recorder[schematic.Key, schematic.Action]{}
				disconnect := svc.OnAction(rec.Record)
				DeferCleanup(disconnect)
				actions := []schematic.Action{
					schematic.NewSetNodeAction(schematic.SetNodePayload{
						Node: schematic.Node{Key: "n1", Config: tankCfg("", "")},
					}),
					schematic.NewSetNodePositionAction(schematic.SetNodePositionPayload{
						Key:      "n1",
						Position: spatial.XY{X: 5, Y: 5},
					}),
				}
				Expect(
					dispatch(ctx, s.Key, "client-xyz", actions),
				).To(Succeed())
				seen := rec.Snapshot()
				Expect(seen).To(HaveLen(1))
				Expect(seen[0].Key).To(Equal(s.Key))
				Expect(seen[0].DispatchKey).To(Equal("client-xyz"))
				Expect(seen[0].Seq).To(BeNumerically(">", uint64(0)))
				Expect(seen[0].Actions).To(HaveLen(2))
				Expect(seen[0].Actions[0].Type).To(Equal(schematic.ActionTypeSetNode))
				Expect(
					seen[0].Actions[1].Type,
				).To(Equal(schematic.ActionTypeSetNodePosition))
			},
		)

		It(
			"Should stamp strictly increasing Seq values onto successive Dispatch broadcasts",
			func(ctx SpecContext) {
				s := schematic.Schematic{Project: &proj.Key, Name: "seq-test"}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).Create(ctx, &s)
				})).To(Succeed())
				rec := &Recorder[schematic.Key, schematic.Action]{}
				DeferCleanup(svc.OnAction(rec.Record))
				action := []schematic.Action{
					schematic.NewSetNodeAction(schematic.SetNodePayload{
						Node: schematic.Node{Key: "n1", Config: tankCfg("", "")},
					}),
				}
				for range 3 {
					Expect(
						dispatch(ctx, s.Key, "client-xyz", action),
					).To(Succeed())
				}
				seen := rec.Snapshot()
				Expect(seen).To(HaveLen(3))
				Expect(seen[1].Seq).To(BeNumerically(">", seen[0].Seq))
				Expect(seen[2].Seq).To(BeNumerically(">", seen[1].Seq))
			},
		)

		It(
			"Should fail with query.ErrNotFound and not notify subscribers when the target schematic does not exist",
			func(ctx SpecContext) {
				rec := &Recorder[schematic.Key, schematic.Action]{}
				DeferCleanup(svc.OnAction(rec.Record))
				Expect(
					dispatch(ctx, uuid.New(), "client-xyz", []schematic.Action{
						schematic.NewRemoveNodeAction(
							schematic.RemoveNodePayload{Key: "n1"},
						),
					}),
				).To(MatchError(query.ErrNotFound))
				Expect(rec.Snapshot()).To(BeEmpty())
			},
		)
	})
})
