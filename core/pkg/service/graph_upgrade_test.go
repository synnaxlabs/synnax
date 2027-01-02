// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package service_test

import (
	"context"
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/arc/graph"
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	svcarc "github.com/synnaxlabs/synnax/pkg/service/arc"
	arcfolder "github.com/synnaxlabs/synnax/pkg/service/arc/folder"
	arctask "github.com/synnaxlabs/synnax/pkg/service/arc/task"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channelv1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	rackversions "github.com/synnaxlabs/synnax/pkg/service/rack/versions"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	taskversions "github.com/synnaxlabs/synnax/pkg/service/task/versions"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/spatial"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	xtypes "github.com/synnaxlabs/x/types"
)

// storeGraphArc stores, as a v0.62 Core left it, an Arc that holds g, with a task of
// each name that starts on its own and runs it. It returns the keys of the Arc and the
// tasks.
func storeGraphArc(
	ctx context.Context,
	n testutil.Node,
	g graph.Graph,
	tasks ...string,
) (svcarc.Key, []task.Key) {
	GinkgoHelper()
	storeArcs(ctx, n, nil, nil)
	isRoot := func(_ gorp.Context, d *arcfolder.Folder) (bool, error) {
		return d.Parent == nil, nil
	}
	var root arcfolder.Folder
	Expect(gorp.BindValue(gorp.NewRetrieve[arcfolder.Key, *arcfolder.Folder]().
		Where(gorp.Match(isRoot)), &root).
		Exec(ctx, n.DB)).To(Succeed())
	a := svcarc.Arc{Variant: svcarc.AutomationArc{Base: svcarc.Base{
		Key:    uuid.New(),
		Name:   "Pressure",
		Folder: &root.Key,
		Source: svcarc.Source{Variant: svcarc.GraphSource{Graph: g}},
	}}}
	Expect(gorp.WrapWriter[svcarc.Key, *svcarc.Arc](n.DB).Set(ctx, &a)).To(Succeed())
	Expect(MustSucceed(arctask.OpenService(ctx, arctask.ServiceConfig{DB: n.DB})).
		Close()).To(Succeed())
	chain := taskversions.NewMigrations(taskversions.MigrationsConfig{})
	markTaskChain(ctx, n.DB, chain[len(chain)-1].Key())
	keys := make([]task.Key, len(tasks))
	for i, name := range tasks {
		cfg := arctask.Config{
			ArcKey:      a.Base().Key,
			Performance: arctask.PerformanceAuto,
		}
		cfg.Key, cfg.AutoStart = uuid.New(), true
		Expect(gorp.WrapWriter[uuid.UUID, *arctask.Config](n.DB).Set(ctx, &cfg)).
			To(Succeed())
		Expect(gorp.WrapWriter[task.Key, *task.Task](n.DB).Set(ctx, &task.Task{
			Key:  cfg.Key,
			Name: name,
			Type: arctask.Type,
		})).To(Succeed())
		keys[i] = cfg.Key
	}
	return a.Base().Key, keys
}

// autoStarts reports whether the Arc task with key starts on its own.
func autoStarts(ctx context.Context, n testutil.Node, key task.Key) bool {
	GinkgoHelper()
	var cfg arctask.Config
	Expect(gorp.BindValue(gorp.NewRetrieve[uuid.UUID, *arctask.Config]().
		Where(gorp.MatchKeys[uuid.UUID, *arctask.Config](key)), &cfg).
		Exec(ctx, n.DB)).To(Succeed())
	return cfg.AutoStart
}

