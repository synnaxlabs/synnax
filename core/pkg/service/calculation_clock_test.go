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
	"encoding/json"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/arc/graph"
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/text"
	arctypes "github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution"
	"github.com/synnaxlabs/synnax/pkg/distribution/node"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/arc/drift"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/lineplot"
	"github.com/synnaxlabs/synnax/pkg/service/log"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/schematic"
	"github.com/synnaxlabs/synnax/pkg/service/sift"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/table"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	svclayer "github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	storagetestutil "github.com/synnaxlabs/synnax/pkg/storage/testutil"
	"github.com/synnaxlabs/x/defaults"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// Each spec writes the v0.62 shape on a Core of this version, marks the migration as
// not applied, and starts a Core again on the same store, as the first start after an
// upgrade does.
var _ = Describe("Calculation clock upgrade", func() {
	const (
		pathStep    = "v63_channel_paths"
		timeStep    = "v63_calculation_time_names"
		primaryStep = "v63_pick_calculation_primaries_by_path"
		retireStep  = "v63_retire_calculation_indexes"
	)
	var (
		firstKey = uuid.MustParse("00000000-0000-4000-8000-000000000001")
		lastKey  = uuid.MustParse("ffffffff-ffff-4fff-bfff-fffffffffffe")
	)
	type core struct {
		node  testutil.Node
		layer *service.Layer
	}
	var (
		store storagetestutil.Layer
		old   core
		proj  project.Project
	)
	start := func(ctx SpecContext) core {
		GinkgoHelper()
		n := testutil.OpenNode(
			GinkgoT().Context(),
			distribution.LayerConfig{Storage: store.Layer},
		)
		return core{node: n, layer: MustSucceed(svclayer.Open(ctx, n))}
	}
	stop := func(ctx SpecContext, c core) {
		GinkgoHelper()
		Expect(c.layer.Close(ctx)).To(Succeed())
		Expect(c.node.Close()).To(Succeed())
	}
	// reopen replaces the applied steps of the stopped Core with what edit returns for
	// them, and starts the Core again.
	reopen := func(ctx SpecContext, edit func([]string) []string) core {
		GinkgoHelper()
		record := []byte("gorp.migration.Composition")
		b, closer := MustSucceed2(store.KV.Get(record))
		var applied []string
		Expect(json.Unmarshal(b, &applied)).To(Succeed())
		Expect(closer.Close()).To(Succeed())
		Expect(store.KV.Set(ctx, record, MustSucceed(json.Marshal(edit(applied))))).
			To(Succeed())
		return start(ctx)
	}
	// restart stops the old Core, and reopens it with edit until the end of the spec.
	restart := func(ctx SpecContext, edit func([]string) []string) core {
		GinkgoHelper()
		stop(ctx, old)
		c := reopen(ctx, edit)
		DeferCleanup(func(ctx SpecContext) { stop(ctx, c) })
		return c
	}
	// upgrade starts the Core again with the steps in undone, and the migration, as not
	// applied.
	upgrade := func(ctx SpecContext, undone ...string) core {
		GinkgoHelper()
		return restart(ctx, func(applied []string) []string {
			Expect(applied).To(ContainElement(retireStep))
			return lo.Without(applied, append(undone, retireStep)...)
		})
	}
	write := func(ctx SpecContext, f func(gorp.Tx) error) {
		GinkgoHelper()
		Expect(old.node.DB.WithTx(ctx, f)).To(Succeed())
	}
	BeforeEach(func(ctx SpecContext) {
		// The store and each Core run until the spec's cleanup closes them.
		store = DeferClose(storagetestutil.OpenLayer(GinkgoT().Context()))
		old = start(ctx)
		proj = project.Project{Name: "Upgraded"}
		write(ctx, func(tx gorp.Tx) error {
			return old.layer.Project.NewWriter(tx).Create(ctx, &proj)
		})
	})

	// storedIn creates a stored channel and its index in the folder with key g, or at
	// the top when g is nil.
	storedIn := func(ctx SpecContext, g *group.Key, name string) channel.Channel {
		GinkgoHelper()
		idx := channel.Channel{
			Name:     name + "_time",
			DataType: telem.TimestampT,
			IsIndex:  true,
			Group:    g,
		}
		data := channel.Channel{Name: name, DataType: telem.Float32T, Group: g}
		write(ctx, func(tx gorp.Tx) error {
			w := old.layer.Channel.NewWriter(tx)
			if err := w.Create(ctx, &idx); err != nil {
				return err
			}
			data.LocalIndex = idx.LocalKey
			return w.Create(ctx, &data)
		})
		return data
	}
	stored := func(ctx SpecContext, name string) channel.Channel {
		GinkgoHelper()
		return storedIn(ctx, nil, name)
	}
	createFolder := func(ctx SpecContext, name string, in *resource.ID) *group.Key {
		GinkgoHelper()
		g := group.Group{Name: name, Scope: resource.TypeChannel, Parent: in}
		write(ctx, func(tx gorp.Tx) error {
			return old.layer.Group.NewWriter(tx).Create(ctx, &g)
		})
		return &g.Key
	}
	// virtual creates a free virtual channel and its index.
	virtual := func(ctx SpecContext, name string) channel.Channel {
		GinkgoHelper()
		idx := channel.Channel{
			Name:        name + "_time",
			DataType:    telem.TimestampT,
			IsIndex:     true,
			Virtual:     true,
			Leaseholder: node.KeyFree,
		}
		ch := channel.Channel{
			Name:        name,
			DataType:    telem.Float32T,
			Virtual:     true,
			Leaseholder: node.KeyFree,
		}
		write(ctx, func(tx gorp.Tx) error {
			w := old.layer.Channel.NewWriter(tx)
			if err := w.Create(ctx, &idx); err != nil {
				return err
			}
			ch.LocalIndex = idx.LocalKey
			return w.Create(ctx, &ch)
		})
		return ch
	}
	// calculated creates a calculation of expression that writes a new output named
	// name, with the primary input primary, and gives the output an index as a v0.62
	// Core did: a free virtual channel named <name>_time. It returns the output and
	// its index.
	calculated := func(
		ctx SpecContext,
		name, expression string,
		primary *channel.Key,
	) (channel.Channel, channel.Channel) {
		GinkgoHelper()
		var out channel.Channel
		idx := channel.Channel{
			Name:        name + "_time",
			DataType:    telem.Float32T,
			Virtual:     true,
			Leaseholder: node.KeyFree,
		}
		write(ctx, func(tx gorp.Tx) error {
			c := calculation.Calculation{Expression: expression, Primary: primary}
			outs, err := old.layer.Calculation.NewWriter(tx).CreateOutput(
				ctx,
				&c,
				channel.Channel{Name: name},
			)
			if err != nil {
				return err
			}
			out = outs[0]
			if err = old.layer.Channel.NewWriter(tx).Create(ctx, &idx); err != nil {
				return err
			}
			idx.DataType = telem.TimestampT
			idx.IsIndex = true
			idx.LocalIndex = idx.LocalKey
			out.LocalIndex = idx.LocalKey
			return gorp.WrapWriter[channel.Key, *channel.Channel](tx).
				Set(ctx, &idx, &out)
		})
		Expect(out.Index()).To(Equal(idx.Key()))
		return out, idx
	}
	createPlot := func(ctx SpecContext, y1 ...channel.Key) lineplot.LinePlot {
		GinkgoHelper()
		plot := defaults.Fill(lineplot.LinePlot{Name: "plot", Project: &proj.Key})
		plot.Channels.Y1 = y1
		write(ctx, func(tx gorp.Tx) error {
			return old.layer.LinePlot.NewWriter(tx).Create(ctx, &plot)
		})
		return plot
	}
	retrievePlot := func(c core, ctx SpecContext, k lineplot.Key) lineplot.LinePlot {
		GinkgoHelper()
		var p lineplot.LinePlot
		Expect(c.layer.LinePlot.NewRetrieve().
			Where(lineplot.MatchKeys(k)).
			Entry(&p).
			Exec(ctx, c.node.DB)).To(Succeed())
		return p
	}
	exists := func(c core, ctx SpecContext, k channel.Key) bool {
		GinkgoHelper()
		return MustSucceed(c.layer.Channel.NewRetrieve().
			Where(channel.MatchKeys(k)).
			Exists(ctx, c.node.DB))
	}
	retrieveChannel := func(c core, ctx SpecContext, k channel.Key) channel.Channel {
		GinkgoHelper()
		var ch channel.Channel
		Expect(c.layer.Channel.NewRetrieve().
			Where(channel.MatchKeys(k)).
			Entry(&ch).
			Exec(ctx, c.node.DB)).To(Succeed())
		return ch
	}
	// holder returns the text by which the warning names the record of type noun named
	// record, which holds the channel named name through ref.
	holder := func(noun resource.Type, record, ref, name string) string {
		return string(noun) + " \"" + record + "\" (" + ref + ", `" + name + "`)"
	}
	// kept returns the warnings about text and node inputs that keep a time channel.
	kept := func(c core, ctx SpecContext) []status.Status[any] {
		GinkgoHelper()
		var statuses []status.Status[any]
		Expect(c.layer.Status.NewRetrieve[any]().
			Entries(&statuses).
			Exec(ctx, c.node.DB)).To(Succeed())
		return lo.Filter(statuses, func(s status.Status[any], _ int) bool {
			return s.Message == "Kept a deleted time channel"
		})
	}
	warnings := func(c core, ctx SpecContext) []status.Status[any] {
		GinkgoHelper()
		var statuses []status.Status[any]
		Expect(c.layer.Status.NewRetrieve[any]().
			Entries(&statuses).
			Exec(ctx, c.node.DB)).To(Succeed())
		return lo.Filter(statuses, func(s status.Status[any], _ int) bool {
			return s.Name == "Calculated channels"
		})
	}

	It("Should move the holders of a time channel onto the index of the primary "+
		"input and list each holder that keeps the deleted channel", func(
		ctx SpecContext,
	) {
		temperature := stored(ctx, "temperature")
		primary := temperature.Key()
		tempF, tempFTime := calculated(
			ctx,
			"temp_f",
			"return temperature * 1.8 + 32",
			&primary,
		)
		plot := createPlot(ctx, tempF.Key(), tempFTime.Key())
		lg := defaults.Fill(log.Log{
			Name:     "log",
			Project:  &proj.Key,
			Channels: []log.ChannelEntry{{Channel: tempFTime.Key(), Alias: "time"}},
		})
		// An Arc keeps a channel that a node can write in each node that holds it, so
		// one Arc reads the time channel and another writes it.
		graphArc := func(node string, input msgpack.EncodedJSON) arc.Arc {
			return arc.Arc{Variant: arc.AutomationArc{Base: arc.Base{
				Name: node,
				Source: arc.Source{Variant: arc.GraphSource{Graph: graph.Graph{
					Nodes:  graph.Nodes{{Key: node}},
					Inputs: map[string]msgpack.EncodedJSON{node: input},
				}}},
			}}}
		}
		readArc := graphArc(
			"source",
			msgpack.EncodedJSON{"type": "on", "channel": float64(tempFTime.Key())},
		)
		writeArc := graphArc(
			"sink",
			msgpack.EncodedJSON{"type": "write", "channel": float64(tempFTime.Key())},
		)
		var tsk task.Task
		var value schematic.ReadoutNodeConfig
		value.SetDefaults()
		value.Channel = tempFTime.Key()
		var button schematic.ButtonNodeConfig
		button.SetDefaults()
		button.CommandChannel = tempFTime.Key()
		sch := schematic.Schematic{
			Key:     uuid.New(),
			Name:    "pid",
			Project: &proj.Key,
			Nodes: []schematic.Node{
				{Key: "value", Config: schematic.NodeConfig{Variant: value}},
				{Key: "button", Config: schematic.NodeConfig{Variant: button}},
			},
		}
		write(ctx, func(tx gorp.Tx) error {
			if err := old.layer.Log.NewWriter(tx).Create(ctx, &lg); err != nil {
				return err
			}
			for _, a := range []*arc.Arc{&readArc, &writeArc} {
				if err := old.layer.Arc.NewWriter(tx).Create(ctx, a); err != nil {
					return err
				}
			}
			tsk = task.Task{
				Name:   "deployed",
				Type:   "arc",
				Config: msgpack.EncodedJSON{"arc_key": writeArc.Base().Key.String()},
			}
			if err := old.layer.Task.NewWriter(tx).Create(ctx, &tsk); err != nil {
				return err
			}
			if err := gorp.WrapWriter[drift.Key, *drift.Record](tx).Set(
				ctx,
				&drift.Record{
					Task:   tsk.Key,
					Reads:  []channel.Key{tempFTime.Key()},
					Writes: []channel.Key{tempFTime.Key()},
				},
			); err != nil {
				return err
			}
			return gorp.WrapWriter[schematic.Key, *schematic.Schematic](tx).
				Set(ctx, &sch)
		})

		l := upgrade(ctx, timeStep)

		clock := temperature.Index()
		Expect(exists(l, ctx, tempFTime.Key())).To(BeFalse())
		Expect(retrieveChannel(l, ctx, tempF.Key()).LocalIndex).To(BeZero())
		Expect(retrievePlot(l, ctx, plot.Key).Channels.Y1).
			To(Equal([]channel.Key{tempF.Key(), clock}))
		var gotLog log.Log
		Expect(l.layer.Log.NewRetrieve().
			Where(log.MatchKeys(lg.Key)).
			Entry(&gotLog).
			Exec(ctx, l.node.DB)).To(Succeed())
		Expect(gotLog.Channels).To(HaveExactElements(
			HaveField("Channel", clock),
		))
		input := func(a arc.Arc, node string) msgpack.EncodedJSON {
			GinkgoHelper()
			var got arc.Arc
			Expect(l.layer.Arc.NewRetrieve().
				Where(arc.MatchKeys(a.Base().Key)).
				Entry(&got).
				Exec(ctx, l.node.DB)).To(Succeed())
			src, ok := got.Base().Source.Variant.(arc.GraphSource)
			Expect(ok).To(BeTrue())
			return src.Graph.Inputs[node]
		}
		Expect(input(readArc, "source")).
			To(HaveKeyWithValue("channel", BeNumerically("==", tempFTime.Key())))
		Expect(input(writeArc, "sink")).
			To(HaveKeyWithValue("channel", BeNumerically("==", tempFTime.Key())))
		var rec drift.Record
		Expect(gorp.BindValue(gorp.NewRetrieve[drift.Key, *drift.Record]().
			Where(gorp.MatchKeys[drift.Key, *drift.Record](tsk.Key)), &rec).
			Exec(ctx, l.node.DB)).To(Succeed())
		Expect(rec.Reads).To(Equal([]channel.Key{tempFTime.Key()}))
		Expect(rec.Writes).To(Equal([]channel.Key{tempFTime.Key()}))
		var gotSch schematic.Schematic
		Expect(l.layer.Schematic.NewRetrieve().
			Where(schematic.MatchKeys(sch.Key)).
			Entry(&gotSch).
			Exec(ctx, l.node.DB)).To(Succeed())
		Expect(gotSch.Nodes).To(HaveExactElements(
			HaveField(
				"Config.Variant",
				HaveField("Channel", clock),
			),
			HaveField(
				"Config.Variant",
				HaveField("CommandChannel", tempFTime.Key()),
			),
		))

		ws := warnings(l, ctx)
		Expect(ws).To(HaveLen(1))
		Expect(ws[0].Variant).To(Equal(status.VariantWarning))
		Expect(ws[0].Message).
			To(Equal("Deleted the time channels of calculated channels"))
		listed := ws[0].Description
		Expect(listed).To(ContainSubstring("These records keep the deleted channel: "))
		for _, ref := range []string{"reads", "writes"} {
			Expect(listed).To(ContainSubstring(
				holder(resource.TypeTask, "deployed", ref, "temp_f_time"),
			))
		}
		Expect(listed).To(ContainSubstring(
			holder(resource.TypeSchematic, "pid", "command channel", "temp_f_time"),
		))
		Expect(listed).ToNot(ContainSubstring("arc "))
		Expect(listed).ToNot(ContainSubstring("log "))
		Expect(kept(l, ctx)).To(ConsistOf(
			SatisfyAll(
				HaveField("Name", "source"),
				HaveField("Description", ContainSubstring(
					"Arc \"source\" uses `temp_f_time` in input \"channel\" of a node "+
						"of type \"on\".",
				)),
			),
			SatisfyAll(
				HaveField("Name", "sink"),
				HaveField("Description", SatisfyAll(
					ContainSubstring("of a node of type \"write\"."),
					ContainSubstring("because the Arc writes to \"temp_f_time\"."),
				)),
			),
		))
	})

	// createOldArc creates an Arc of src with no channel lists, as a v0.62 Core did.
	createOldArc := func(ctx SpecContext, src arc.Source) arc.Key {
		GinkgoHelper()
		a := arc.Arc{Variant: arc.AutomationArc{Base: arc.Base{
			Name:   "automation",
			Source: src,
		}}}
		write(ctx, func(tx gorp.Tx) error {
			if err := old.layer.Arc.NewWriter(tx).Create(ctx, &a); err != nil {
				return err
			}
			b := a.Base()
			b.Reads, b.Writes = nil, nil
			a.SetBase(b)
			return gorp.WrapWriter[arc.Key, *arc.Arc](tx).Set(ctx, &a)
		})
		return a.Base().Key
	}
	textSource := func(raw string) arc.Source {
		return arc.Source{Variant: arc.TextSource{
			Text: text.Text{Doc: text.Create(raw)},
		}}
	}
	const hold = "func hold(t i64 ns) i64 ns {\n\treturn t\n}\n"

	bodySource := func(body string) arc.Source {
		return arc.Source{Variant: arc.GraphSource{Graph: graph.Graph{
			Functions: ir.Functions{{
				Key: "stamp",
				Outputs: arctypes.Params{{
					Name: ir.DefaultOutputParam,
					Type: arctypes.I64(),
				}},
				Body: ir.Body{Raw: body},
			}},
			Nodes:  graph.Nodes{{Key: "node"}},
			Inputs: map[string]msgpack.EncodedJSON{"node": {"type": "stamp"}},
		}}}
	}
	// textOf returns the text of the Arc with key, or the body of its graph function.
	textOf := func(c core, ctx SpecContext, k arc.Key) string {
		GinkgoHelper()
		return sourceOf(ctx, c.node, k)
	}
	// setCalculation stores the calculation of output with what edit changes, which no
	// writer checks.
	setCalculation := func(
		ctx SpecContext,
		output channel.Channel,
		edit func(*calculation.Calculation),
	) {
		GinkgoHelper()
		c := calculationOf(ctx, old.node, old.layer.Calculation, output.Key())
		edit(&c)
		write(ctx, func(tx gorp.Tx) error {
			return gorp.WrapWriter[calculation.Key, *calculation.Calculation](tx).
				Set(ctx, &c)
		})
	}

	DescribeTable(
		"Should report an Arc that only reads the time channel, with the clock "+
			"to use",
		func(ctx SpecContext, src arc.Source, at string) {
			temperature := stored(ctx, "temperature")
			primary := temperature.Key()
			tempF, tempFTime := calculated(
				ctx,
				"temp_f",
				"return temperature * 1.8 + 32",
				&primary,
			)
			// The time channel of a chain of such calculations has the same clock.
			second := tempF.Key()
			calculated(ctx, "doubled", "return temp_f * 2", &second)
			key := createOldArc(ctx, src)
			before := textOf(old, ctx, key)

			l := upgrade(ctx, timeStep)

			Expect(textOf(l, ctx, key)).To(Equal(before))
			Expect(exists(l, ctx, tempFTime.Key())).To(BeFalse())
			ws := kept(l, ctx)
			Expect(ws).To(HaveLen(1))
			Expect(ws[0].Description).To(SatisfyAll(
				ContainSubstring(at),
				ContainSubstring("because the upgrade changes no text."),
				ContainSubstring("sample of the input, use `temperature_time`."),
			))
			Expect(warnings(l, ctx)).To(BeEmpty())
		},
		Entry(
			"in its text",
			textSource(hold+"temp_f_time -> hold()"),
			"`temp_f_time` at line 4, column 1.",
		),
		Entry(
			"in its text, of a chain",
			textSource(hold+"doubled_time -> hold()"),
			"`doubled_time` at line 4, column 1.",
		),
		Entry(
			"in the body of a graph function",
			bodySource("{ return i64(temp_f_time) }"),
			"`temp_f_time` at line 1, column 14 of function \"stamp\".",
		),
	)

	It("Should report the path of a clock in a folder", func(ctx SpecContext) {
		plant := createFolder(ctx, "plant", nil)
		storedIn(ctx, plant, "temperature")
		tempF, _ := calculated(ctx, "temp_f", "return plant.temperature * 2", nil)
		setCalculation(ctx, tempF, func(c *calculation.Calculation) {
			c.Expression, c.Reads, c.Primary = "return temperature * 2", nil, nil
		})
		stamp, _ := calculated(ctx, "stamp", "return i64(temp_f_time)", nil)
		setCalculation(ctx, stamp, func(c *calculation.Calculation) { c.Reads = nil })
		key := createOldArc(ctx, textSource(hold+"temp_f_time -> hold()"))

		l := upgrade(ctx, timeStep, pathStep, primaryStep)

		Expect(textOf(l, ctx, key)).To(Equal(hold + "temp_f_time -> hold()"))
		c := calculationOf(ctx, l.node, l.layer.Calculation, stamp.Key())
		Expect(c.Expression).To(Equal("return i64(temp_f_time)"))
		Expect(kept(l, ctx)).To(ConsistOf(
			HaveField("Name", "automation"),
			HaveField("Name", "stamp"),
		))
		Expect(kept(l, ctx)).To(HaveEach(HaveField("Description", ContainSubstring(
			"sample of the input, use `plant.temperature_time`.",
		))))
		Expect(warnings(l, ctx)).To(BeEmpty())
	})

	It(
		"Should report a calculation that reads the time channel",
		func(ctx SpecContext) {
			temperature := stored(ctx, "temperature")
			primary := temperature.Key()
			_, tempFTime := calculated(
				ctx,
				"temp_f",
				"return temperature * 1.8 + 32",
				&primary,
			)
			read := tempFTime.Key()
			stamp, _ := calculated(
				ctx,
				"stamp",
				"return i64(temp_f_time) + i64(temp_f)",
				&read,
			)
			setCalculation(
				ctx,
				stamp,
				func(c *calculation.Calculation) { c.Reads = nil },
			)

			l := upgrade(ctx, timeStep)

			c := calculationOf(ctx, l.node, l.layer.Calculation, stamp.Key())
			Expect(c.Expression).To(Equal("return i64(temp_f_time) + i64(temp_f)"))
			ws := kept(l, ctx)
			Expect(ws).To(HaveLen(1))
			Expect(ws[0].Name).To(Equal("stamp"))
			Expect(ws[0].Description).To(SatisfyAll(
				HavePrefix(
					"Calculated channel \"stamp\" uses `temp_f_time` at line 1, ",
				),
				ContainSubstring("To act on each new value, use `temp_f`."),
				ContainSubstring("sample of the input, use `temperature_time`."),
			))
			Expect(warnings(l, ctx)).To(BeEmpty())
		},
	)

	DescribeTable("Should keep an Arc that could act in another way on the clock, and "+
		"report the place", func(ctx SpecContext, src arc.Source, want, at, why string) {
		temperature := stored(ctx, "temperature")
		stored(ctx, "pressure")
		primary := temperature.Key()
		calculated(ctx, "temp_f", "return temperature * 1.8 + 32", &primary)
		calculated(ctx, "sum", "return temperature + pressure", &primary)
		average, _ := calculated(ctx, "average", "return temperature", &primary)
		setCalculation(ctx, average, func(c *calculation.Calculation) {
			c.Operations = []calculation.Operation{{Variant: calculation.AvgOperation{
				Window: calculation.Window{Duration: new(telem.Second)},
			}}}
		})
		key := createOldArc(ctx, src)

		l := upgrade(ctx, timeStep)

		Expect(textOf(l, ctx, key)).To(Equal(want))
		ws := kept(l, ctx)
		Expect(ws).To(HaveLen(1))
		Expect(ws[0].Name).To(Equal("automation"))
		Expect(ws[0].Variant).To(Equal(status.VariantWarning))
		Expect(ws[0].Description).To(SatisfyAll(
			ContainSubstring("Arc \"automation\" uses "),
			ContainSubstring(at),
			ContainSubstring(why),
		))
		Expect(ws[0].Description).ToNot(ContainSubstring(key.String()))
		Expect(warnings(l, ctx)).To(BeEmpty())
	},
		Entry(
			"when the calculation reads two channels",
			textSource(hold+"sum_time -> hold()"),
			hold+"sum_time -> hold()",
			"`sum_time` at line 4, column 1.",
			"calculated channel \"sum\" reads 2 channels",
		),
		Entry(
			"when the calculation is an average",
			textSource(hold+"average_time -> hold()"),
			hold+"average_time -> hold()",
			"`average_time` at line 4, column 1.",
			"calculated channel \"average\" has an operation",
		),
		Entry(
			"when the Arc also reads the calculated channel",
			textSource(
				"func f(t i64 ns) f32 {\n\treturn temp_f\n}\ntemp_f_time -> f()",
			),
			"func f(t i64 ns) f32 {\n\treturn temp_f\n}\ntemp_f_time -> f()",
			"`temp_f_time` at line 4, column 1.",
			"the Arc also reads calculated channel \"temp_f\"",
		),
		Entry(
			"when the Arc writes to the time channel",
			textSource("temperature_time -> temp_f_time"),
			"temperature_time -> temp_f_time",
			"`temp_f_time` at line 1, column 21.",
			"the Arc writes to \"temp_f_time\"",
		),
		Entry(
			"when the text does not parse",
			textSource("temp_f_time -> -> hold()"),
			"temp_f_time -> -> hold()",
			"`temp_f_time` at line 1, column 1.",
			"the text does not compile",
		),
		Entry(
			"when a graph function writes to the time channel",
			bodySource("{\n\ttemp_f_time = 5ns\n\treturn 1\n}"),
			"{\n\ttemp_f_time = 5ns\n\treturn 1\n}",
			"of function \"stamp\".",
			"the Arc writes to \"temp_f_time\"",
		),
	)

	It("Should name each task that starts a kept Arc by itself", func(
		ctx SpecContext,
	) {
		stored(ctx, "temperature")
		stored(ctx, "pressure")
		calculated(ctx, "sum", "return temperature + pressure", nil)
		key := createOldArc(ctx, textSource(hold+"sum_time -> hold()"))
		write(ctx, func(tx gorp.Tx) error {
			w := old.layer.Task.NewWriter(tx)
			for name, starts := range map[string]bool{"first": true, "second": false} {
				if err := w.Create(ctx, &task.Task{
					Name: name,
					Type: "arc",
					Config: msgpack.EncodedJSON{
						"arc_key":    key.String(),
						"auto_start": starts,
					},
				}); err != nil {
					return err
				}
			}
			return nil
		})

		l := upgrade(ctx, timeStep)

		ws := kept(l, ctx)
		Expect(ws).To(HaveLen(1))
		Expect(ws[0].Description).To(ContainSubstring(
			"These tasks start it without a person: `first`.",
		))
	})

	It("Should keep a time channel only for the task that refuses to lose it", func(
		ctx SpecContext,
	) {
		temperature := stored(ctx, "temperature")
		primary := temperature.Key()
		tempF, tempFTime := calculated(
			ctx,
			"temp_f",
			"return temperature * 1.8 + 32",
			&primary,
		)
		_, doubledTime := calculated(
			ctx,
			"doubled",
			"return temperature * 2",
			&primary,
		)
		plot := createPlot(ctx, tempFTime.Key(), doubledTime.Key())
		// A Sift stream refuses the delete of each channel it streams.
		stream := task.Task{
			Name: "stream",
			Type: sift.StreamTaskType,
			Config: msgpack.EncodedJSON{
				"asset":    "rig",
				"channels": []any{float64(tempFTime.Key())},
			},
		}
		write(ctx, func(tx gorp.Tx) error {
			return old.layer.Task.NewWriter(tx).Create(ctx, &stream)
		})
		arcKey := createOldArc(ctx, arc.Source{Variant: arc.GraphSource{
			Graph: graph.Graph{
				Nodes: graph.Nodes{{Key: "both"}, {Key: "sink"}},
				Inputs: map[string]msgpack.EncodedJSON{
					"both": {"type": "on", "channel": float64(doubledTime.Key())},
					"sink": {"type": "write", "channel": float64(doubledTime.Key())},
				},
			},
		}})
		check := func(c core) {
			GinkgoHelper()
			Expect(retrieveChannel(c, ctx, tempFTime.Key()).IsIndex).To(BeTrue())
			Expect(retrieveChannel(c, ctx, tempF.Key()).LocalIndex).To(BeZero())
			Expect(exists(c, ctx, doubledTime.Key())).To(BeFalse())
			Expect(retrievePlot(c, ctx, plot.Key).Channels.Y1).
				To(Equal([]channel.Key{temperature.Index()}))
			ws := warnings(c, ctx)
			Expect(ws).To(HaveLen(1))
			Expect(ws[0].Description).To(ContainSubstring(
				"The upgrade kept `temp_f_time`, but the calculation no longer writes " +
					"to it. These records refuse its delete: " +
					holder(
						resource.TypeTask,
						"stream",
						"channels",
						"temp_f_time",
					) + ".",
			))
			Expect(ws[0].Description).ToNot(ContainSubstring("also stay on"))
			// The Arc keeps both inputs, since one writes.
			Expect(kept(c, ctx)).To(HaveLen(2))
			var a arc.Arc
			Expect(c.layer.Arc.NewRetrieve().
				Where(arc.MatchKeys(arcKey)).
				Entry(&a).
				Exec(ctx, c.node.DB)).To(Succeed())
			src, ok := a.Base().Source.Variant.(arc.GraphSource)
			Expect(ok).To(BeTrue())
			for _, node := range []string{"both", "sink"} {
				Expect(src.Graph.Inputs[node]).To(
					HaveKeyWithValue("channel", BeNumerically("==", doubledTime.Key())),
				)
			}
		}

		stop(ctx, old)
		first := reopen(ctx, func(applied []string) []string {
			return lo.Without(applied, timeStep, retireStep)
		})
		check(first)
		stop(ctx, first)
		second := start(ctx)
		DeferCleanup(func(ctx SpecContext) { stop(ctx, second) })
		check(second)

		// Once the task is gone, nothing holds the channel.
		Expect(second.node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			if err := second.layer.Task.NewWriter(tx).
				Delete(ctx, stream.Key, false); err != nil {
				return err
			}
			return second.layer.Channel.NewWriter(tx).
				Delete(ctx, tempFTime.Key(), false)
		})).To(Succeed())
		Expect(exists(second, ctx, tempFTime.Key())).To(BeFalse())
	})

	It("Should keep a time channel that also times a channel that no calculation "+
		"writes", func(ctx SpecContext) {
		temperature := stored(ctx, "temperature")
		primary := temperature.Key()
		tempF, tempFTime := calculated(
			ctx,
			"temp_f",
			"return temperature * 1.8 + 32",
			&primary,
		)
		shared := channel.Channel{
			Name:        "shared",
			DataType:    telem.Float32T,
			Virtual:     true,
			Leaseholder: node.KeyFree,
			LocalIndex:  tempFTime.LocalKey,
		}
		write(ctx, func(tx gorp.Tx) error {
			return old.layer.Channel.NewWriter(tx).Create(ctx, &shared)
		})
		plot := createPlot(ctx, tempFTime.Key())

		l := upgrade(ctx)

		Expect(exists(l, ctx, tempFTime.Key())).To(BeTrue())
		Expect(retrieveChannel(l, ctx, shared.Key()).Index()).
			To(Equal(tempFTime.Key()))
		Expect(retrieveChannel(l, ctx, tempF.Key()).LocalIndex).To(BeZero())
		Expect(retrievePlot(l, ctx, plot.Key).Channels.Y1).
			To(Equal([]channel.Key{tempFTime.Key()}))
		ws := warnings(l, ctx)
		Expect(ws).To(HaveLen(1))
		Expect(ws[0].Description).To(ContainSubstring(
			"The upgrade kept `temp_f_time`, but the calculation no longer writes to " +
				"it. These records refuse its delete: " +
				holder(resource.TypeChannel, "shared", "index", "temp_f_time") +
				". These records also stay on `temp_f_time`: " +
				holder(resource.TypeLineplot, "plot", "channels", "temp_f_time") + ".",
		))
	})

	It("Should take the clock of the stored channel at the end of a chain of "+
		"calculations", func(ctx SpecContext) {
		temperature := stored(ctx, "temperature")
		first := temperature.Key()
		tempF, _ := calculated(ctx, "temp_f", "return temperature * 1.8 + 32", &first)
		second := tempF.Key()
		doubled, doubledTime := calculated(ctx, "doubled", "return temp_f * 2", &second)
		plot := createPlot(ctx, doubledTime.Key())

		l := upgrade(ctx)

		Expect(retrievePlot(l, ctx, plot.Key).Channels.Y1).
			To(Equal([]channel.Key{temperature.Index()}))
		Expect(exists(l, ctx, doubledTime.Key())).To(BeFalse())
		Expect(retrieveChannel(l, ctx, doubled.Key()).LocalIndex).To(BeZero())
		Expect(retrieveChannel(l, ctx, tempF.Key()).LocalIndex).To(BeZero())
		Expect(warnings(l, ctx)).To(BeEmpty())
	})

	DescribeTable("Should give a calculation of channels in a folder a primary that "+
		"its text reads, and move the holders of its time channel", func(
		ctx SpecContext,
		stale bool,
	) {
		var primary *channel.Key
		if stale {
			// A step that read the bare name picked the channel at the top. The path
			// step takes the one with the highest key, which is in the folder.
			top := stored(ctx, "a")
			primary = new(top.Key())
		}
		plant := createFolder(ctx, "plant", nil)
		a, b := storedIn(ctx, plant, "a"), storedIn(ctx, plant, "b")
		sum, sumTime := calculated(ctx, "sum", "return plant.a + plant.b", nil)
		c := calculationOf(ctx, old.node, old.layer.Calculation, sum.Key())
		c.Expression, c.Reads, c.Primary = "return a + b", nil, primary
		plot := createPlot(ctx, sumTime.Key())
		lg := defaults.Fill(log.Log{
			Name:     "log",
			Project:  &proj.Key,
			Channels: []log.ChannelEntry{{Channel: sumTime.Key()}},
		})
		tbl := table.Table{
			Name:    "table",
			Project: &proj.Key,
			Columns: []table.Column{{Key: "c0", Size: 80}},
			Rows: []table.Row{{Key: "r0", Size: 30, Cells: []table.Cell{{
				Key: "cell",
				Config: defaults.Fill(table.CellConfig{
					Variant: table.ValueCellConfig{Channel: sumTime.Key()},
				}),
			}}}},
		}
		var value schematic.ReadoutNodeConfig
		value.SetDefaults()
		value.Channel = sumTime.Key()
		sch := schematic.Schematic{
			Name:    "pid",
			Project: &proj.Key,
			Nodes: []schematic.Node{
				{Key: "value", Config: schematic.NodeConfig{Variant: value}},
			},
		}
		write(ctx, func(tx gorp.Tx) error {
			if err := old.layer.Log.NewWriter(tx).Create(ctx, &lg); err != nil {
				return err
			}
			if err := old.layer.Table.NewWriter(tx).Create(ctx, &tbl); err != nil {
				return err
			}
			if err := old.layer.Schematic.NewWriter(tx).Create(ctx, &sch); err != nil {
				return err
			}
			return gorp.WrapWriter[calculation.Key, *calculation.Calculation](tx).
				Set(ctx, &c)
		})

		l := upgrade(ctx, pathStep, primaryStep)

		c = calculationOf(ctx, l.node, l.layer.Calculation, sum.Key())
		Expect(c.Expression).To(Equal("return plant.a + plant.b"))
		Expect(c.Primary).To(HaveValue(BeElementOf(a.Key(), b.Key())))
		clock := a.Index()
		if *c.Primary == b.Key() {
			clock = b.Index()
		}
		Expect(exists(l, ctx, sumTime.Key())).To(BeFalse())
		Expect(retrievePlot(l, ctx, plot.Key).Channels.Y1).
			To(Equal([]channel.Key{clock}))
		var gotLog log.Log
		Expect(l.layer.Log.NewRetrieve().
			Where(log.MatchKeys(lg.Key)).
			Entry(&gotLog).
			Exec(ctx, l.node.DB)).To(Succeed())
		Expect(gotLog.Channels).To(HaveExactElements(HaveField("Channel", clock)))
		var gotTable table.Table
		Expect(l.layer.Table.NewRetrieve().
			Where(table.MatchKeys(tbl.Key)).
			Entry(&gotTable).
			Exec(ctx, l.node.DB)).To(Succeed())
		Expect(gotTable.Rows[0].Cells[0].Config.Variant).
			To(HaveField("Channel", clock))
		var gotSch schematic.Schematic
		Expect(l.layer.Schematic.NewRetrieve().
			Where(schematic.MatchKeys(sch.Key)).
			Entry(&gotSch).
			Exec(ctx, l.node.DB)).To(Succeed())
		Expect(gotSch.Nodes[0].Config.Variant).To(HaveField("Channel", clock))
		Expect(warnings(l, ctx)).To(BeEmpty())
	},
		Entry("when it has none", false),
		Entry("when it holds a channel at the top with the name", true),
	)

	DescribeTable("Should move the holders of the time channel of a calculation that "+
		"reads another one of channels in a nested folder", func(
		ctx SpecContext,
		inner, outer calculation.Key,
	) {
		plant := createFolder(ctx, "plant", nil)
		line := createFolder(ctx, "line", new(group.ResourceID(*plant)))
		a, b := storedIn(ctx, line, "a"), storedIn(ctx, line, "b")
		// The live channel has a clock that nothing stores, so a pick that sees no
		// clock for the sum takes it, and then the holders move nowhere.
		virtual(ctx, "live")
		sum, sumTime := calculated(
			ctx,
			"sum",
			"return plant.line.a + plant.line.b",
			nil,
		)
		total, totalTime := calculated(ctx, "total", "return sum + live", nil)
		plot := createPlot(ctx, sumTime.Key(), totalTime.Key())
		write(ctx, func(tx gorp.Tx) error {
			w := gorp.WrapWriter[calculation.Key, *calculation.Calculation](tx)
			for _, r := range []struct {
				output     channel.Key
				key        calculation.Key
				expression string
			}{
				{sum.Key(), inner, "return a + b"},
				{total.Key(), outer, "return sum + live"},
			} {
				c := calculationOf(ctx, old.node, old.layer.Calculation, r.output)
				if err := w.Delete(ctx, c.Key); err != nil {
					return err
				}
				if err := w.Set(ctx, &calculation.Calculation{
					Key:        r.key,
					Output:     r.output,
					Expression: r.expression,
				}); err != nil {
					return err
				}
			}
			return nil
		})

		l := upgrade(ctx, pathStep, primaryStep)

		read := calculationOf(ctx, l.node, l.layer.Calculation, sum.Key())
		Expect(read.Expression).To(Equal("return plant.line.a + plant.line.b"))
		Expect(read.Primary).To(HaveValue(BeElementOf(a.Key(), b.Key())))
		Expect(calculationOf(
			ctx,
			l.node,
			l.layer.Calculation,
			total.Key(),
		).Primary).To(HaveValue(Equal(sum.Key())))
		clock := a.Index()
		if *read.Primary == b.Key() {
			clock = b.Index()
		}
		Expect(retrievePlot(l, ctx, plot.Key).Channels.Y1).
			To(HaveEach(clock))
		Expect(exists(l, ctx, sumTime.Key())).To(BeFalse())
		Expect(exists(l, ctx, totalTime.Key())).To(BeFalse())
		Expect(warnings(l, ctx)).To(BeEmpty())
	},
		// The upgrade reads the calculations in the order of their keys.
		Entry("when the inner one has the lower key", firstKey, lastKey),
		Entry("when the outer one has the lower key", lastKey, firstKey),
	)

	It("Should pick a primary on a store that an earlier build left with none", func(
		ctx SpecContext,
	) {
		plant := createFolder(ctx, "plant", nil)
		a, b := storedIn(ctx, plant, "a"), storedIn(ctx, plant, "b")
		sum, _ := calculated(ctx, "sum", "return plant.a + plant.b", nil)
		c := calculationOf(ctx, old.node, old.layer.Calculation, sum.Key())
		c.Primary = nil
		write(ctx, func(tx gorp.Tx) error {
			return gorp.WrapWriter[calculation.Key, *calculation.Calculation](tx).
				Set(ctx, &c)
		})

		l := restart(ctx, func(applied []string) []string {
			// The earlier build ran the step under another name, before the paths.
			return append(
				lo.Without(applied, primaryStep),
				"v63_pick_calculation_primaries",
			)
		})

		Expect(calculationOf(
			ctx,
			l.node,
			l.layer.Calculation,
			sum.Key(),
		).Primary).To(HaveValue(BeElementOf(a.Key(), b.Key())))
	})

	It("Should pick the primary of an inner calculation first through one that keeps "+
		"its own", func(ctx SpecContext) {
		a := stored(ctx, "a")
		virtual(ctx, "live")
		inner, _ := calculated(ctx, "inner", "return a + live", nil)
		middle, _ := calculated(ctx, "middle", "return inner * 2", nil)
		outer, _ := calculated(ctx, "outer", "return middle + live", nil)
		write(ctx, func(tx gorp.Tx) error {
			w := gorp.WrapWriter[calculation.Key, *calculation.Calculation](tx)
			for output, key := range map[channel.Key]calculation.Key{
				inner.Key(): lastKey,
				outer.Key(): firstKey,
			} {
				c := calculationOf(ctx, old.node, old.layer.Calculation, output)
				if err := w.Delete(ctx, c.Key); err != nil {
					return err
				}
				c.Key, c.Primary = key, nil
				if err := w.Set(ctx, &c); err != nil {
					return err
				}
			}
			return nil
		})
		primaryOf := func(l core, output channel.Channel) *channel.Key {
			GinkgoHelper()
			return calculationOf(
				ctx,
				l.node,
				l.layer.Calculation,
				output.Key(),
			).Primary
		}
		Expect(primaryOf(old, middle)).To(HaveValue(Equal(inner.Key())))

		l := restart(ctx, func(applied []string) []string {
			return lo.Without(applied, primaryStep)
		})

		Expect(primaryOf(l, inner)).To(HaveValue(Equal(a.Key())))
		Expect(primaryOf(l, middle)).To(HaveValue(Equal(inner.Key())))
		Expect(primaryOf(l, outer)).To(HaveValue(Equal(middle.Key())))
	})

	It("Should move no holder of the time channel of a calculation with no "+
		"stored clock and list each holder", func(ctx SpecContext) {
		source := virtual(ctx, "source")
		primary := source.Key()
		fromVirtual, fromVirtualTime := calculated(
			ctx,
			"from_virtual",
			"return source * 2",
			&primary,
		)
		constant, constantTime := calculated(ctx, "constant", "return 2.0", nil)
		Expect(calculationOf(
			ctx,
			old.node,
			old.layer.Calculation,
			constant.Key(),
		).Primary).To(BeNil())
		plot := createPlot(ctx, fromVirtualTime.Key(), constantTime.Key())

		l := upgrade(ctx)

		Expect(exists(l, ctx, fromVirtualTime.Key())).To(BeFalse())
		Expect(exists(l, ctx, constantTime.Key())).To(BeFalse())
		Expect(retrieveChannel(l, ctx, fromVirtual.Key()).LocalIndex).To(BeZero())
		Expect(retrieveChannel(l, ctx, constant.Key()).LocalIndex).To(BeZero())
		Expect(retrievePlot(l, ctx, plot.Key).Channels.Y1).
			To(Equal([]channel.Key{fromVirtualTime.Key(), constantTime.Key()}))
		ws := warnings(l, ctx)
		Expect(ws).To(HaveLen(1))
		for _, name := range []string{"from_virtual_time", "constant_time"} {
			Expect(ws[0].Description).To(ContainSubstring(
				holder(resource.TypeLineplot, "plot", "channels", name),
			))
		}
	})

	It("Should change nothing on a store with no time channels", func(
		ctx SpecContext,
	) {
		temperature := stored(ctx, "temperature")
		primary := temperature.Key()
		var out channel.Channel
		write(ctx, func(tx gorp.Tx) error {
			c := calculation.Calculation{
				Expression: "return temperature * 1.8 + 32",
				Primary:    &primary,
			}
			outs, err := old.layer.Calculation.NewWriter(tx).CreateOutput(
				ctx,
				&c,
				channel.Channel{Name: "temp_f"},
			)
			if err != nil {
				return err
			}
			out = outs[0]
			return nil
		})
		plot := createPlot(ctx, out.Key())
		before := retrieveChannel(old, ctx, out.Key())

		l := upgrade(ctx)

		Expect(retrieveChannel(l, ctx, out.Key())).To(Equal(before))
		Expect(retrievePlot(l, ctx, plot.Key).Channels.Y1).
			To(Equal([]channel.Key{out.Key()}))
		Expect(warnings(l, ctx)).To(BeEmpty())
	})
})
