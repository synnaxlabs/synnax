// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package arc_test

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/graph"
	"github.com/synnaxlabs/arc/ir"
	text "github.com/synnaxlabs/arc/text/versions/v1"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/arc/versions"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	v3 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v3"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	. "github.com/synnaxlabs/synnax/pkg/service/imex/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/jsonschema"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
)

// testParent satisfies the registry's required-parent check; the Arc importer ignores
// it and parents under the root Arcs folder, so the ID only has to be non-zero.
var testParent = resource.ID{Type: resource.TypeProject, Key: "imex-parent"}

var _ = Describe("ImEx", func() {
	DescribeTable("Match",
		func(body map[string]any, expected bool) {
			Expect(svc.Match(body)).To(Equal(expected))
		},
		Entry("graph and mode", map[string]any{"graph": nil, "mode": nil}, true),
		Entry("graph and text", map[string]any{"graph": nil, "text": nil}, true),
		Entry("graph alone", map[string]any{"graph": nil}, false),
		Entry("mode alone", map[string]any{"mode": nil}, false),
		Entry("empty body", map[string]any{}, false),
	)

	It("Should not require its channel links", func() {
		Expect(svc.RequiresLinks()).To(BeFalse())
	})

	It("Should report that a tree keeps the text in a file of its own", func() {
		Expect(svc.Format("arc-module")).To(Equal(imex.Format{
			Type:       resource.TypeArc,
			Version:    versions.Latest,
			Definition: "arc.Arc.module",
			Absent:     []string{"folder", "reads", "writes", "units"},
			Added:      map[string]*jsonschema.Schema{"units": v3.FileUnitsSchema()},
			Links:      versions.Links,
			Text: imex.TextFile{
				Extension: ".arc",
				Path:      "source.text.raw",
				Union:     "source.mode",
				Variant:   "text",
			},
		}))
	})

	It("Should report that the file of an automation holds the task", func() {
		format := svc.Format("arc-automation")
		Expect(format.Definition).To(Equal("arc.Arc.automation"))
		Expect(format.Added).To(SatisfyAll(HaveKey("task"), HaveKey("units")))
	})

	It("Should report no schema for the file type of v0.62", func() {
		Expect(svc.Format("arc").Definition).To(BeEmpty())
	})

	Describe("Export", func() {
		It("Should export an Arc as a versioned envelope", func(ctx SpecContext) {
			a := newAutomation(
				arc.Base{
					Name:   "exported",
					Source: arc.Source{Variant: arc.TextSource{}},
				},
			)
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Create(ctx, &a)
			})).To(Succeed())
			env := MustSucceed(svc.Export(ctx, db, arc.ResourceID(a.Base().Key)))
			Expect(env.Version).To(Equal(versions.Latest))
			Expect(env.Type).To(Equal("arc-automation"))
			Expect(env.Name).To(Equal("exported"))

			wire := WireRoundTrip(env)
			decoded := MustSucceed(wire.Decode[arc.Base]())
			Expect(decoded.Name).To(Equal("exported"))
			Expect(decoded.Source.Mode()).To(Equal(arc.ModeText))
		})

		It("Should carry the source text rather than its operation log",
			func(ctx SpecContext) {
				a := newAutomation(arc.Base{
					Name: "sourced",
					Source: arc.Source{
						Variant: arc.TextSource{Text: text.Text{Raw: "x := 1"}},
					},
				})
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).Create(ctx, &a)
				})).To(Succeed())
				env := MustSucceed(svc.Export(ctx, db, arc.ResourceID(a.Base().Key)))
				var body map[string]any
				Expect(json.Unmarshal(MustSucceed(json.Marshal(env)), &body)).
					To(Succeed())
				Expect(body["source"]).To(Equal(map[string]any{
					"mode": "text",
					"text": map[string]any{"raw": "x := 1"},
				}))
				Expect(body).To(SatisfyAll(
					Not(HaveKey("program")),
					Not(HaveKey("status")),
				))
			},
		)

		It("Should carry the nodes, edges, and channel paths of a graph",
			func(ctx SpecContext) {
				folder := channeltestutil.UniqueChannelName()
				edge := graph.Edge{
					Key:    "e1",
					Source: ir.Handle{Node: "read", Param: ir.DefaultOutputParam},
					Target: ir.Handle{Node: "write", Param: ir.DefaultInputParam},
					Kind:   ir.EdgeKindContinuous,
				}
				a := newAutomation(arc.Base{
					Name: "drawn",
					Source: arc.Source{Variant: arc.GraphSource{Graph: graph.Graph{
						Nodes: graph.Nodes{{Key: "read"}, {Key: "write"}},
						Edges: graph.Edges{edge},
						Inputs: map[string]msgpack.EncodedJSON{
							"read": {
								"type":    "on",
								"channel": float64(createIn(ctx, folder, "pt").Key()),
							},
							"write": {
								"type":    "write",
								"channel": float64(createIn(ctx, folder, "out").Key()),
							},
						},
					}}},
				})
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).Create(ctx, &a)
				})).To(Succeed())
				env := MustSucceed(svc.Export(ctx, db, arc.ResourceID(a.Base().Key)))
				var body struct {
					Source struct {
						Graph graph.Graph `json:"graph"`
					} `json:"source"`
				}
				Expect(json.Unmarshal(MustSucceed(json.Marshal(
					env, channelSvc.LinkWriter(ctx, db, nil),
				)), &body)).To(Succeed())
				g := body.Source.Graph
				Expect(g.Nodes).To(HaveExactElements(
					HaveField("Key", "read"), HaveField("Key", "write"),
				))
				Expect(g.Edges).To(HaveExactElements(edge))
				Expect(g.Inputs["read"]).To(HaveKeyWithValue("channel", folder+".pt"))
				Expect(g.Inputs["write"]).To(HaveKeyWithValue("channel", folder+".out"))
			},
		)

		It("Should return not found for a missing key", func(ctx SpecContext) {
			id := resource.ID{Type: resource.TypeArc, Key: uuid.New().String()}
			Expect(svc.Export(ctx, db, id)).Error().To(MatchError(query.ErrNotFound))
		})

		It("Should error on an invalid UUID key", func(ctx SpecContext) {
			id := resource.ID{Type: resource.TypeArc, Key: "not-a-uuid"}
			Expect(
				svc.Export(ctx, db, id),
			).Error().
				To(MatchError(ContainSubstring("uuid")))
		})
	})

	Describe("Import", func() {
		importAndRetrieve := func(
			ctx SpecContext, path string, opts imex.ImportOptions,
		) arc.Arc {
			GinkgoHelper()
			var id resource.ID
			Expect(db.WithTx(ctx, func(tx gorp.Tx) (err error) {
				id, err = imexSvc.Import(ctx, tx, LoadEnvelope(path), opts)
				return err
			})).To(Succeed())
			Expect(id.Type).To(Equal(resource.TypeArc))
			key := MustSucceed(uuid.Parse(id.Key))
			DeferCleanup(func(ctx SpecContext) {
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).Delete(ctx, key)
				})).To(Succeed())
			})
			var res arc.Arc
			Expect(svc.NewRetrieve().
				Where(arc.MatchKeys(key)).
				Entry(&res).
				Exec(ctx, db)).To(Succeed())
			return res
		}

		inputsOf := func(a arc.Arc, node string) map[string]any {
			GinkgoHelper()
			Expect(graphOf(a.Base()).Inputs).To(HaveKey(node))
			return map[string]any(graphOf(a.Base()).Inputs[node])
		}

		It("Should import a current snake_case envelope", func(ctx SpecContext) {
			res := importAndRetrieve(
				ctx,
				"versions/testdata/import_v3.json",
				imex.ImportOptions{Parent: testParent},
			)
			Expect(res.Base().Name).To(Equal("Server Typed"))
			Expect(res.Type()).To(Equal(arc.TypeAutomation))
			Expect(res.Base().Source.Mode()).To(Equal(arc.ModeGraph))
			Expect(graphOf(res.Base()).Nodes).To(HaveLen(1))
			Expect(graphOf(res.Base()).Nodes[0].Key).To(Equal("n1"))
			Expect(graphOf(res.Base()).Edges).To(HaveLen(1))
			Expect(graphOf(res.Base()).Edges[0].Source).To(
				Equal(ir.Handle{Node: "n1", Param: "out"}),
			)
			Expect(inputsOf(res, "n1")).To(HaveKeyWithValue("type", "constant"))
		})

		It(
			"Should put the imported Arc in the root Arcs folder",
			func(ctx SpecContext) {
				res := importAndRetrieve(
					ctx,
					"versions/testdata/import_v3.json",
					imex.ImportOptions{Parent: testParent},
				)
				root := rootFolder(ctx, db)
				Expect(root.Name).To(Equal("Arcs"))
				Expect(res.Base().Folder).To(HaveValue(Equal(root.Key)))
			},
		)

		It(
			"Should import a Console typed export carrying camelCase keys",
			func(ctx SpecContext) {
				res := importAndRetrieve(
					ctx,
					"versions/testdata/import_typed_console.json",
					imex.ImportOptions{Parent: testParent},
				)
				Expect(res.Base().Name).To(Equal("Console Typed"))
				Expect(res.Base().Source.Mode()).To(Equal(arc.ModeGraph))
				Expect(graphOf(res.Base()).Nodes).To(HaveLen(2))
				Expect(graphOf(res.Base()).Nodes[0].Key).To(Equal("n9"))
				Expect(graphOf(res.Base()).Edges).To(HaveLen(1))
				Expect(graphOf(res.Base()).Edges[0].Source).To(
					Equal(ir.Handle{Node: "n9", Param: "out"}),
				)
				Expect(
					graphOf(res.Base()).Edges[0].Kind,
				).To(Equal(ir.EdgeKindContinuous))
				Expect(graphOf(res.Base()).Edges[0].Key).ToNot(BeEmpty())
				// Node config records fold into Inputs; their keys are opaque and keep
				// whatever casing the file carried.
				n9 := inputsOf(res, "n9")
				Expect(n9).To(HaveKeyWithValue("type", "constant"))
				Expect(n9).To(HaveKeyWithValue("keyOrName", "kept"))
				Expect(graphOf(res.Base()).Functions).To(HaveLen(1))
				fn := graphOf(res.Base()).Functions[0]
				Expect(fn.Key).To(Equal("f1"))
				Expect(fn.Inputs).To(HaveLen(1))
				Expect(fn.Inputs[0].Type.Kind).To(Equal(types.KindChan))
				Expect(
					fn.Inputs[0].Type.ChanDirection,
				).To(Equal(types.ChanDirectionRead))
				Expect(fn.Inputs[0].Type.Elem.Kind).To(Equal(types.KindF64))
			},
		)

		It(
			"Should import a v0 Console state, lifting flat edges and renaming set_status",
			func(ctx SpecContext) {
				res := importAndRetrieve(
					ctx, "versions/testdata/import_v0_state.json",
					imex.ImportOptions{Filename: "Legacy Arc.json", Parent: testParent},
				)
				Expect(res.Base().Name).To(Equal("Legacy Arc"))
				Expect(res.Base().Source.Mode()).To(Equal(arc.ModeGraph))
				Expect(graphOf(res.Base()).Nodes).To(HaveLen(2))
				Expect(graphOf(res.Base()).Edges).To(HaveLen(1))
				Expect(graphOf(res.Base()).Edges[0].Source).To(
					Equal(ir.Handle{Node: "n1", Param: "out"}),
				)
				Expect(graphOf(res.Base()).Edges[0].Target).To(
					Equal(ir.Handle{Node: "n2", Param: "in"}),
				)
				Expect(
					graphOf(res.Base()).Edges[0].Kind,
				).To(Equal(ir.EdgeKindContinuous))
				n1 := inputsOf(res, "n1")
				Expect(n1).To(HaveKeyWithValue("type", "status.set"))
				Expect(n1).To(HaveKeyWithValue("key_or_name", "st1"))
				Expect(n1).To(HaveKeyWithValue("variant", "warning"))
				Expect(n1).To(HaveKeyWithValue("message", "hi"))
				n2 := inputsOf(res, "n2")
				Expect(n2).To(HaveKeyWithValue("type", "constant"))
				Expect(n2).To(HaveKeyWithValue("value", 9.0))
			},
		)

		It(
			"Should import a v2 Console state without rewriting props",
			func(ctx SpecContext) {
				res := importAndRetrieve(
					ctx, "versions/testdata/import_v2_state.json",
					imex.ImportOptions{Filename: "V2 Arc.json", Parent: testParent},
				)
				Expect(res.Base().Source.Mode()).To(Equal(arc.ModeGraph))
				Expect(graphOf(res.Base()).Edges[0].Source).To(
					Equal(ir.Handle{Node: "n1", Param: "out"}),
				)
				n1 := inputsOf(res, "n1")
				Expect(n1).To(HaveKeyWithValue("type", "status.set"))
				Expect(n1).To(HaveKeyWithValue("key_or_name", "st2"))
			},
		)

		It(
			"Should reject an envelope newer than the supported version",
			func(ctx SpecContext) {
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					_, err := imexSvc.Import(
						ctx,
						tx,
						LoadEnvelope("versions/testdata/import_bad_version.json"),
						imex.ImportOptions{Parent: testParent},
					)
					return err
				})).To(SatisfyAll(
					MatchError(
						ContainSubstring(`this Core supports "arc" up to version`),
					),
					MatchError(ContainSubstring("the file has version 99")),
				))
			},
		)

		It(
			"Should generate a fresh key, discarding the key on the wire",
			func(ctx SpecContext) {
				var id resource.ID
				Expect(db.WithTx(ctx, func(tx gorp.Tx) (err error) {
					id, err = imexSvc.Import(ctx, tx, LoadEnvelope(
						"versions/testdata/import_v3.json",
					),
						imex.ImportOptions{Parent: testParent})
					return err
				})).To(Succeed())
				Expect(id.Key).ToNot(Equal("11111111-2222-3333-4444-555555555555"))
				key := MustSucceed(uuid.Parse(id.Key))
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).Delete(ctx, key)
				})).To(Succeed())
			},
		)
	})

	Describe("ImportRetired", func() {
		// before is the version of an Arc file of v0.62, and after the one of v0.63.
		const (
			before = 4
			after  = 5
		)
		BeforeEach(func() {
			moves = func(
				context.Context, gorp.Tx, uint8, []gorp.Target,
			) (map[gorp.Target]gorp.Target, error) {
				return nil, nil
			}
			DeferCleanup(func() { moves, importRetired = nil, nil })
		})
		// importText imports a file of version that reads gone_time, and returns the
		// name and the text of the stored Arc.
		importText := func(ctx context.Context, version int) (name, raw string, _ error) {
			var env imex.Envelope
			if err := json.Unmarshal(fmt.Appendf(nil, `{
				"version": %d, "type": "arc-automation", "name": "pump",
				"source": {"mode": "text", "text": {"raw": "gone_time -> seen"}}
			}`, version), &env); err != nil {
				return "", "", err
			}
			var res arc.Arc
			err := db.WithTx(ctx, func(tx gorp.Tx) error {
				id, err := imexSvc.Import(
					ctx, tx, env, imex.ImportOptions{Parent: testParent},
				)
				if err != nil {
					return err
				}
				key := uuid.MustParse(id.Key)
				if err = svc.NewRetrieve().
					Where(arc.MatchKeys(key)).
					Entry(&res).
					Exec(ctx, tx); err != nil {
					return err
				}
				return svc.NewWriter(tx).Delete(ctx, key)
			})
			if err != nil {
				return "", "", err
			}
			src, ok := res.Base().Source.Variant.(arc.TextSource)
			if !ok {
				return "", "", errors.New("the Arc has no text")
			}
			return res.Base().Name, src.Text.Materialize().Raw, nil
		}

		It("Should store the Arc that Convert returns for a file of v0.62", func(
			ctx SpecContext,
		) {
			var got string
			importRetired = func(a arc.Arc) (arc.RetiredIndexes, error) {
				got = a.Base().Name
				return arc.RetiredIndexes{
					Names: []channel.Channel{{Handle: "gone_time", RawKey: 1 << 19}},
					Convert: func(_ context.Context, a *arc.Arc) error {
						b := a.Base()
						b.Name = "converted"
						a.SetBase(b)
						return nil
					},
				}, nil
			}
			name, raw := MustSucceed2(importText(ctx, before))
			Expect(got).To(Equal("pump"))
			Expect(name).To(Equal("converted"))
			Expect(raw).To(Equal("gone_time -> seen"))
		})

		It("Should not get a file of this version", func(ctx SpecContext) {
			importRetired = func(arc.Arc) (arc.RetiredIndexes, error) {
				return arc.RetiredIndexes{}, errors.New("called")
			}
			name, _ := MustSucceed2(importText(ctx, after))
			Expect(name).To(Equal("pump"))
		})

		It("Should not get a file whose links do not move", func(ctx SpecContext) {
			moves = nil
			importRetired = func(arc.Arc) (arc.RetiredIndexes, error) {
				return arc.RetiredIndexes{}, errors.New("called")
			}
			name, _ := MustSucceed2(importText(ctx, before))
			Expect(name).To(Equal("pump"))
		})

		It("Should fail the import with its error or the one of Convert", func(
			ctx SpecContext,
		) {
			importRetired = func(arc.Arc) (arc.RetiredIndexes, error) {
				return arc.RetiredIndexes{}, errors.New("no entries")
			}
			Expect(importText(ctx, before)).Error().
				To(MatchError(ContainSubstring("no entries")))
			importRetired = func(arc.Arc) (arc.RetiredIndexes, error) {
				return arc.RetiredIndexes{
					Convert: func(context.Context, *arc.Arc) error {
						return errors.New("no conversion")
					},
				}, nil
			}
			Expect(importText(ctx, before)).Error().
				To(MatchError(ContainSubstring("no conversion")))
		})
	})

	Describe("Round trip", func() {
		It(
			"Should preserve Arc content through export then import",
			func(ctx SpecContext) {
				original := newModule(arc.Base{
					Name:   "round_trip",
					Handle: "given",
					Source: arc.Source{
						Variant: arc.TextSource{Text: text.Text{Raw: "b = 2"}},
					},
				})
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).Create(ctx, &original)
				})).To(Succeed())
				env := MustSucceed(
					svc.Export(ctx, db, arc.ResourceID(original.Base().Key)),
				)
				Expect(env.Type).To(Equal("arc-module"))
				// The import lands beside the original, where the name is taken.
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).Delete(ctx, original.Base().Key)
				})).To(Succeed())
				var id resource.ID
				Expect(db.WithTx(ctx, func(tx gorp.Tx) (err error) {
					id, err = imexSvc.Import(
						ctx,
						tx,
						WireRoundTrip(env),
						imex.ImportOptions{Parent: testParent},
					)
					return err
				})).To(Succeed())
				key := MustSucceed(uuid.Parse(id.Key))
				Expect(key).ToNot(Equal(original.Base().Key))
				var res arc.Arc
				Expect(svc.NewRetrieve().
					Where(arc.MatchKeys(key)).
					Entry(&res).
					Exec(ctx, db)).To(Succeed())
				Expect(res.Base().Name).To(Equal("round_trip"))
				Expect(res.Base().Handle).To(Equal("round_trip"))
				Expect(res.Type()).To(Equal(arc.TypeModule))
				Expect(res.Base().Source.Mode()).To(Equal(arc.ModeText))
				Expect(textOf(res.Base()).Materialize().Raw).To(Equal("b = 2"))
			},
		)
	})
})