// comparison returns a graph that sets a status when a >= b. No text compares each
// sample of two channels.
func comparison(a, b channelv1.Channel) graph.Graph {
	edge := func(from, to, param string) graph.Edge {
		return graph.Edge{
			Key:    from,
			Source: ir.Handle{Node: from, Param: ir.DefaultOutputParam},
			Target: ir.Handle{Node: to, Param: param},
			Kind:   ir.EdgeKindContinuous,
		}
	}
	return graph.Graph{
		Nodes: graph.Nodes{
			{Key: "a", Position: spatial.XY{X: 10, Y: 20}},
			{Key: "b"},
			{Key: "ge"},
			{Key: "set"},
		},
		Edges: graph.Edges{
			edge("a", "ge", ir.LHSInputParam), edge("b", "ge", ir.RHSInputParam),
			edge("ge", "set", ir.DefaultInputParam),
		},
		Inputs: map[string]msgpack.EncodedJSON{
			"a":  {"type": "on", "channel": float64(a.Key())},
			"b":  {"type": "on", "channel": float64(b.Key())},
			"ge": {"type": "ge"},
			"set": {
				"type": "status.set", "key_or_name": "alarm", "variant": "error",
				"message": "Pressure high",
			},
		},
	}
}

// flow returns a graph that writes a to b.
func flow(a, b channelv1.Channel) graph.Graph {
	return graph.Graph{
		Nodes: graph.Nodes{{Key: "a"}, {Key: "b"}},
		Edges: graph.Edges{{
			Key:    "e",
			Source: ir.Handle{Node: "a", Param: ir.DefaultOutputParam},
			Target: ir.Handle{Node: "b", Param: ir.DefaultInputParam},
			Kind:   ir.EdgeKindContinuous,
		}},
		Inputs: map[string]msgpack.EncodedJSON{
			"a": {"type": "on", "channel": float64(a.Key())},
			"b": {"type": "write", "channel": float64(b.Key())},
		},
	}
}

