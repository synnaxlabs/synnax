// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package arc_test

import (
	"encoding/json/v2"
	"fmt"
	"math/rand/v2"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/arc/graph"
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/arc/folder"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/spatial"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Files of a tree", func() {
	var (
		tx   gorp.Tx
		proj project.Project
	)
	BeforeEach(func(ctx SpecContext) {
		tx = DeferClose(db.OpenTx())
		proj = project.Project{Name: "Stand 3"}
		Expect(projectSvc.NewWriter(tx).Create(ctx, &proj)).To(Succeed())
	})
	// file returns the file of a text Arc, with the fields more after its source.
	file := func(typ, raw, more string) string {
		GinkgoHelper()
		return fmt.Sprintf(
			`{"version":5,"type":"%s","name":"interlock",`+
				`"source":{"mode":"text","text":{"raw":%s}}%s}`,
			typ, MustSucceed(json.Marshal(raw)), more,
		)
	}
	graphFile := func(g graph.Graph) string {
		GinkgoHelper()
		return `{"version":5,"type":"arc-automation","name":"interlock",` +
			`"source":{"mode":"graph","graph":` +
			string(MustSucceed(json.Marshal(g))) + `}}`
	}
	write := func(
		ctx SpecContext, content string, opts imex.ImportOptions,
	) (resource.ID, error) {
		var env imex.Envelope
		if err := json.Unmarshal([]byte(content), &env); err != nil {
			return resource.ID{}, err
		}
		opts.Tree = true
		return imexSvc.Import(ctx, tx, env, opts)
	}
	inProject := func() imex.ImportOptions {
		return imex.ImportOptions{Parent: proj.ResourceID()}
	}
	update := func(id resource.ID) imex.ImportOptions {
		opts := inProject()
		opts.Record = &id
		return opts
	}
	retrieve := func(ctx SpecContext, id resource.ID) arc.Base {
		GinkgoHelper()
		var a arc.Arc
		Expect(svc.NewRetrieve().
			Where(arc.MatchKeys(MustSucceed(resource.ParseUUIDKey(id)))).
			Entry(&a).
			Exec(ctx, tx)).To(Succeed())
		return a.Base()
	}
	exported := func(ctx SpecContext, id resource.ID) string {
		GinkgoHelper()
		env := MustSucceed(svc.Export(ctx, tx, id))
		return string(MustSucceed(json.Marshal(env)))
	}
	tasks := func(ctx SpecContext, id resource.ID) []task.Task {
		GinkgoHelper()
		var all []task.Task
		Expect(taskSvc.NewRetrieve().
			Where(arcTaskSvc.MatchArcs(MustSucceed(resource.ParseUUIDKey(id)))).
			Entries(&all).
			Exec(ctx, tx)).To(Succeed())
		return all
	}

	Describe("A new Arc", func() {
		It("Should go in the project and the directory of its folder", func(
			ctx SpecContext,
		) {
			root := rootFolder(ctx, tx)
			feed := folder.Folder{Name: "feed", Project: &proj.Key}
			Expect(svc.NewWriter(tx).CreateFolder(ctx, &feed, root.Key)).
				To(Succeed())
			opts := inProject()
			opts.Folder = feed.ResourceID()
			b := retrieve(ctx, MustSucceed(write(
				ctx, file("arc-automation", "x := 1", ""), opts,
			)))
			Expect(b.Folder).To(HaveValue(Equal(feed.Key)))
			Expect(b.Project).To(HaveValue(Equal(proj.Key)))
			b = retrieve(ctx, MustSucceed(write(
				ctx, file("arc-automation", "x := 1", ""), inProject(),
			)))
			Expect(b.Folder).To(HaveValue(Equal(root.Key)))
			Expect(b.Project).To(HaveValue(Equal(proj.Key)))
		})

		It("Should be global with no project", func(ctx SpecContext) {
			b := retrieve(ctx, MustSucceed(write(
				ctx, file("arc-automation", "x := 1", ""), imex.ImportOptions{},
			)))
			Expect(b.Project).To(BeNil())
		})

		It("Should refuse a folder that is not an Arc folder", func(
			ctx SpecContext,
		) {
			opts := inProject()
			opts.Folder = proj.ResourceID()
			Expect(write(ctx, file("arc-automation", "x := 1", ""), opts)).Error().
				To(MatchError(ContainSubstring("folder: must be an Arc folder")))
		})

		// An import of an older file moves a space before a paren, and a line
		// below the variables.
		It("Should hold the text as the file does", func(ctx SpecContext) {
			raw := "x := 1\r\n\r\nx => y\nz := abs (2) // in °C\n"
			id := MustSucceed(write(
				ctx, file("arc-automation", raw, ""), inProject(),
			))
			Expect(textOf(retrieve(ctx, id)).Materialize().Raw).To(Equal(raw))
			Expect(MustSucceed(write(
				ctx, file("arc-automation", raw+"// End\n", ""), update(id),
			))).To(Equal(id))
			Expect(textOf(retrieve(ctx, id)).Materialize().Raw).
				To(Equal(raw + "// End\n"))
		})
	})

	Describe("An update", func() {
		It("Should change only the lines of the text that differ", func(
			ctx SpecContext,
		) {
			before := "a := 1\nb := 2\nc := 3\n"
			after := "a := 1\nb := 20\nc := 3\nd := 4\n"
			id := MustSucceed(write(
				ctx, file("arc-automation", before, ""), inProject(),
			))
			old := textOf(retrieve(ctx, id)).Doc
			Expect(MustSucceed(write(
				ctx, file("arc-automation", after, ""), update(id),
			))).To(Equal(id))
			next := textOf(retrieve(ctx, id))
			Expect(next.Materialize().Raw).To(Equal(after))
			Expect(next.Doc.Inserts[:len(old.Inserts)]).To(Equal(old.Inserts))
			Expect(next.Doc.Deletes).To(HaveLen(len("b := 2\n")))
			Expect(next.Doc.Inserts).
				To(HaveLen(len(old.Inserts) + len("b := 20\n") + len("d := 4\n")))
		})

		It("Should write nothing when nothing differs", func(ctx SpecContext) {
			content := file("arc-automation", "a := 1\n", "")
			id := MustSucceed(write(ctx, content, inProject()))
			stored := retrieve(ctx, id)
			Expect(write(ctx, content, update(id))).To(Equal(id))
			Expect(retrieve(ctx, id)).To(Equal(stored))
		})

		Context("with units", func() {
			const (
				ignored = channel.UnitKey(telem.UnknownUnit)
				raw     = "tree_a -> tree_b\n"
			)
			// a went from psi to bar, and b, a channel of the project, has psi.
			var a, b channel.Key
			BeforeEach(func(ctx SpecContext) {
				chs := []channel.Channel{
					{
						Name:  "tree_a",
						Unit:  1,
						Units: map[channel.UnitKey]string{0: "psi", 1: "bar"},
					},
					{
						Name:    "tree_b",
						Project: &proj.Key,
						Units:   map[channel.UnitKey]string{0: "psi"},
					},
				}
				for i := range chs {
					chs[i].Virtual, chs[i].DataType = true, telem.Float64T
					Expect(channelSvc.NewWriter(tx).Create(ctx, &chs[i])).To(Succeed())
				}
				a, b = chs[0].Key(), chs[1].Key()
			})
			// content returns a file that reads a in the unit with the text unit.
			content := func(unit string) string {
				GinkgoHelper()
				return file("arc-automation", raw, fmt.Sprintf(
					`,"units":[{"channel":%d,"unit":%q},{"channel":%d,"unit":"psi"}]`,
					a, unit, b,
				))
			}

			DescribeTable("Should take the unit that the file names",
				func(ctx SpecContext, unit string, expected ...channel.UnitKey) {
					units := lo.Map(
						expected,
						func(key channel.UnitKey, _ int) channel.UnitUse {
							return channel.UnitUse{Channel: a, Unit: key}
						},
					)
					id := MustSucceed(write(ctx, content(unit), inProject()))
					Expect(retrieve(ctx, id).Units).To(ConsistOf(units))
					By("Changing an Arc that has other units")
					purge := func(unit string) string {
						return strings.Replace(content(unit), "interlock", "purge", 1)
					}
					id = MustSucceed(write(ctx, purge("kPa"), inProject()))
					Expect(write(ctx, purge(unit), update(id))).To(Equal(id))
					Expect(retrieve(ctx, id).Units).To(ConsistOf(units))
				},
				Entry("when the channel has it now", "bar"),
				Entry("when the channel had it", "psi", channel.UnitKey(0)),
				Entry("when the Arc is older than the unit", "", ignored),
			)

			It("Should read a channel in the unit of now when the file names none",
				func(ctx SpecContext) {
					id := MustSucceed(write(
						ctx, file("arc-automation", raw, ""), inProject(),
					))
					Expect(retrieve(ctx, id).Units).To(BeEmpty())
				})

			It("Should ignore the unit of each new channel of an older file", func(
				ctx SpecContext,
			) {
				old := strings.Replace(
					file("arc-automation", raw, ""), `"version":5`, `"version":4`, 1,
				)
				Expect(retrieve(ctx, MustSucceed(write(ctx, old, inProject()))).Units).
					To(ConsistOf(
						channel.UnitUse{Channel: a, Unit: ignored},
						channel.UnitUse{Channel: b, Unit: ignored},
					))
				By("Changing an Arc that reads one of them in the unit of now")
				purge := func(content string) string {
					return strings.Replace(content, "interlock", "purge", 1)
				}
				id := MustSucceed(write(ctx, purge(
					file("arc-automation", "tree_a -> tree_a\n", ""),
				), inProject()))
				Expect(write(ctx, purge(old), update(id))).To(Equal(id))
				Expect(retrieve(ctx, id).Units).
					To(ConsistOf(channel.UnitUse{Channel: b, Unit: ignored}))
			})

			It("Should compare in the unit that the Arc reads the channel in", func(
				ctx SpecContext,
			) {
				high := channel.Channel{
					Name: "tree_high", Virtual: true, DataType: telem.BooleanT,
				}
				Expect(channelSvc.NewWriter(tx).Create(ctx, &high)).To(Succeed())
				old := strings.Replace(
					file("arc-automation", "tree_a -> gt(b=5) -> tree_high\n", ""),
					`"version":5`, `"version":4`, 1,
				)
				id := MustSucceed(write(ctx, old, inProject()))
				Expect(textOf(retrieve(ctx, id)).Materialize().Raw).
					To(ContainSubstring("func gt_f64(b f64) {a f64} bool"))
				By("Changing an Arc that reads the channel in the unit of now")
				purge := func(content string) string {
					return strings.Replace(content, "interlock", "purge", 1)
				}
				id = MustSucceed(write(ctx, purge(
					file("arc-automation", "tree_a -> tree_a\n", ""),
				), inProject()))
				Expect(write(ctx, purge(old), update(id))).To(Equal(id))
				Expect(textOf(retrieve(ctx, id)).Materialize().Raw).
					To(ContainSubstring("func gt_f64(b f64 bar) {a f64 bar} bool"))
			})

			It("Should keep the units of the Arc when the file has no list", func(
				ctx SpecContext,
			) {
				entry := arc.Arc{Variant: arc.AutomationArc{Base: arc.Base{
					Name:    "interlock",
					Project: &proj.Key,
					Source: arc.Source{Variant: arc.TextSource{
						Text: text.Text{Raw: raw},
					}},
					Units: []channel.UnitUse{{Channel: a, Unit: ignored}},
				}}}
				Expect(svc.NewWriter(tx).Create(ctx, &entry)).To(Succeed())
				id := entry.ResourceID()
				Expect(write(
					ctx, file("arc-automation", raw+"// End\n", ""), update(id),
				)).To(Equal(id))
				Expect(retrieve(ctx, id).Units).To(Equal(entry.Base().Units))
			})

			It("Should keep the units of an Arc that no compile read", func(
				ctx SpecContext,
			) {
				id := MustSucceed(write(ctx, content("bar"), inProject()))
				Expect(write(
					ctx, file("arc-automation", raw+"// End\n", ""), update(id),
				)).To(Equal(id))
				Expect(retrieve(ctx, id).Units).To(BeEmpty())
			})
		})

		It("Should give the Arc the name of the file", func(ctx SpecContext) {
			content := file("arc-automation", "a := 1\n", "")
			id := MustSucceed(write(ctx, content, inProject()))
			Expect(write(
				ctx, strings.Replace(content, "interlock", "purge", 1), update(id),
			)).To(Equal(id))
			Expect(retrieve(ctx, id).Name).To(Equal("purge"))
		})

		It("Should move the Arc to the directory of its folder", func(
			ctx SpecContext,
		) {
			root := rootFolder(ctx, tx)
			feed := folder.Folder{Name: "feed", Project: &proj.Key}
			Expect(svc.NewWriter(tx).CreateFolder(ctx, &feed, root.Key)).
				To(Succeed())
			content := file("arc-automation", "a := 1\n", "")
			id := MustSucceed(write(ctx, content, inProject()))
			opts := update(id)
			opts.Folder = feed.ResourceID()
			Expect(write(ctx, content, opts)).To(Equal(id))
			b := retrieve(ctx, id)
			Expect(b.Folder).To(HaveValue(Equal(feed.Key)))
			Expect(textOf(b).Materialize().Raw).To(Equal("a := 1\n"))
			Expect(write(ctx, content, update(id))).To(Equal(id))
			Expect(retrieve(ctx, id).Folder).To(HaveValue(Equal(root.Key)))
		})

		It("Should refuse a folder that is not an Arc folder", func(
			ctx SpecContext,
		) {
			content := file("arc-automation", "a := 1\n", "")
			opts := update(MustSucceed(write(ctx, content, inProject())))
			opts.Folder = proj.ResourceID()
			Expect(write(ctx, content, opts)).Error().
				To(MatchError(ContainSubstring("folder: must be an Arc folder")))
		})

		It("Should take a file from before trees, and keep the task", func(
			ctx SpecContext,
		) {
			opts := inProject()
			opts.Rack = testRack.ResourceID()
			id := MustSucceed(write(ctx, file(
				"arc-automation", "x := 1\n", `,"task":{"auto_start":true}`,
			), opts))
			for _, typ := range []string{"arc", "arc-automation"} {
				Expect(write(ctx, strings.Replace(
					file(typ, "x := 2\nabs (y) -> x\n", ""),
					`"version":5`, `"version":4`, 1,
				), update(id))).To(Equal(id))
				// The text is in the form of the language of today.
				Expect(textOf(retrieve(ctx, id)).Materialize().Raw).
					To(Equal("x := 2\nabs(y) -> x\n"))
				Expect(exported(ctx, id)).To(ContainSubstring(`"auto_start":true`))
			}
		})

		It("Should give a new Arc of an old file the paths of its channels", func(
			ctx SpecContext,
		) {
			g := group.Group{Name: "feed", Scope: resource.TypeChannel}
			Expect(groupSvc.NewWriter(tx).Create(ctx, &g)).To(Succeed())
			ch := channel.Channel{
				Name:     channeltestutil.UniqueChannelName(),
				DataType: telem.Float32T,
				Virtual:  true,
				Group:    &g.Key,
			}
			Expect(channelSvc.NewWriter(tx).Create(ctx, &ch)).To(Succeed())
			reading := func(name string) string {
				return "func f() f32 { return " + name + " }"
			}
			b := retrieve(ctx, MustSucceed(write(ctx, strings.Replace(
				file("arc-automation", reading(ch.Name), ""),
				`"version":5`, `"version":4`, 1,
			), inProject())))
			Expect(b.Project).To(HaveValue(Equal(proj.Key)))
			Expect(textOf(b).Materialize().Raw).
				To(Equal(reading("feed." + ch.Name)))
		})

		It("Should read the modules of its project in the casts of an old file", func(
			ctx SpecContext,
		) {
			old := func(typ, name, raw string) string {
				return strings.NewReplacer(
					`"version":5`, `"version":4`, "interlock", name,
				).Replace(file(typ, raw, ""))
			}
			MustSucceed(write(ctx, old(
				"arc-module", "lib", "export func rate() i64 hz { return 10hz }",
			), inProject()))
			const importer = "import lib\nfunc f() i64 { return i64(i64 ms(%s)) }"
			b := retrieve(ctx, MustSucceed(write(ctx, old(
				"arc-automation", "reader", fmt.Sprintf(importer, "lib.rate()"),
			), inProject())))
			Expect(textOf(b).Materialize().Raw).
				To(Equal(fmt.Sprintf(importer, "i64(lib.rate())")))
		})

		It("Should refuse another mode", func(ctx SpecContext) {
			id := MustSucceed(write(
				ctx, file("arc-automation", "a := 1\n", ""), inProject(),
			))
			Expect(write(ctx, graphFile(graph.Graph{}), update(id))).Error().
				To(MatchError(ContainSubstring("is a text Arc")))
			opts := inProject()
			drawn := MustSucceed(write(ctx, strings.Replace(
				graphFile(graph.Graph{}), "interlock", "interlock_graph", 1,
			), opts))
			Expect(write(
				ctx, file("arc-automation", "a := 1\n", ""), update(drawn),
			)).Error().To(MatchError(ContainSubstring("is a graph Arc")))
		})

		It("Should return not found for an Arc that does not exist", func(
			ctx SpecContext,
		) {
			id := resource.ID{
				Type: resource.TypeArc, Key: "0a7f5a3c-7e0a-4c53-9a0c-5b6f8a1d2e3f",
			}
			Expect(write(
				ctx, file("arc-automation", "a := 1\n", ""), update(id),
			)).Error().To(MatchError(query.ErrNotFound))
		})
	})

	Describe("An update of a graph", func() {
		node := func(key string, x float64) graph.Node {
			return graph.Node{Key: key, Position: spatial.XY{X: x}}
		}
		edge := func(key, from, to string) graph.Edge {
			return graph.Edge{
				Key:    key,
				Source: ir.Handle{Node: from, Param: ir.DefaultOutputParam},
				Target: ir.Handle{Node: to, Param: ir.DefaultInputParam},
				Kind:   ir.EdgeKindContinuous,
			}
		}
		constant := func(value any) msgpack.EncodedJSON {
			return msgpack.EncodedJSON{"type": "constant", "value": value}
		}
		start := graph.Graph{
			Nodes: graph.Nodes{node("a", 1), node("b", 2), node("c", 3)},
			Edges: graph.Edges{edge("ab", "a", "b"), edge("bc", "b", "c")},
			Inputs: map[string]msgpack.EncodedJSON{
				"a": constant(1.0), "b": constant(2.0),
			},
		}
		expectUpdate := func(ctx SpecContext, from, to graph.Graph) {
			GinkgoHelper()
			id := MustSucceed(write(ctx, graphFile(from), inProject()))
			Expect(write(ctx, graphFile(to), update(id))).To(Equal(id))
			// A new Arc from the file is the reference.
			w := svc.NewWriter(tx)
			got, key := exported(ctx, id), MustSucceed(resource.ParseUUIDKey(id))
			Expect(w.Delete(ctx, key)).To(Succeed())
			fresh := MustSucceed(write(ctx, graphFile(to), inProject()))
			Expect(got).To(Equal(exported(ctx, fresh)))
		}

		DescribeTable("Should give the graph of the file", func(
			ctx SpecContext, to graph.Graph,
		) {
			expectUpdate(ctx, start, to)
		},
			Entry("with a moved node", graph.Graph{
				Nodes: graph.Nodes{node("a", 1), node("b", 9), node("c", 3)},
				Edges: start.Edges, Inputs: start.Inputs,
			}),
			Entry("with a new node in the middle", graph.Graph{
				Nodes: graph.Nodes{
					node("a", 1), node("d", 4), node("b", 2), node("c", 3),
				},
				Edges: start.Edges, Inputs: start.Inputs,
			}),
			Entry("with its nodes and edges in another order", graph.Graph{
				Nodes:  graph.Nodes{node("c", 3), node("a", 1), node("b", 2)},
				Edges:  graph.Edges{start.Edges[1], start.Edges[0]},
				Inputs: start.Inputs,
			}),
			Entry("with a removed node", graph.Graph{
				Nodes:  graph.Nodes{node("a", 1), node("c", 3)},
				Edges:  graph.Edges{edge("ac", "a", "c")},
				Inputs: map[string]msgpack.EncodedJSON{"a": constant(1.0)},
			}),
			Entry("with an edge that ends elsewhere", graph.Graph{
				Nodes:  start.Nodes,
				Edges:  graph.Edges{edge("ab", "a", "c"), start.Edges[1]},
				Inputs: start.Inputs,
			}),
			Entry("with inputs that lose a field, and new ones", graph.Graph{
				Nodes: start.Nodes,
				Edges: start.Edges,
				Inputs: map[string]msgpack.EncodedJSON{
					"b": {"type": "constant"}, "c": constant(3.0),
				},
			}),
			Entry("with nothing", graph.Graph{}),
		)

		It("Should give the graph of the file for each change of a graph", func(
			ctx SpecContext,
		) {
			rng := rand.New(rand.NewPCG(1, 2))
			random := func() graph.Graph {
				keys := []string{"a", "b", "c", "d", "e"}
				rng.Shuffle(len(keys), func(i, j int) {
					keys[i], keys[j] = keys[j], keys[i]
				})
				keys = keys[:rng.IntN(len(keys)+1)]
				g := graph.Graph{Inputs: make(map[string]msgpack.EncodedJSON)}
				for _, k := range keys {
					g.Nodes = append(g.Nodes, node(k, float64(rng.IntN(2))))
					if rng.IntN(3) > 0 {
						g.Inputs[k] = constant(float64(rng.IntN(2)))
					}
				}
				for _, from := range keys {
					for _, to := range keys {
						if from != to && rng.IntN(4) == 0 {
							g.Edges = append(g.Edges, edge(from+to, from, to))
						}
					}
				}
				return g
			}
			for range 50 {
				from, to := random(), random()
				id := MustSucceed(write(ctx, graphFile(from), inProject()))
				Expect(write(ctx, graphFile(to), update(id))).To(Equal(id))
				g := graphOf(retrieve(ctx, id))
				Expect(g.Nodes).To(HaveExactElements(lo.ToAnySlice(to.Nodes)...))
				Expect(g.Edges).To(HaveExactElements(lo.ToAnySlice(to.Edges)...))
				Expect(g.Inputs).To(HaveLen(len(to.Inputs)))
				for key, inputs := range to.Inputs {
					Expect(g.Inputs).To(HaveKeyWithValue(key, Equal(inputs)))
				}
				Expect(svc.NewWriter(tx).Delete(
					ctx, MustSucceed(resource.ParseUUIDKey(id)),
				)).To(Succeed())
			}
		})

		// An export writes no channel for these inputs, and a read moves the paren.
		It("Should write nothing when the file holds what the export wrote", func(
			ctx SpecContext,
		) {
			a := arc.Arc{Variant: arc.AutomationArc{Base: arc.Base{
				Name:    "interlock",
				Project: &proj.Key,
				Source: arc.Source{Variant: arc.GraphSource{Graph: graph.Graph{
					Nodes: graph.Nodes{node("a", 1), node("b", 2)},
					Inputs: map[string]msgpack.EncodedJSON{
						"a": {"type": "on", "channel": nil},
						"b": {"type": "on", "channel": "pressure"},
					},
					Functions: ir.Functions{{
						Key: "size", Body: ir.Body{Raw: "{ x := abs (2) }"},
					}},
				}}},
			}}}
			Expect(svc.NewWriter(tx).Create(ctx, &a)).To(Succeed())
			id := a.ResourceID()
			stored := retrieve(ctx, id)
			Expect(graphOf(stored).Functions[0].Body.Raw).To(Equal("{ x := abs (2) }"))
			Expect(write(ctx, exported(ctx, id), update(id))).To(Equal(id))
			Expect(retrieve(ctx, id)).To(Equal(stored))
		})

		It("Should refuse other functions", func(ctx SpecContext) {
			id := MustSucceed(write(ctx, graphFile(start), inProject()))
			to := start
			to.Functions = ir.Functions{{Key: "scale"}}
			Expect(write(ctx, graphFile(to), update(id))).Error().
				To(MatchError(ContainSubstring("source.graph.functions: a file")))
		})
	})

	Describe("Lift", func() {
		DescribeTable("Should give the file as an export writes it", func(
			ctx SpecContext, more string,
		) {
			content := file("arc-automation", "// The tank  \nx := 1\n", more)
			var env imex.Envelope
			Expect(json.Unmarshal([]byte(content), &env)).To(Succeed())
			lifted := MustSucceed(svc.Lift(ctx, env))
			Expect(string(MustSucceed(json.Marshal(lifted)))).To(Equal(content))
		},
			Entry("without a task", ""),
			Entry(
				"with a task", `,"task":{"auto_start":true,"performance":"low"}`,
			),
		)

		It("Should refuse settings of a task on a module", func(ctx SpecContext) {
			var env imex.Envelope
			Expect(json.Unmarshal(
				[]byte(
					file("arc-module", "x := 1", `,"task":{"auto_start":true}`),
				),
				&env,
			)).To(Succeed())
			Expect(svc.Lift(ctx, env)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("task: ")),
			))
		})
	})

	Describe("The task of the Arc", func() {
		const settings = `,"task":{"auto_start":true,"performance":"high"}`
		onRack := func(opts imex.ImportOptions) imex.ImportOptions {
			opts.Rack = testRack.ResourceID()
			return opts
		}
		content := func(more string) string {
			return file("arc-automation", "x := 1\n", more)
		}

		It("Should come and go with the settings of the file", func(ctx SpecContext) {
			id := MustSucceed(write(ctx, content(settings), onRack(inProject())))
			made := tasks(ctx, id)
			Expect(made).To(HaveLen(1))
			Expect(made[0].Rack).To(HaveValue(Equal(testRack.Key)))
			Expect(made[0].Project).To(HaveValue(Equal(proj.Key)))
			Expect(exported(ctx, id)).To(HaveSuffix(settings + "}"))

			By("Keeping a task whose settings do not differ")
			Expect(write(ctx, content(settings), update(id))).To(Equal(id))
			Expect(tasks(ctx, id)).To(Equal(made))

			By("Changing the settings, with the default of the one left out")
			Expect(write(
				ctx, content(`,"task":{"auto_start":false}`), update(id),
			)).To(Equal(id))
			Expect(tasks(ctx, id)).To(HaveExactElements(HaveField("Key", made[0].Key)))
			Expect(exported(ctx, id)).To(HaveSuffix(
				`,"task":{"auto_start":false,"performance":"auto"}}`,
			))

			By("Deleting the task when the file has no settings")
			Expect(write(ctx, content(""), update(id))).To(Equal(id))
			Expect(tasks(ctx, id)).To(BeEmpty())
			Expect(exported(ctx, id)).ToNot(ContainSubstring(`"task"`))
		})

		DescribeTable("Should refuse", func(
			ctx SpecContext, content, message string,
		) {
			Expect(write(ctx, content, inProject())).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(message)),
			))
		},
			Entry("settings with no rack for the task",
				file("arc-automation", "x := 1", settings), "task: needs a rack"),
			Entry("the settings of a module",
				file("arc-module", "x := 1", settings), "task: a module has no task"),
			Entry("an unknown performance",
				file("arc-automation", "x := 1", `,"task":{"performance":"warp"}`),
				`task.performance: unknown performance "warp"`),
		)
	})

	It("Should make a global Arc with no task from a file outside a tree", func(
		ctx SpecContext,
	) {
		var env imex.Envelope
		Expect(json.Unmarshal([]byte(file(
			"arc-automation", "x := 1", `,"task":{"auto_start":true}`,
		)), &env)).To(Succeed())
		opts := inProject()
		opts.Rack = testRack.ResourceID()
		id := MustSucceed(imexSvc.Import(ctx, tx, env, opts))
		Expect(retrieve(ctx, id).Project).To(BeNil())
		Expect(tasks(ctx, id)).To(BeEmpty())
	})
})
