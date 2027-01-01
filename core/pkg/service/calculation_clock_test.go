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
	"encoding/json"
	"strings"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"github.com/samber/lo"
	"github.com/synnaxlabs/arc/graph"
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/text"
	arctypes "github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/arc/drift"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/calculation/compiler"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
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
		pathStep   = "v63_channel_paths"
		timeStep   = "v63_calculation_time_names"
		retireStep = "v63_retire_calculation_indexes"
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
			Handle:   name + "_time",
			DataType: telem.TimestampT,
			Group:    g,
		}
		data := channel.Channel{Handle: name, DataType: telem.Float32T, Group: g}
		write(ctx, func(tx gorp.Tx) error {
			w := old.layer.Channel.NewWriter(tx)
			if err := w.Create(ctx, &idx); err != nil {
				return err
			}
			if err := w.Create(ctx, &data); err != nil {
				return err
			}
			channeltestutil.StageIndexFacts(ctx, tx, idx.Key(), data.Key())
			return nil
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
			Handle:   name + "_time",
			DataType: telem.TimestampT,
			Virtual:  true,
			RawKey:   channel.FreeKey,
		}
		ch := channel.Channel{
			Handle:   name,
			DataType: telem.Float32T,
			Virtual:  true,
			RawKey:   channel.FreeKey,
		}
		write(ctx, func(tx gorp.Tx) error {
			w := old.layer.Channel.NewWriter(tx)
			if err := w.Create(ctx, &idx); err != nil {
				return err
			}
			if err := w.Create(ctx, &ch); err != nil {
				return err
			}
			channeltestutil.StageIndexFacts(ctx, tx, idx.Key(), ch.Key())
			return nil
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
			Handle:   name + "_time",
			DataType: telem.Float32T,
			Virtual:  true,
			RawKey:   channel.FreeKey,
		}
		write(ctx, func(tx gorp.Tx) error {
			c := calculation.Calculation{Expression: expression, Primary: primary}
			outs, err := old.layer.Calculation.NewWriter(tx).CreateOutput(
				ctx,
				&c,
				channel.Channel{Handle: name},
			)
			if err != nil {
				return err
			}
			out = outs[0]
			if err = old.layer.Channel.NewWriter(tx).Create(ctx, &idx); err != nil {
				return err
			}
			idx.DataType = telem.TimestampT
			channeltestutil.StageIndexFacts(ctx, tx, idx.Key(), out.Key())
			return gorp.WrapWriter[channel.Key, *channel.Channel](tx).Set(ctx, &idx)
		})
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
	// indexOf returns the index that c holds for the channel k: 0 for none.
	indexOf := func(c core, ctx SpecContext, k channel.Key) channel.Key {
		GinkgoHelper()
		return MustSucceed(
			channel.IndexFactsOf(ctx, c.node.DB, channel.Keys{k}),
		)[k].Index
	}
	// holder returns the text by which the warning names the record of type noun named
	// record, which loses the channel named name that it holds through ref.
	holder := func(t resource.Type, record, ref, name string) string {
		return resource.Noun(t) + " \"" + record + "\" (" + ref + ", `" + name + "`)"
	}
	const (
		deletedMessage = "Retired the time channels of calculated channels"
		keptMessage    = "Kept as a calculated channel"
		placeMessage   = "Uses a deleted time channel"
		streamMessage  = "Stopped sending a time channel"
	)
	// told returns the statuses that the upgrade wrote with message.
	told := func(c core, ctx SpecContext, message string) []status.Status[any] {
		GinkgoHelper()
		var statuses []status.Status[any]
		Expect(c.layer.Status.NewRetrieve[any]().
			Entries(&statuses).
			Exec(ctx, c.node.DB)).To(Succeed())
		return lo.Filter(statuses, func(s status.Status[any], _ int) bool {
			return s.Message == message
		})
	}
	const (
		wakes = "These do not read it, so they can act more often now: "
		acts  = " Each now acts on every sample, also when another statement calls " +
			"the same function."
		differs = " Its times can differ from the times in the earlier version."
	)
	// expectCalculated asserts that the old time channel idx is now the calculation
	// expression of the times of timed, and returns the description that says so. The
	// status is a warning only when it names a record that can act more often.
	expectCalculated := func(
		c core,
		ctx SpecContext,
		idx, timed channel.Channel,
		expression string,
	) string {
		GinkgoHelper()
		ch := retrieveChannel(c, ctx, idx.Key())
		Expect(ch.Handle).To(Equal(idx.Handle))
		Expect(ch.DataType).To(Equal(telem.TimestampT))
		Expect(ch.Virtual).To(BeTrue())
		Expect(indexOf(c, ctx, idx.Key())).To(BeZero())
		Expect(indexOf(c, ctx, timed.Key())).To(BeZero())
		calc := calculationOf(ctx, c.node, c.layer.Calculation, idx.Key())
		Expect(calc.Expression).To(Equal(expression))
		Expect(calc.Reads).To(Equal([]channel.Key{timed.Key()}))
		Expect(calc.Primary).To(BeNil())
		Expect(calc.Operations).To(BeEmpty())
		clocks := MustSucceed(
			c.layer.Calculation.Clocks(ctx, c.node.DB, channel.Keys(calc.Reads)),
		)
		MustSucceed(compiler.Compile(ctx, c.node.DB, compiler.Config{
			ChannelService: c.layer.Channel,
			Channel:        ch,
			Calculation:    calc,
			Clocks:         clocks,
		}))
		infos := lo.Filter(
			told(c, ctx, keptMessage),
			func(s status.Status[any], _ int) bool { return s.Name == idx.Handle },
		)
		Expect(infos).To(HaveLen(1))
		description, variant := infos[0].Description, status.VariantInfo
		if strings.Contains(description, wakes) {
			variant = status.VariantWarning
		}
		Expect(infos[0].Variant).To(Equal(variant))
		Expect(description).
			To(ContainSubstring("the calculated channel `" + expression + "`"))
		return description
	}

	It("Should move the views of a time channel in use onto the index of the primary "+
		"input, and keep the channel as a calculation for every other holder", func(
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
		var gauge schematic.GaugeNodeConfig
		gauge.SetDefaults()
		gauge.TargetChannel = tempFTime.Key()
		var button schematic.ButtonNodeConfig
		button.SetDefaults()
		button.CommandChannel = tempFTime.Key()
		sch := schematic.Schematic{
			Key:     uuid.New(),
			Name:    "pid",
			Project: &proj.Key,
			Nodes: []schematic.Node{
				{Key: "value", Config: schematic.NodeConfig{Variant: value}},
				{Key: "gauge", Config: schematic.NodeConfig{Variant: gauge}},
				{Key: "button", Config: schematic.NodeConfig{Variant: button}},
			},
		}
		var toggle table.SwitchCellConfig
		toggle.SetDefaults()
		toggle.StateChannel, toggle.CommandChannel = tempFTime.Key(), tempFTime.Key()
		tbl := defaults.Fill(table.Table{
			Name:    "heaters",
			Project: &proj.Key,
			Columns: []table.Column{{Key: "col", Size: 72}},
			Rows: []table.Row{{Key: "row", Size: 36, Cells: []table.Cell{
				{Key: "switch", Config: table.CellConfig{Variant: toggle}},
			}}},
		})
		write(ctx, func(tx gorp.Tx) error {
			if err := old.layer.Log.NewWriter(tx).Create(ctx, &lg); err != nil {
				return err
			}
			if err := old.layer.Table.NewWriter(tx).Create(ctx, &tbl); err != nil {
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

		clock := indexOf(l, ctx, temperature.Key())
		description := expectCalculated(
			l,
			ctx,
			tempFTime,
			tempF,
			"return time.of(temp_f)",
		)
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
				HaveField("TargetChannel", clock),
			),
			HaveField(
				"Config.Variant",
				HaveField("CommandChannel", tempFTime.Key()),
			),
		))
		var gotTbl table.Table
		Expect(l.layer.Table.NewRetrieve().
			Where(table.MatchKeys(tbl.Key)).
			Entry(&gotTbl).
			Exec(ctx, l.node.DB)).To(Succeed())
		Expect(gotTbl.Rows[0].Cells).To(HaveExactElements(
			HaveField("Config.Variant", And(
				HaveField("StateChannel", clock),
				HaveField("CommandChannel", tempFTime.Key()),
			)),
		))

		for _, use := range []string{
			"Arc \"source\" in input \"channel\" of a node of type \"on\"",
			"Arc \"sink\" in input \"channel\" of a node of type \"write\"",
			"schematic \"pid\" (nodes.config.command channel)",
			"table \"heaters\" (rows.cells.config.command channel)",
			"task \"deployed\" (reads, writes)",
		} {
			Expect(description).To(ContainSubstring(use))
		}
		for _, view := range []string{
			"line plot",
			"log ",
			"nodes.config.channel",
			"nodes.config.target channel",
			"rows.cells.config.state channel",
		} {
			Expect(description).ToNot(ContainSubstring(view))
		}
		Expect(description).ToNot(ContainSubstring("Its times can differ"))
		Expect(told(l, ctx, deletedMessage)).To(BeEmpty())
		Expect(told(l, ctx, placeMessage)).To(BeEmpty())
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
	// createArcTasks creates two tasks of the Arc with key: starts, which starts when
	// its Driver starts, and second, which does not.
	createArcTasks := func(ctx SpecContext, key arc.Key, starts string) {
		GinkgoHelper()
		write(ctx, func(tx gorp.Tx) error {
			w := old.layer.Task.NewWriter(tx)
			for _, name := range []string{starts, "second"} {
				if err := w.Create(ctx, &task.Task{
					Name: name,
					Type: "arc",
					Config: msgpack.EncodedJSON{
						"arc_key":    key.String(),
						"auto_start": name == starts,
					},
				}); err != nil {
					return err
				}
			}
			return nil
		})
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

	DescribeTable("Should keep a time channel that only the text of an Arc names",
		func(ctx SpecContext, src arc.Source, timed, at string) {
			temperature := stored(ctx, "temperature")
			stored(ctx, "pressure")
			primary := temperature.Key()
			outputs, times := map[string]channel.Channel{}, map[string]channel.Channel{}
			for name, expression := range map[string]string{
				"temp_f":  "return temperature * 1.8 + 32",
				"sum":     "return temperature + pressure",
				"average": "return temperature",
			} {
				outputs[name], times[name] = calculated(ctx, name, expression, &primary)
			}
			setCalculation(ctx, outputs["average"], func(c *calculation.Calculation) {
				c.Operations = []calculation.Operation{{
					Variant: calculation.AvgOperation{
						Window: calculation.Window{Duration: new(telem.Second)},
					},
				}}
			})
			second := outputs["temp_f"].Key()
			outputs["doubled"], times["doubled"] = calculated(
				ctx,
				"doubled",
				"return temp_f * 2",
				&second,
			)
			// A v0.62 store holds no reads of a calculation.
			for _, out := range outputs {
				setCalculation(ctx, out, func(c *calculation.Calculation) {
					c.Reads = nil
				})
			}
			key := createOldArc(ctx, src)
			before := textOf(old, ctx, key)

			l := upgrade(ctx, timeStep)

			Expect(textOf(l, ctx, key)).To(Equal(before))
			Expect(expectCalculated(
				l,
				ctx,
				times[timed],
				outputs[timed],
				"return time.of("+timed+")",
			)).To(SatisfyAll(
				ContainSubstring("because these use it: Arc \"automation\" "+at),
				HaveSuffix(" An earlier version sent these times only while something "+
					"read `"+timed+"`. "+wakes+"Arc \"automation\" "+
					strings.TrimSuffix(at, differs)+acts),
			))
			for name, idx := range times {
				Expect(exists(l, ctx, idx.Key())).To(Equal(name == timed), name)
			}
			Expect(told(l, ctx, deletedMessage)).To(BeEmpty())
			Expect(told(l, ctx, placeMessage)).To(BeEmpty())
		},
		Entry(
			"that reads it",
			textSource(hold+"temp_f_time -> hold()"),
			"temp_f",
			"at line 4, column 1.",
		),
		Entry(
			"for a calculation of another one",
			textSource(hold+"doubled_time -> hold()"),
			"doubled",
			"at line 4, column 1.",
		),
		Entry(
			"for a calculation of two channels",
			textSource(hold+"sum_time -> hold()"),
			"sum",
			"at line 4, column 1."+differs,
		),
		Entry(
			"for an average",
			textSource(hold+"average_time -> hold()"),
			"average",
			"at line 4, column 1.",
		),
		Entry(
			"that writes it",
			textSource("temperature_time -> temp_f_time"),
			"temp_f",
			"at line 1, column 21.",
		),
		Entry(
			"that does not parse",
			textSource("temp_f_time -> -> hold()"),
			"temp_f",
			"at line 1, column 1.",
		),
		Entry(
			"in the body of a graph function",
			bodySource("{ return i64(temp_f_time) }"),
			"temp_f",
			"at line 1, column 14 of function \"stamp\".",
		),
	)

	DescribeTable("Should name an Arc that can act more often, with the tasks that "+
		"start it",
		func(ctx SpecContext, src arc.Source, named types.GomegaMatcher) {
			temperature := stored(ctx, "temperature")
			primary := temperature.Key()
			tempF, tempFTime := calculated(
				ctx,
				"temp_f",
				"return temperature",
				&primary,
			)
			createArcTasks(ctx, createOldArc(ctx, src), "first")

			l := upgrade(ctx, timeStep)

			Expect(
				expectCalculated(l, ctx, tempFTime, tempF, "return time.of(temp_f)"),
			).
				To(named)
		},
		Entry("when it reads no other channel",
			textSource(hold+"temp_f_time -> hold()"),
			HaveSuffix(wakes+"Arc \"automation\" at line 4, column 1 (started by "+
				"`first`)."+acts)),
		Entry("when it reads another channel",
			textSource("func low() u8 {\n\treturn u8(temperature < 1)\n}\n"+
				"temp_f_time -> low()"),
			HaveSuffix(wakes+"Arc \"automation\" at line 4, column 1 (started by "+
				"`first`)."+acts)),
	)

	It("Should not warn of an Arc that reads the calculated channel too", func(
		ctx SpecContext,
	) {
		temperature := stored(ctx, "temperature")
		primary := temperature.Key()
		tempF, tempFTime := calculated(ctx, "temp_f", "return temperature", &primary)
		createArcTasks(
			ctx,
			createOldArc(
				ctx,
				textSource("func low() u8 {\n\treturn u8(temp_f < 1)\n}\n"+
					"temp_f_time -> low()"),
			),
			"first",
		)

		l := upgrade(ctx, timeStep)

		Expect(expectCalculated(l, ctx, tempFTime, tempF, "return time.of(temp_f)")).
			To(HaveSuffix("because these use it: Arc \"automation\" at line 4, " +
				"column 1."))
	})

	It("Should not name an Arc as what starts it", func(ctx SpecContext) {
		temperature := stored(ctx, "temperature")
		primary := temperature.Key()
		tempF, tempFTime := calculated(ctx, "temp_f", "return temperature", &primary)
		// An Arc gives its task its own name.
		createArcTasks(
			ctx,
			createOldArc(ctx, textSource(hold+"temp_f_time -> hold()")),
			"automation",
		)

		l := upgrade(ctx, timeStep)

		Expect(expectCalculated(l, ctx, tempFTime, tempF, "return time.of(temp_f)")).
			To(HaveSuffix(wakes + "Arc \"automation\" at line 4, column 1 (starts by " +
				"itself)." + acts))
	})

	It("Should name a task that uses only the time channel", func(ctx SpecContext) {
		temperature := stored(ctx, "temperature")
		primary := temperature.Key()
		tempF, tempFTime := calculated(ctx, "temp_f", "return temperature", &primary)
		write(ctx, func(tx gorp.Tx) error {
			return old.layer.Task.NewWriter(tx).Create(ctx, &task.Task{
				Name: "coils",
				Type: "modbus_write",
				Config: msgpack.EncodedJSON{"channels": []any{map[string]any{
					"type":    "coil",
					"key":     "coil",
					"channel": tempFTime.Key(),
				}}},
			})
		})

		l := upgrade(ctx, timeStep)

		Expect(expectCalculated(l, ctx, tempFTime, tempF, "return time.of(temp_f)")).
			To(HaveSuffix(wakes + "task \"coils\"." + acts))
	})

	It("Should keep a time channel that a calculation reads", func(ctx SpecContext) {
		temperature := stored(ctx, "temperature")
		primary := temperature.Key()
		tempF, tempFTime := calculated(
			ctx,
			"temp_f",
			"return temperature * 1.8 + 32",
			&primary,
		)
		read := tempFTime.Key()
		stamp, stampTime := calculated(
			ctx,
			"stamp",
			"return i64(temp_f_time) + i64(temp_f)",
			nil,
		)
		// A v0.62 Core took a time channel as the primary input.
		setCalculation(ctx, stamp, func(c *calculation.Calculation) {
			c.Primary, c.Reads = &read, nil
		})
		plot := createPlot(ctx, stampTime.Key())

		l := upgrade(ctx, timeStep)

		c := calculationOf(ctx, l.node, l.layer.Calculation, stamp.Key())
		Expect(c.Expression).To(Equal("return i64(temp_f_time) + i64(temp_f)"))
		Expect(expectCalculated(
			l,
			ctx,
			tempFTime,
			tempF,
			"return time.of(temp_f)",
		)).To(ContainSubstring("Calculated channel \"stamp\" at line 1, column 12"))
		// The chain of timing reads passes through the kept channel.
		Expect(retrievePlot(l, ctx, plot.Key).Channels.Y1).
			To(Equal([]channel.Key{indexOf(l, ctx, temperature.Key())}))
		Expect(exists(l, ctx, stampTime.Key())).To(BeFalse())
	})

	It("Should keep the time channels of a calculation and of one that reads it", func(
		ctx SpecContext,
	) {
		temperature := stored(ctx, "temperature")
		primary := temperature.Key()
		tempF, tempFTime := calculated(ctx, "temp_f", "return temperature", &primary)
		read := tempF.Key()
		doubled, doubledTime := calculated(ctx, "doubled", "return temp_f * 2", &read)
		createOldArc(ctx, textSource(
			hold+"temp_f_time -> hold()\ndoubled_time -> hold()",
		))

		l := upgrade(ctx, timeStep)

		expectCalculated(l, ctx, tempFTime, tempF, "return time.of(temp_f)")
		expectCalculated(l, ctx, doubledTime, doubled, "return time.of(doubled)")
		Expect(l.layer.Calculation.Inputs(ctx, l.node.DB, channel.Keys{
			doubledTime.Key(),
		})).To(ConsistOf(doubled.Key(), tempF.Key(), temperature.Key()))
	})

	It("Should keep a time channel that resets another calculation", func(
		ctx SpecContext,
	) {
		temperature := stored(ctx, "temperature")
		primary := temperature.Key()
		tempF, tempFTime := calculated(ctx, "temp_f", "return temperature", &primary)
		average, _ := calculated(ctx, "average", "return temperature", &primary)
		setCalculation(ctx, average, func(c *calculation.Calculation) {
			c.Operations = []calculation.Operation{{Variant: calculation.AvgOperation{
				Window: calculation.Window{Reset: new(tempFTime.Key())},
			}}}
		})

		l := upgrade(ctx, timeStep)

		expectCalculated(l, ctx, tempFTime, tempF, "return time.of(temp_f)")
		c := calculationOf(ctx, l.node, l.layer.Calculation, average.Key())
		Expect(c.Operations).To(HaveExactElements(HaveField(
			"Variant",
			HaveField("Window.Reset", HaveValue(Equal(tempFTime.Key()))),
		)))
	})

	It("Should keep a time channel that only a schematic button writes", func(
		ctx SpecContext,
	) {
		temperature := stored(ctx, "temperature")
		primary := temperature.Key()
		tempF, tempFTime := calculated(ctx, "temp_f", "return temperature", &primary)
		var button schematic.ButtonNodeConfig
		button.SetDefaults()
		button.CommandChannel = tempFTime.Key()
		sch := schematic.Schematic{
			Name:    "pid",
			Project: &proj.Key,
			Nodes: []schematic.Node{
				{Key: "button", Config: schematic.NodeConfig{Variant: button}},
			},
		}
		write(ctx, func(tx gorp.Tx) error {
			return old.layer.Schematic.NewWriter(tx).Create(ctx, &sch)
		})

		l := upgrade(ctx, timeStep)

		expectCalculated(l, ctx, tempFTime, tempF, "return time.of(temp_f)")
		var got schematic.Schematic
		Expect(l.layer.Schematic.NewRetrieve().
			Where(schematic.MatchKeys(sch.Key)).
			Entry(&got).
			Exec(ctx, l.node.DB)).To(Succeed())
		Expect(got.Nodes[0].Config.Variant).
			To(HaveField("CommandChannel", tempFTime.Key()))
	})

	DescribeTable("Should write the path of the calculated channel as Arc reads it",
		func(ctx SpecContext, folder, name, expression string) {
			temperature := stored(ctx, "temperature")
			primary := temperature.Key()
			timed, idx := calculated(ctx, "temp_f", "return temperature", &primary)
			timed.Handle = name
			if folder != "" {
				timed.Group = createFolder(ctx, folder, nil)
			}
			write(ctx, func(tx gorp.Tx) error {
				return gorp.WrapWriter[channel.Key, *channel.Channel](tx).
					Set(ctx, &timed)
			})
			createOldArc(ctx, textSource(hold+"temp_f_time -> hold()"))

			l := upgrade(ctx, timeStep, pathStep)

			expectCalculated(l, ctx, idx, timed, expression)
		},
		Entry("in a folder", "plant", "temp_f", "return time.of(plant.temp_f)"),
		Entry("with a keyword", "", "stage", "return time.of('stage')"),
		Entry("in a folder with a space",
			"Hot side", "temp_f", "return time.of(hot_side.temp_f)"),
		Entry("with the name of a module", "", "time", "return time.of('time')"),
		Entry("in a folder with the name of a module",
			"math", "temp_f", "return time.of('math.temp_f')"),
	)

	It("Should leave a plot on a kept time channel when the calculation has no "+
		"stored clock", func(ctx SpecContext) {
		source := virtual(ctx, "source")
		primary := source.Key()
		doubled, doubledTime := calculated(
			ctx,
			"doubled",
			"return source * 2",
			&primary,
		)
		plot := createPlot(ctx, doubledTime.Key())
		createOldArc(ctx, textSource(hold+"doubled_time -> hold()"))

		l := upgrade(ctx, timeStep)

		expectCalculated(l, ctx, doubledTime, doubled, "return time.of(doubled)")
		Expect(retrievePlot(l, ctx, plot.Key).Channels.Y1).
			To(Equal([]channel.Key{doubledTime.Key()}))
	})

	It("Should finish on a calculation that reads its own time channel", func(
		ctx SpecContext,
	) {
		temperature := stored(ctx, "temperature")
		primary := temperature.Key()
		tempF, tempFTime := calculated(ctx, "temp_f", "return temperature", &primary)
		setCalculation(ctx, tempF, func(c *calculation.Calculation) {
			c.Expression, c.Reads = "return temperature + f32(temp_f_time)", nil
		})

		l := upgrade(ctx, timeStep)

		expectCalculated(l, ctx, tempFTime, tempF, "return time.of(temp_f)")
	})

	// share makes the time channel idx also time output, as a v0.62 Core did after a
	// rename let two calculations take one name for it.
	share := func(ctx SpecContext, output, idx channel.Channel) {
		GinkgoHelper()
		write(ctx, func(tx gorp.Tx) error {
			channeltestutil.StageIndexFacts(ctx, tx, idx.Key(), output.Key())
			return nil
		})
	}

	It("Should delete a time channel of two calculations and report each use", func(
		ctx SpecContext,
	) {
		temperature := stored(ctx, "temperature")
		primary := temperature.Key()
		_, oneTime := calculated(ctx, "one", "return temperature", &primary)
		uno, _ := calculated(ctx, "uno", "return temperature * 2", &primary)
		share(ctx, uno, oneTime)
		plot := createPlot(ctx, oneTime.Key())
		createArcTasks(
			ctx,
			createOldArc(ctx, textSource(hold+"one_time -> hold()")),
			"first",
		)

		l := upgrade(ctx, timeStep)

		Expect(exists(l, ctx, oneTime.Key())).To(BeFalse())
		// No one calculation has its times, so an import moves nothing onto one.
		Expect(channel.RetiredClocks(ctx, l.node.DB)).ToNot(HaveKey(oneTime.Key()))
		Expect(retrievePlot(l, ctx, plot.Key).Channels.Y1).
			To(Equal([]channel.Key{indexOf(l, ctx, temperature.Key())}))
		Expect(told(l, ctx, keptMessage)).To(BeEmpty())
		ws := told(l, ctx, placeMessage)
		Expect(ws).To(HaveLen(1))
		Expect(ws[0].Name).To(Equal("automation"))
		Expect(ws[0].Variant).To(Equal(status.VariantWarning))
		Expect(ws[0].Description).To(SatisfyAll(
			HavePrefix("Arc \"automation\" uses `one_time` at line 4, column 1."),
			ContainSubstring("These tasks start it without a person: `first`."),
			ContainSubstring("To act on each new value, use "),
			ContainSubstring("`one`"),
			ContainSubstring("`uno`"),
			ContainSubstring("sample of the input, use `temperature_time`."),
		))
	})

	It("Should keep the index of two calculations that a task refuses to lose", func(
		ctx SpecContext,
	) {
		temperature := stored(ctx, "temperature")
		primary := temperature.Key()
		one, oneTime := calculated(ctx, "one", "return temperature", &primary)
		uno, _ := calculated(ctx, "uno", "return temperature * 2", &primary)
		share(ctx, uno, oneTime)
		createOldArc(ctx, textSource(hold+"one_time -> hold()"))
		write(ctx, func(tx gorp.Tx) error {
			return old.layer.Task.NewWriter(tx).Create(ctx, &task.Task{
				Name: "coils",
				Type: "modbus_write",
				Config: msgpack.EncodedJSON{"channels": []any{map[string]any{
					"type":    "coil",
					"key":     "coil",
					"channel": oneTime.Key(),
				}}},
			})
		})

		l := upgrade(ctx, timeStep)

		Expect(indexOf(l, ctx, oneTime.Key())).To(Equal(oneTime.Key()))
		for _, ch := range []channel.Channel{one, uno} {
			Expect(indexOf(l, ctx, ch.Key())).To(BeZero())
		}
		ws := told(l, ctx, deletedMessage)
		Expect(ws).To(HaveLen(1))
		Expect(ws[0].Description).To(ContainSubstring(
			"The upgrade kept `one_time`, but the calculation no longer writes to it. " +
				"These use it: Arc \"automation\" at line 4, column 1, " +
				"task \"coils\" (channels.channel).",
		))
	})

	It("Should name a task once that holds a kept index in two places", func(
		ctx SpecContext,
	) {
		temperature := stored(ctx, "temperature")
		primary := temperature.Key()
		_, oneTime := calculated(ctx, "one", "return temperature", &primary)
		uno, _ := calculated(ctx, "uno", "return temperature * 2", &primary)
		share(ctx, uno, oneTime)
		write(ctx, func(tx gorp.Tx) error {
			return old.layer.Task.NewWriter(tx).Create(ctx, &task.Task{
				Name: "valves",
				Type: "ethercat_write",
				Config: msgpack.EncodedJSON{"channels": []any{map[string]any{
					"type":          "unresolved",
					"key":           "valve",
					"pdo":           "Output",
					"cmd_channel":   oneTime.Key(),
					"state_channel": oneTime.Key(),
				}}},
			})
		})

		l := upgrade(ctx, timeStep)

		ws := told(l, ctx, deletedMessage)
		Expect(ws).To(HaveLen(1))
		Expect(ws[0].Description).To(ContainSubstring(
			"These use it: task \"valves\" (channels.cmd channel, " +
				"channels.state channel).",
		))
	})

	It("Should take each time channel out of a Sift stream and keep the stream", func(
		ctx SpecContext,
	) {
		temperature := stored(ctx, "temperature")
		primary := temperature.Key()
		_, tempFTime := calculated(ctx, "temp_f", "return temperature", &primary)
		doubled, doubledTime := calculated(
			ctx,
			"doubled",
			"return temperature * 2",
			&primary,
		)
		plot := createPlot(ctx, tempFTime.Key(), doubledTime.Key())
		streamOf := func(name string, channels ...any) task.Task {
			GinkgoHelper()
			t := task.Task{
				Name:   name,
				Type:   sift.StreamTaskType,
				Config: msgpack.EncodedJSON{"asset": "rig", "channels": channels},
			}
			write(ctx, func(tx gorp.Tx) error {
				return old.layer.Task.NewWriter(tx).Create(ctx, &t)
			})
			return t
		}
		emptied := streamOf(
			"emptied",
			float64(tempFTime.Key()),
			float64(doubledTime.Key()),
		)
		partial := streamOf(
			"partial",
			float64(temperature.Key()),
			float64(tempFTime.Key()),
		)
		createOldArc(ctx, textSource(hold+"doubled_time -> hold()"))
		check := func(c core) {
			GinkgoHelper()
			Expect(exists(c, ctx, tempFTime.Key())).To(BeFalse())
			expectCalculated(c, ctx, doubledTime, doubled, "return time.of(doubled)")
			Expect(retrievePlot(c, ctx, plot.Key).Channels.Y1).
				To(Equal([]channel.Key{indexOf(c, ctx, temperature.Key())}))
			sent := func(t task.Task) any {
				GinkgoHelper()
				return MustSucceed(
					c.layer.Sift.Stream.Read(ctx, c.node.DB, t.Key),
				)["channels"]
			}
			Expect(sent(emptied)).To(BeEmpty())
			Expect(sent(partial)).
				To(HaveExactElements(BeNumerically("==", temperature.Key())))
			ws := told(c, ctx, streamMessage)
			Expect(ws).To(HaveLen(3))
			Expect(ws).To(HaveEach(HaveField("Variant", status.VariantWarning)))
			Expect(ws).To(ContainElement(HaveField(
				"Description",
				ContainSubstring("took `temp_f_time` out of the channels that "+
					"task \"partial\" sends"),
			)))
			Expect(told(c, ctx, deletedMessage)).To(BeEmpty())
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
			Handle:   "shared",
			DataType: telem.Float32T,
			Virtual:  true,
			RawKey:   channel.FreeKey,
		}
		write(ctx, func(tx gorp.Tx) error {
			if err := old.layer.Channel.NewWriter(tx).Create(ctx, &shared); err != nil {
				return err
			}
			channeltestutil.StageIndexFacts(
				ctx, tx, tempFTime.Key(), tempF.Key(), shared.Key(),
			)
			return nil
		})
		plot := createPlot(ctx, tempFTime.Key())

		createOldArc(ctx, textSource(hold+"temp_f_time -> hold()"))

		l := upgrade(ctx, timeStep)

		Expect(exists(l, ctx, tempFTime.Key())).To(BeTrue())
		Expect(indexOf(l, ctx, shared.Key())).To(Equal(tempFTime.Key()))
		Expect(indexOf(l, ctx, tempF.Key())).To(BeZero())
		Expect(retrievePlot(l, ctx, plot.Key).Channels.Y1).
			To(Equal([]channel.Key{tempFTime.Key()}))
		ws := told(l, ctx, deletedMessage)
		Expect(ws).To(HaveLen(1))
		Expect(ws[0].Description).To(ContainSubstring(
			"The upgrade kept `temp_f_time`, but the calculation no longer writes to " +
				"it. These use it: Arc \"automation\" at line 4, column 1, " +
				"channel \"shared\" (index), line plot \"plot\" (channels).",
		))
	})

	DescribeTable("Should move the holders of the time channel of a calculation of "+
		"several inputs to the index of one, and give its output a clock of its own",
		func(ctx SpecContext, expression, want string) {
			virtual(ctx, "live")
			inputs := map[string]channel.Channel{"empty": stored(ctx, "empty")}
			other := stored(ctx, "other").Key()
			calculated(ctx, "derived", "return other * 2", &other)
			for name, spans := range map[string][]telem.TimeSpan{
				// slow was the fastest one before its newest samples.
				"slow": {telem.Millisecond, telem.Second},
				"fast": {100 * telem.Millisecond},
			} {
				ch := stored(ctx, name)
				inputs[name] = ch
				stamps := make([]telem.TimeStamp, 1, 1+17*len(spans))
				stamps[0] = telem.SecondTS
				for _, span := range spans {
					for range 17 {
						stamps = append(stamps, stamps[len(stamps)-1].Add(span))
					}
				}
				// A v0.62 Core stored the samples on the clock of their index.
				index, key := uint32(indexOf(old, ctx, ch.Key())), uint32(ch.Key())
				keys := []cesium.ChannelKey{index, key}
				w := MustSucceed(store.TS.OpenWriter(ctx, cesium.WriterConfig{
					Channels: keys,
					Types: map[cesium.ChannelKey]telem.DataType{
						index: telem.TimestampT,
						key:   telem.Float32T,
					},
					Clock: index,
					Start: stamps[0],
				}))
				MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
					telem.NewSeriesV(stamps...),
					telem.MakeSeries(telem.Float32T, len(stamps)),
				}), nil))
				MustSucceed2(w.Commit(ctx, nil))
				Expect(w.Close(ctx)).To(Succeed())
			}
			out, outTime := calculated(ctx, "out", expression, nil)
			plot := createPlot(ctx, outTime.Key())

			l := upgrade(ctx)

			Expect(retrievePlot(l, ctx, plot.Key).Channels.Y1).
				To(Equal([]channel.Key{indexOf(l, ctx, inputs[want].Key())}))
			Expect(exists(l, ctx, outTime.Key())).To(BeFalse())
			Expect(calculationOf(
				ctx,
				l.node,
				l.layer.Calculation,
				out.Key(),
			).Primary).To(BeNil())
			Expect(MustSucceed(l.layer.Calculation.Clocks(
				ctx,
				l.node.DB,
				channel.Keys{out.Key()},
			))).To(Equal(map[channel.Key]channel.Key{
				out.Key(): compiler.OwnClock(out.Key()),
			}))
			Expect(told(l, ctx, deletedMessage)).To(BeEmpty())
		},
		Entry("the fastest one", "return slow + fast", "fast"),
		Entry("the stored one when none has data", "return live + empty", "empty"),
		Entry("the stored one when none has data, after a calculated one",
			"return derived + empty", "empty"),
	)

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
			To(Equal([]channel.Key{indexOf(l, ctx, temperature.Key())}))
		Expect(exists(l, ctx, doubledTime.Key())).To(BeFalse())
		Expect(indexOf(l, ctx, doubled.Key())).To(BeZero())
		Expect(indexOf(l, ctx, tempF.Key())).To(BeZero())
		Expect(told(l, ctx, deletedMessage)).To(BeEmpty())
	})

	It("Should move the holders of the time channel of a calculation of channels in "+
		"a folder", func(ctx SpecContext) {
		plant := createFolder(ctx, "plant", nil)
		a := storedIn(ctx, plant, "a")
		storedIn(ctx, plant, "b")
		sum, sumTime := calculated(ctx, "sum", "return plant.a + plant.b", nil)
		c := calculationOf(ctx, old.node, old.layer.Calculation, sum.Key())
		c.Expression, c.Reads = "return a + b", nil
		plot := createPlot(ctx, sumTime.Key())
		lg := defaults.Fill(log.Log{
			Name:     "log",
			Project:  &proj.Key,
			Channels: []log.ChannelEntry{{Channel: sumTime.Key()}},
		})
		tbl := defaults.Fill(table.Table{
			Name:    "table",
			Project: &proj.Key,
			Columns: []table.Column{{Key: "c0", Size: 80}},
			Rows: []table.Row{{Key: "r0", Size: 30, Cells: []table.Cell{{
				Key: "cell",
				Config: defaults.Fill(table.CellConfig{
					Variant: table.ReadoutCellConfig{Channel: sumTime.Key()},
				}),
			}}}},
		})
		sch := schematic.Schematic{
			Name:    "pid",
			Project: &proj.Key,
			Nodes:   []schematic.Node{readoutNode(sumTime.Key())},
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

		l := upgrade(ctx, pathStep)

		c = calculationOf(ctx, l.node, l.layer.Calculation, sum.Key())
		Expect(c.Expression).To(Equal("return plant.a + plant.b"))
		Expect(c.Primary).To(BeNil())
		// With no stored sample, the first input of the text gives the clock.
		clock := indexOf(l, ctx, a.Key())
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
		Expect(told(l, ctx, deletedMessage)).To(BeEmpty())
	})

	DescribeTable("Should move the holders of the time channel of a calculation that "+
		"reads another one of channels in a nested folder", func(
		ctx SpecContext,
		inner, outer calculation.Key,
	) {
		plant := createFolder(ctx, "plant", nil)
		line := createFolder(ctx, "line", new(group.ResourceID(*plant)))
		a := storedIn(ctx, line, "a")
		storedIn(ctx, line, "b")
		// The live channel has a clock that nothing stores, so the holders move only
		// through the sum.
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

		l := upgrade(ctx, pathStep)

		read := calculationOf(ctx, l.node, l.layer.Calculation, sum.Key())
		Expect(read.Expression).To(Equal("return plant.line.a + plant.line.b"))
		Expect(retrievePlot(l, ctx, plot.Key).Channels.Y1).
			To(HaveEach(indexOf(l, ctx, a.Key())))
		Expect(exists(l, ctx, sumTime.Key())).To(BeFalse())
		Expect(exists(l, ctx, totalTime.Key())).To(BeFalse())
		Expect(told(l, ctx, deletedMessage)).To(BeEmpty())
	},
		// The upgrade reads the calculations in the order of their keys.
		Entry("when the inner one has the lower key", firstKey, lastKey),
		Entry("when the outer one has the lower key", lastKey, firstKey),
	)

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
		Expect(indexOf(l, ctx, fromVirtual.Key())).To(BeZero())
		Expect(indexOf(l, ctx, constant.Key())).To(BeZero())
		Expect(retrievePlot(l, ctx, plot.Key).Channels.Y1).
			To(Equal([]channel.Key{fromVirtualTime.Key(), constantTime.Key()}))
		ws := told(l, ctx, deletedMessage)
		Expect(ws).To(HaveLen(1))
		for _, name := range []string{"from_virtual_time", "constant_time"} {
			Expect(ws[0].Description).To(ContainSubstring(
				holder(resource.TypeLineplot, "plot", "channels", name),
			))
		}
	})

	DescribeTable("Should keep the time channel of a calculation that does not compile",
		func(ctx SpecContext, expression string) {
			temperature := stored(ctx, "temperature")
			primary := temperature.Key()
			tempF, tempFTime := calculated(
				ctx,
				"temp_f",
				"return temperature",
				&primary,
			)
			setCalculation(ctx, tempF, func(c *calculation.Calculation) {
				c.Expression, c.Reads = expression, nil
			})
			key := createOldArc(ctx, textSource(hold+"temp_f_time -> hold()"))
			before := textOf(old, ctx, key)

			l := upgrade(ctx, timeStep)

			Expect(textOf(l, ctx, key)).To(Equal(before))
			Expect(calculationOf(ctx, l.node, l.layer.Calculation, tempF.Key()).
				Expression).To(Equal(expression))
			expectCalculated(l, ctx, tempFTime, tempF, "return time.of(temp_f)")
		},
		Entry("because it does not parse", "return temperature +* 2"),
		Entry("because it reads a deleted channel", "return gone * 2"),
		Entry("because its types do not fit", "return temperature + \"a\""),
	)

	It("Should change nothing at the second start after the upgrade", func(
		ctx SpecContext,
	) {
		temperature := stored(ctx, "temperature")
		primary := temperature.Key()
		tempF, tempFTime := calculated(ctx, "temp_f", "return temperature", &primary)
		read := tempF.Key()
		doubled, doubledTime := calculated(ctx, "doubled", "return temp_f * 2", &read)
		createOldArc(ctx, textSource(
			hold+"temp_f_time -> hold()\ndoubled_time -> hold()",
		))
		stop(ctx, old)
		first := reopen(ctx, func(applied []string) []string {
			return lo.Without(applied, timeStep, retireStep)
		})
		expectCalculated(first, ctx, tempFTime, tempF, "return time.of(temp_f)")
		expectCalculated(first, ctx, doubledTime, doubled, "return time.of(doubled)")
		before := calculationOf(
			ctx,
			first.node,
			first.layer.Calculation,
			doubledTime.Key(),
		)
		channels := retrieveChannel(first, ctx, doubledTime.Key())
		statuses := told(first, ctx, keptMessage)
		stop(ctx, first)

		second := start(ctx)
		DeferCleanup(func(ctx SpecContext) { stop(ctx, second) })

		expectCalculated(second, ctx, tempFTime, tempF, "return time.of(temp_f)")
		expectCalculated(second, ctx, doubledTime, doubled, "return time.of(doubled)")
		Expect(
			calculationOf(
				ctx,
				second.node,
				second.layer.Calculation,
				doubledTime.Key(),
			),
		).
			To(Equal(before))
		Expect(retrieveChannel(second, ctx, doubledTime.Key())).To(Equal(channels))
		Expect(told(second, ctx, keptMessage)).To(ConsistOf(statuses))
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
				channel.Channel{Handle: "temp_f"},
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
		Expect(told(l, ctx, deletedMessage)).To(BeEmpty())
	})
})