var _ = Describe("Graph upgrade", func() {
	var n testutil.Node
	BeforeEach(func(ctx SpecContext) { n = testutil.NewNode(ctx) })
	arcIn := func(ctx context.Context, key svcarc.Key) svcarc.Base {
		GinkgoHelper()
		var a svcarc.Arc
		Expect(gorp.BindValue(gorp.NewRetrieve[svcarc.Key, *svcarc.Arc]().
			Where(gorp.MatchKeys[svcarc.Key, *svcarc.Arc](key)), &a).
			Exec(ctx, n.DB)).To(Succeed())
		return a.Base()
	}
	sourceIn := func(ctx context.Context, key svcarc.Key) any {
		GinkgoHelper()
		return arcIn(ctx, key).Source.Variant
	}
	// kept returns the statuses that tell about the Arc of storeGraphArc.
	kept := func(ctx context.Context, l *service.Layer) []status.Status[any] {
		GinkgoHelper()
		var all []status.Status[any]
		Expect(l.Status.NewRetrieve[any]().Entries(&all).Exec(ctx, n.DB)).To(Succeed())
		return lo.Filter(all, func(s status.Status[any], _ int) bool {
			return s.Name == "Pressure"
		})
	}

	It("Should write a graph Arc as text", func(ctx SpecContext) {
		storeV062(ctx, n, []string{"pressure"}, func([]channelv1.Channel) {})
		key, tks := storeGraphArc(ctx, n, graph.Graph{Functions: ir.Functions{{
			Key:     "f",
			Outputs: types.Params{{Name: ir.DefaultOutputParam, Type: types.F64()}},
			Body:    ir.Body{Raw: "{ return 1.0 }"},
		}}}, "Pressure task")
		l := MustOpenContext(layer.Open(ctx, n))
		raw := sourceOf(ctx, n, key)
		Expect(raw).To(HavePrefix("func f() f64"))
		Expect(graphBodies(raw)).To(Equal([]string{"{ return 1.0 }"}))
		Expect(autoStarts(ctx, n, tks[0])).To(BeTrue())
		Expect(taskStatuses(ctx, l.Status, n, tks[0])).To(BeEmpty())
		Expect(kept(ctx, l)).To(BeEmpty())
	})

	It("Should keep a graph with no text form as it is, and say so once",
		func(ctx SpecContext) {
			cs := storeV062(
				ctx, n, []string{"pressure", "limit"}, func([]channelv1.Channel) {},
			)
			g := comparison(cs[0], cs[1])
			key, tks := storeGraphArc(ctx, n, g, "Pressure task", "Vent task")
			// The step takes the keys that n issued after its first open for unissued.
			markApplied(ctx, n.DB, "Composition", "v63_clear_unissued_channel_links")
			unchanged := func(l *service.Layer) {
				GinkgoHelper()
				Expect(sourceIn(ctx, key)).To(Equal(svcarc.GraphSource{Graph: g}))
				for _, t := range tks {
					Expect(autoStarts(ctx, n, t)).To(BeTrue())
					Expect(taskStatuses(ctx, l.Status, n, t)).To(BeEmpty())
				}
				Expect(MustSucceed(l.Arc.CompileProgram(ctx, key)).Program.Nodes).
					To(HaveLen(4))
				Expect(kept(ctx, l)).To(HaveExactElements(SatisfyAll(
					HaveField("Variant", status.VariantWarning),
					HaveField("Message", "Kept as a graph"),
					HaveField("Description", SatisfyAll(
						ContainSubstring("edges feed 2 params of node ge"),
						ContainSubstring("The Arc keeps working as it is"),
						ContainSubstring("write the program as text"),
						HaveSuffix(
							"export it: the file lists its nodes and connections.",
						),
					)),
				)))
			}
			first := MustSucceed(layer.Open(ctx, n))
			unchanged(first)
			Expect(first.Close(ctx)).To(Succeed())
			unchanged(MustOpenContext(layer.Open(ctx, n)))
		})

	It("Should keep a graph that does not compile, which then does not start",
		func(ctx SpecContext) {
			storeV062(ctx, n, []string{"pressure"}, func([]channelv1.Channel) {})
			g := graph.Graph{
				Nodes:  graph.Nodes{{Key: "a"}},
				Inputs: map[string]msgpack.EncodedJSON{"a": {"type": "select"}},
			}
			key, tks := storeGraphArc(ctx, n, g, "Pressure task")
			l := MustOpenContext(layer.Open(ctx, n))
			Expect(sourceIn(ctx, key)).To(Equal(svcarc.GraphSource{Graph: g}))
			Expect(autoStarts(ctx, n, tks[0])).To(BeTrue())
			Expect(l.Arc.CompileProgram(ctx, key)).Error().
				To(MatchError(ContainSubstring("missing required input")))
			Expect(kept(ctx, l)).To(HaveExactElements(HaveField(
				"Description",
				ContainSubstring("The Arc does not compile, so it does not start."),
			)))
		})

	It("Should write a graph beside one with no text form", func(ctx SpecContext) {
		cs := storeV062(
			ctx, n, []string{"pressure", "limit"}, func([]channelv1.Channel) {},
		)
		markApplied(ctx, n.DB, "Composition", "v63_clear_unissued_channel_links")
		stays, _ := storeGraphArc(ctx, n, comparison(cs[0], cs[1]))
		goes, _ := storeGraphArc(ctx, n, flow(cs[0], cs[1]))
		MustOpenContext(layer.Open(ctx, n))
		Expect(sourceIn(ctx, stays)).To(BeAssignableToTypeOf(svcarc.GraphSource{}))
		Expect(sourceOf(ctx, n, goes)).To(Equal("pressure -> limit\n"))
	})

	Describe("A comparison that the Driver could not run", func() {
		// place puts the task with key on the rack of the Core, or on that of a Driver.
		place := func(ctx context.Context, key task.Key, onCore bool) {
			GinkgoHelper()
			markChainApplied(
				ctx,
				n.DB,
				xtypes.Name[rack.Rack](),
				rackversions.NewMigrations(rackversions.MigrationsConfig{}),
			)
			r := rack.Rack{
				Key:      rack.NewKey(n.Identity.HostKey, 7),
				Name:     "Test stand",
				Embedded: onCore,
			}
			if onCore {
				r.Name = rack.CoreName(n.Identity.HostKey)
			}
			Expect(gorp.WrapWriter[rack.Key, *rack.Rack](n.DB).Set(ctx, &r)).
				To(Succeed())
			var t task.Task
			Expect(gorp.BindValue(gorp.NewRetrieve[task.Key, *task.Task]().
				Where(gorp.MatchKeys[task.Key, *task.Task](key)), &t).
				Exec(ctx, n.DB)).To(Succeed())
			t.Rack = new(r.Key)
			Expect(gorp.WrapWriter[task.Key, *task.Task](n.DB).Set(ctx, &t)).
				To(Succeed())
		}
		// storeText makes the Arc with key hold raw.
		storeText := func(ctx context.Context, key svcarc.Key, raw string) {
			GinkgoHelper()
			b := arcIn(ctx, key)
			b.Source = svcarc.Source{Variant: svcarc.TextSource{
				Text: text.Text{Doc: text.Create(raw)},
			}}
			Expect(gorp.WrapWriter[svcarc.Key, *svcarc.Arc](n.DB).Set(
				ctx, &svcarc.Arc{Variant: svcarc.AutomationArc{Base: b}},
			)).To(Succeed())
		}
		byHand := SatisfyAll(
			HaveField("Variant", status.VariantWarning),
			HaveField("Message", "Start this Arc by hand"),
			HaveField("Description", SatisfyAll(
				ContainSubstring("The Driver could not start this Arc before"),
				ContainSubstring("The Arc works now"),
				ContainSubstring("turned off its automatic start"),
			)),
		)

		DescribeTable("Should wait for a person on a Driver and not on the Core",
			func(ctx SpecContext, raw string, onCore, starts bool) {
				storeV062(
					ctx, n, []string{"pressure", "limit"}, func([]channelv1.Channel) {},
				)
				key, tks := storeGraphArc(ctx, n, graph.Graph{}, "Pressure task")
				storeText(ctx, key, raw)
				place(ctx, tks[0], onCore)
				first := MustSucceed(layer.Open(ctx, n))
				Expect(autoStarts(ctx, n, tks[0])).To(Equal(starts))
				if starts {
					Expect(kept(ctx, first)).To(BeEmpty())
				} else {
					Expect(kept(ctx, first)).To(HaveExactElements(byHand))
				}
				Expect(first.Close(ctx)).To(Succeed())
				// The next open changes nothing, so a setting that a person makes
				// stays.
				second := MustOpenContext(layer.Open(ctx, n))
				Expect(autoStarts(ctx, n, tks[0])).To(Equal(starts))
				Expect(kept(ctx, second)).To(HaveLen(lo.Ternary(starts, 0, 1)))
			},
			Entry("a comparison on a Driver",
				"import ( status )\n\npressure -> gt(b=5) -> "+
					"status.set(key_or_name=\"a\", variant=\"error\", message=\"m\")\n",
				false, false),
			Entry("a comparison on the Core",
				"import ( status )\n\npressure -> gt(b=5) -> "+
					"status.set(key_or_name=\"a\", variant=\"error\", message=\"m\")\n",
				true, true),
			Entry("no comparison on a Driver",
				"on(channel=pressure) -> limit\n", false, true),
			Entry("a comparison of a function that the Arc declares, on a Driver",
				"func gt(b f32) {a f32} f32 {\n\treturn a + b\n}\n\n"+
					"pressure -> gt(b=5) -> limit\n", false, true),
		)

		DescribeTable(
			"Should write a call with no equal text as the closest form, and "+
				"say once what it does now",
			func(ctx SpecContext, raw, call, message, does string, starts bool) {
				storeV062(
					ctx, n, []string{"pressure", "limit"}, func([]channelv1.Channel) {},
				)
				key, tks := storeGraphArc(ctx, n, graph.Graph{}, "Pressure task")
				storeText(ctx, key, raw)
				place(ctx, tks[0], false)
				l := MustOpenContext(layer.Open(ctx, n))
				Expect(sourceOf(ctx, n, key)).To(ContainSubstring(call))
				Expect(autoStarts(ctx, n, tks[0])).To(Equal(starts))
				Expect(kept(ctx, l)).To(HaveExactElements(SatisfyAll(
					HaveField("Name", arcIn(ctx, key).Name),
					HaveField("Variant", status.VariantWarning),
					HaveField("Message", message),
					HaveField("Description", ContainSubstring(does)),
				)))
			},
			Entry("a read that another node starts",
				"limit -> on(channel=pressure) -> limit\n",
				"limit -> newest_f32(c=pressure) -> limit",
				"Check this Arc",
				"the next node now gets only the newest value of `pressure`, with the "+
					"time of the read, not the whole last batch with its times",
				true),
			Entry(
				"a write that feeds another node",
				"import ( status )\n\npressure -> write(channel=limit) -> "+
					"status.set(key_or_name=\"a\", variant=\"error\", message=\"m\")\n",
				"pressure -> pass_f32() -> {value: limit, value: one_f32() -> status.set",
				"Check this Arc",
				"The node after a write to `limit` now gets one 1 for each sample, not "+
					"one for each batch",
				true,
			),
			Entry("a read beside a comparison",
				"import ( status )\n\nlimit -> on(channel=pressure) -> gt(b=5) -> "+
					"status.set(key_or_name=\"a\", variant=\"error\", message=\"m\")\n",
				"limit -> newest_f32(c=pressure) -> gt_f32(b=5)",
				"Start this Arc by hand",
				"only the newest value of `pressure`",
				false),
			Entry("a comparison of a channel that does not exist",
				"gone -> gt(b=5) -> limit\n",
				"gone -> gt(b=5) -> limit",
				"Change this Arc by hand",
				"Its text calls `gt`, which Arc no longer has",
				true),
			Entry("a write that feeds a routing table",
				"pressure -> write(channel=limit) -> {output: limit}\n",
				"pressure -> write(channel=limit) -> {output: limit}",
				"Change this Arc by hand",
				"Its text calls `write` for `limit` in a place where the Core cannot "+
					"split the flow",
				true),
			Entry(
				"a write that stays beside a comparison",
				"import ( status )\n\npressure -> write(channel=limit) -> "+
					"{output: limit}\npressure -> gt(b=5) -> "+
					"status.set(key_or_name=\"a\", variant=\"error\", message=\"m\")\n",
				"pressure -> write(channel=limit) -> {output: limit}",
				"Change this Arc by hand",
				"The upgrade turned off its automatic start, so that nothing starts by "+
					"itself. After you change the Arc, start it by hand.",
				false,
			),
		)

		It("Should wait for a person on a Driver when it was a graph",
			func(ctx SpecContext) {
				cs := storeV062(
					ctx, n, []string{"pressure", "limit"}, func([]channelv1.Channel) {},
				)
				markApplied(
					ctx, n.DB, "Composition", "v63_clear_unissued_channel_links",
				)
				g := comparison(cs[0], cs[1])
				g.Inputs["b"] = msgpack.EncodedJSON{"type": "constant", "value": 5.0}
				key, tks := storeGraphArc(ctx, n, g, "Pressure task")
				place(ctx, tks[0], false)
				l := MustOpenContext(layer.Open(ctx, n))
				Expect(sourceOf(ctx, n, key)).
					To(ContainSubstring("pressure -> ge_f32(b=5)"))
				Expect(autoStarts(ctx, n, tks[0])).To(BeFalse())
				Expect(kept(ctx, l)).To(HaveExactElements(byHand))
			})
	})

	DescribeTable("Should use its channels as a new Arc with the same source does",
		func(ctx SpecContext, build func(a, b channelv1.Channel) graph.Graph) {
			cs := storeV062(
				ctx, n, []string{"pressure", "limit"}, func([]channelv1.Channel) {},
			)
			markApplied(ctx, n.DB, "Composition", "v63_clear_unissued_channel_links")
			key, tks := storeGraphArc(ctx, n, build(cs[0], cs[1]), "Pressure task")
			l := layer.Start(ctx, n)
			made := svcarc.Arc{Variant: svcarc.AutomationArc{Base: svcarc.Base{
				Name:   "New",
				Source: arcIn(ctx, key).Source,
			}}}
			Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return l.Arc.NewWriter(tx).Create(ctx, &made)
			})).To(Succeed())
			directions := func(uses []channel.Use, a svcarc.Key) []channel.Direction {
				return lo.FilterMap(uses, func(u channel.Use, _ int) (
					channel.Direction, bool,
				) {
					return u.Direction, u.Holder.Key == a.String()
				})
			}
			// The Core fills the lists of an Arc after the start or the create.
			Eventually(func(g Gomega) {
				uses, err := l.Channel.Uses(
					ctx, n.DB, []channel.Key{cs[0].Key(), cs[1].Key()},
				)
				g.Expect(err).ToNot(HaveOccurred())
				for _, u := range uses {
					want := directions(u, made.Base().Key)
					g.Expect(want).To(HaveLen(1))
					g.Expect(directions(u, key)).To(Equal(want))
				}
			}).WithTimeout(10 * time.Second).Should(Succeed())

			hash := func(ctx context.Context) string {
				GinkgoHelper()
				var t task.Task
				Expect(l.Task.NewRetrieve().
					Where(task.MatchKeys(tks[0])).
					Entry(&t).
					Exec(ctx, n.DB)).To(Succeed())
				return t.ConfigHash
			}
			// changes checks that edit changes the program of the task.
			changes := func(edit func(w channel.Writer) error) {
				GinkgoHelper()
				var before string
				Eventually(func(g Gomega) {
					before = hash(ctx)
					g.Expect(before).ToNot(BeEmpty())
					g.Consistently(hash).
						WithContext(ctx).
						WithTimeout(300 * time.Millisecond).
						Should(Equal(before))
				}).WithTimeout(10 * time.Second).Should(Succeed())
				Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
					return edit(l.Channel.NewWriter(tx))
				})).To(Succeed())
				Eventually(hash).
					WithContext(ctx).
					WithTimeout(10 * time.Second).
					ShouldNot(Equal(before))
			}
			retype := func(dt telem.DataType, cs ...channelv1.Channel) {
				GinkgoHelper()
				changes(func(w channel.Writer) error {
					for _, c := range cs {
						if err := w.ChangeDataType(ctx, c.Key(), dt); err != nil {
							return err
						}
					}
					return nil
				})
			}
			// Before the first change, the hash is that of the source, as it is for an
			// Arc that does not compile. An Arc of two data types does not compile.
			retype(telem.Float64T, cs...)
			for _, c := range cs {
				retype(telem.Float32T, c)
				retype(telem.Float64T, c)
			}
			changes(func(w channel.Writer) error {
				return w.Rename(ctx, cs[0].Key(), "renamed", false)
			})
		},
		Entry("when it is text now", flow),
		Entry("when it stays a graph", comparison),
	)
})

// taskStatuses returns the statuses that the task with key owns.
func taskStatuses(
	ctx context.Context,
	statuses *status.Service,
	n testutil.Node,
	key task.Key,
) []task.Status {
	GinkgoHelper()
	var out []task.Status
	Expect(statuses.NewRetrieve[task.StatusDetails]().
		Where(status.MatchOwners[task.StatusDetails](task.Task{Key: key}.ResourceID())).
		Entries(&out).
		Exec(ctx, n.DB)).To(Succeed())
	return out
}
