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
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution"
	"github.com/synnaxlabs/synnax/pkg/distribution/node"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/arc/drift"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/calculation/compiler"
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
		holdStep    = "v63_hold_quiet_arcs"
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
	// reopenAfter stops c and starts the Core again with the steps in undone as not
	// applied. The caller stops the new Core, as restart does.
	reopenAfter := func(ctx SpecContext, c core, undone ...string) core {
		GinkgoHelper()
		stop(ctx, c)
		return reopen(ctx, func(applied []string) []string {
			return lo.Without(applied, undone...)
		})
	}
	// upgrade starts the Core again with the steps in undone, and the migration, as not
	// applied.
	upgrade := func(ctx SpecContext, undone ...string) core {
		GinkgoHelper()
		return restart(ctx, func(applied []string) []string {
			Expect(applied).To(ContainElement(retireStep))
			return lo.Without(applied, append(undone, retireStep, holdStep)...)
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
	// record, which loses the channel named name that it holds through ref.
	holder := func(noun resource.Type, record, ref, name string) string {
		return string(noun) + " \"" + record + "\" (" + ref + ", `" + name + "`)"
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
		Expect(ch.Name).To(Equal(idx.Name))
		Expect(ch.DataType).To(Equal(telem.TimestampT))
		Expect(ch.Virtual).To(BeTrue())
		Expect(ch.IsIndex).To(BeFalse())
		Expect(ch.LocalIndex).To(BeZero())
		Expect(retrieveChannel(c, ctx, timed.Key()).LocalIndex).To(BeZero())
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
			func(s status.Status[any], _ int) bool { return s.Name == idx.Name },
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
				HaveField("CommandChannel", tempFTime.Key()),
			),
		))

		for _, use := range []string{
			"Arc \"source\" in input \"channel\" of a node of type \"on\"",
			"Arc \"sink\" in input \"channel\" of a node of type \"write\"",
			"schematic \"pid\" (nodes.config.command channel)",
			"task \"deployed\" (reads)",
			"task \"deployed\" (writes)",
		} {
			Expect(description).To(ContainSubstring(use))
		}
		for _, view := range []string{"lineplot", "log ", "nodes.config.channel"} {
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
	// createArcTasks creates two tasks of the Arc with key: first, which starts when
	// its Driver starts, and second, which does not.
	createArcTasks := func(ctx SpecContext, key arc.Key) {
		GinkgoHelper()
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
	}
	textSource := func(raw string) arc.Source {
		return arc.Source{Variant: arc.TextSource{
			Text: text.Text{Doc: text.Create(raw)},
		}}
	}
	const (
		hold = "func hold(t i64 ns) i64 ns {\n\treturn t\n}\n"
		// quiet opens a valve in a sequence that the time starts.
		quiet = "import time\nsequence main() {\n" +
			"\tstage press {\n\t\t1 -> valve\n\t\ttime.wait(duration=1s) => next\n\t}\n" +
			"\tstage end {\n\t\t0 -> valve\n\t}\n}\ntemp_f_time => main()\n"
	)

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
	// graphSource returns a graph that opens valve when a sample of trigger is above a
	// constant.
	graphSource := func(ctx SpecContext, trigger, valve string) arc.Source {
		GinkgoHelper()
		var channels []channel.Channel
		Expect(old.layer.Channel.NewRetrieve().
			Where(channel.MatchNames(trigger, valve)).
			Entries(&channels).
			Exec(ctx, old.node.DB)).To(Succeed())
		keys := lo.SliceToMap(channels, func(c channel.Channel) (string, float64) {
			return c.Name, float64(c.Key())
		})
		edge := func(key, source, target, param string) graph.Edge {
			return graph.Edge{
				Key:    key,
				Source: ir.Handle{Node: source, Param: ir.DefaultOutputParam},
				Target: ir.Handle{Node: target, Param: param},
				Kind:   ir.EdgeKindContinuous,
			}
		}
		return arc.Source{Variant: arc.GraphSource{Graph: graph.Graph{
			Functions: ir.Functions{{
				Key: "above",
				Inputs: arctypes.Params{
					{Name: "a", Type: arctypes.TimeStamp()},
					{Name: "b", Type: arctypes.I64()},
				},
				Outputs: arctypes.Params{{
					Name: ir.DefaultOutputParam,
					Type: arctypes.U8(),
				}},
				Body: ir.Body{Raw: "{ return u8(i64(a) > b) }"},
			}},
			Nodes: graph.Nodes{
				{Key: "on"}, {Key: "constant"}, {Key: "above"}, {Key: "write"},
			},
			Edges: graph.Edges{
				edge("a", "on", "above", "a"),
				edge("b", "constant", "above", "b"),
				edge("c", "above", "write", ir.DefaultInputParam),
			},
			Inputs: map[string]msgpack.EncodedJSON{
				"on":       {"type": "on", "channel": keys[trigger]},
				"constant": {"type": "constant", "value": float64(5)},
				"above":    {"type": "above"},
				"write":    {"type": "write", "channel": keys[valve]},
			},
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

	DescribeTable("Should name an Arc that uses only the time channel, with the tasks "+
		"that start it",
		func(ctx SpecContext, src arc.Source, named types.GomegaMatcher) {
			temperature := stored(ctx, "temperature")
			primary := temperature.Key()
			tempF, tempFTime := calculated(
				ctx,
				"temp_f",
				"return temperature",
				&primary,
			)
			createArcTasks(ctx, createOldArc(ctx, src))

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
		Entry("but not when it reads the calculated channel too",
			textSource("func low() u8 {\n\treturn u8(temp_f < 1)\n}\n"+
				"temp_f_time -> low()"),
			Not(ContainSubstring(wakes))),
	)

	// createValve creates the channel that the Arcs below open a valve with.
	createValve := func(ctx SpecContext) {
		GinkgoHelper()
		write(ctx, func(tx gorp.Tx) error {
			return old.layer.Channel.NewWriter(tx).Create(ctx, &channel.Channel{
				Name:     "valve",
				DataType: telem.Uint8T,
				Virtual:  true,
			})
		})
	}
	// starts returns whether each task of name first and second starts by itself, and
	// the description of each status that says that the upgrade stopped that.
	starts := func(c core, ctx SpecContext) (map[string]bool, []string) {
		GinkgoHelper()
		var tasks []task.Task
		Expect(c.layer.Task.NewRetrieve().Entries(&tasks).Exec(ctx, c.node.DB)).
			To(Succeed())
		out := map[string]bool{}
		for _, t := range tasks {
			if t.Name == "first" || t.Name == "second" {
				out[t.Name], _ = t.Config["auto_start"].(bool)
			}
		}
		var held []string
		for _, s := range told(c, ctx, "Not started after the upgrade") {
			Expect(s.Variant).To(Equal(status.VariantWarning))
			Expect(s.Name).To(Equal("first"))
			held = append(held, s.Description)
		}
		return out, held
	}
	DescribeTable("Should stop the auto start of an Arc that waits only for the time",
		func(ctx SpecContext, src arc.Source, holds bool) {
			temperature := stored(ctx, "temperature")
			stored(ctx, "pressure")
			primary := temperature.Key()
			tempF, _ := calculated(ctx, "temp_f", "return temperature", &primary)
			second := tempF.Key()
			calculated(ctx, "doubled", "return temp_f * 2", &second)
			createValve(ctx)
			createArcTasks(ctx, createOldArc(ctx, src))

			l := upgrade(ctx, timeStep)

			started, held := starts(l, ctx)
			Expect(started).To(Equal(map[string]bool{"first": !holds, "second": false}))
			if !holds {
				Expect(held).To(BeEmpty())
				return
			}
			Expect(held).To(Equal([]string{"This Arc waits only for `temp_f_time`. " +
				"The earlier version sent that channel only while something read " +
				"`temp_f`, so the Arc may not have acted. It now acts on every " +
				"sample. Check it, start it, and turn on auto start again."}))
		},
		Entry("when it reads nothing else",
			textSource(hold+"temp_f_time -> hold()"), true),
		Entry("when its function reads another channel",
			textSource("func low() u8 {\n\treturn u8(pressure < 1)\n}\n"+
				"temp_f_time -> low() -> valve"), true),
		Entry("when the time starts a sequence", textSource(quiet), true),
		Entry("when the time starts a sequence and a variable has a value",
			textSource("limit := 5\n"+quiet), true),
		Entry("when the part that waits uses the variable",
			textSource("limit := 5\nfunc low(t i64 ns, l i64) u8 {\n"+
				"\treturn u8(l < 1)\n}\ntemp_f_time -> low(l=limit) -> valve"), true),
		Entry("but not when a later stage reads the calculated channel",
			textSource(strings.Replace(
				quiet, "0 -> valve", "temp_f -> valve", 1,
			)), false),
		Entry("but not when its function reads the calculated channel",
			textSource("func low() u8 {\n\treturn u8(temp_f < 1)\n}\n"+
				"temp_f_time -> low() -> valve"), false),
		Entry("but not when it reads a calculation of the calculated channel",
			textSource("func low() u8 {\n\treturn u8(doubled < 1)\n}\n"+
				"temp_f_time -> low() -> valve"), false),
		Entry("but not when another channel triggers a part of it",
			textSource(hold+"temp_f_time -> hold()\npressure > 5 -> valve"), false),
		Entry("but not when a part starts with the program",
			textSource(hold+"temp_f_time -> hold()\n1 -> valve"), false),
		Entry("but not when a variable sets a channel at the start",
			textSource("open := 1\n"+hold+"temp_f_time -> hold()\nopen -> valve"),
			false),
		Entry("but not when it only writes the time",
			textSource("pressure_time -> temp_f_time"), false),
		Entry("but not when it does not compile",
			textSource("temp_f_time -> -> hold()"), false),
	)

	DescribeTable("Should stop the auto start of a graph that waits only for the time",
		func(ctx SpecContext, trigger string, holds bool) {
			temperature := stored(ctx, "temperature")
			stored(ctx, "pressure")
			primary := temperature.Key()
			calculated(ctx, "temp_f", "return temperature", &primary)
			createValve(ctx)
			createArcTasks(ctx, createOldArc(ctx, graphSource(ctx, trigger, "valve")))

			started, held := starts(upgrade(ctx, timeStep), ctx)

			Expect(started["first"]).To(Equal(!holds))
			Expect(held).To(HaveLen(lo.Ternary(holds, 1, 0)))
		},
		Entry("when only the time triggers it", "temp_f_time", true),
		Entry("but not when another channel does", "pressure_time", false),
	)

	DescribeTable("Should look at the other records that read the calculated channel",
		func(ctx SpecContext, name string, reads, holds bool) {
			temperature := stored(ctx, "temperature")
			primary := temperature.Key()
			tempF, _ := calculated(ctx, "temp_f", "return temperature", &primary)
			createArcTasks(ctx, createOldArc(ctx,
				textSource(hold+"temp_f_time -> hold()")))
			write(ctx, func(tx gorp.Tx) error {
				w := old.layer.Task.NewWriter(tx)
				if name == "arc" {
					other := createOldArc(ctx, textSource("temp_f -> temperature"))
					return w.Create(ctx, &task.Task{
						Name: "other",
						Type: "arc",
						Config: msgpack.EncodedJSON{
							"arc_key": other.String(), "auto_start": reads,
						},
					})
				}
				return w.Create(ctx, &task.Task{
					Name: "other",
					Type: "modbus_write",
					Config: msgpack.EncodedJSON{
						"auto_start": reads,
						"channels": []any{map[string]any{
							"type":    "coil",
							"key":     "coil",
							"channel": tempF.Key(),
						}},
					},
				})
			})

			started, held := starts(upgrade(ctx, timeStep), ctx)

			Expect(started["first"]).To(Equal(!holds))
			Expect(held).To(HaveLen(lo.Ternary(holds, 1, 0)))
		},
		Entry("an Arc that starts by itself", "arc", true, false),
		Entry("an Arc that a person starts", "arc", false, true),
		Entry("a task that starts by itself", "task", true, false),
		Entry("a task that a person starts", "task", false, true),
	)

	It("Should not hold an Arc again once a person turned on its auto start", func(
		ctx SpecContext,
	) {
		temperature := stored(ctx, "temperature")
		primary := temperature.Key()
		calculated(ctx, "temp_f", "return temperature", &primary)
		createArcTasks(ctx, createOldArc(ctx, textSource(hold+"temp_f_time -> hold()")))
		old = reopenAfter(ctx, old, timeStep, retireStep, holdStep)
		started, held := starts(old, ctx)
		Expect(started["first"]).To(BeFalse())
		Expect(held).To(HaveLen(1))

		old = reopenAfter(ctx, old)
		started, held = starts(old, ctx)
		Expect(started["first"]).To(BeFalse())
		Expect(held).To(HaveLen(1))

		var tasks []task.Task
		Expect(old.layer.Task.NewRetrieve().Entries(&tasks).Exec(ctx, old.node.DB)).
			To(Succeed())
		first, _ := lo.Find(tasks, func(t task.Task) bool { return t.Name == "first" })
		write(ctx, func(tx gorp.Tx) error {
			_, err := old.layer.Task.NewWriter(tx).Apply(ctx, first.Key,
				task.NewSetAction(task.SetPayload{
					Path: []string{"config", "auto_start"}, Value: true,
				}))
			return err
		})
		l := restart(ctx, func(applied []string) []string { return applied })
		started, _ = starts(l, ctx)
		Expect(started["first"]).To(BeTrue())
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
			&read,
		)
		setCalculation(ctx, stamp, func(c *calculation.Calculation) { c.Reads = nil })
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
			To(Equal([]channel.Key{temperature.Index()}))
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
			timed.Name = name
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
			"Hot side", "temp_f", "return time.of('Hot side.temp_f')"),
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
		output.LocalIndex = idx.LocalKey
		write(ctx, func(tx gorp.Tx) error {
			return gorp.WrapWriter[channel.Key, *channel.Channel](tx).
				Set(ctx, &output)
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
		createArcTasks(ctx, createOldArc(ctx, textSource(hold+"one_time -> hold()")))

		l := upgrade(ctx, timeStep)

		Expect(exists(l, ctx, oneTime.Key())).To(BeFalse())
		Expect(retrievePlot(l, ctx, plot.Key).Channels.Y1).
			To(Equal([]channel.Key{temperature.Index()}))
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

		Expect(retrieveChannel(l, ctx, oneTime.Key()).IsIndex).To(BeTrue())
		for _, ch := range []channel.Channel{one, uno} {
			Expect(retrieveChannel(l, ctx, ch.Key()).LocalIndex).To(BeZero())
		}
		ws := told(l, ctx, deletedMessage)
		Expect(ws).To(HaveLen(1))
		Expect(ws[0].Description).To(ContainSubstring(
			"The upgrade kept `one_time`, but the calculation no longer writes to it. " +
				"These use it: Arc \"automation\" at line 4, column 1, " +
				"task \"coils\" (channels.channel).",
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
				To(Equal([]channel.Key{temperature.Index()}))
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

		createOldArc(ctx, textSource(hold+"temp_f_time -> hold()"))

		l := upgrade(ctx, timeStep)

		Expect(exists(l, ctx, tempFTime.Key())).To(BeTrue())
		Expect(retrieveChannel(l, ctx, shared.Key()).Index()).
			To(Equal(tempFTime.Key()))
		Expect(retrieveChannel(l, ctx, tempF.Key()).LocalIndex).To(BeZero())
		Expect(retrievePlot(l, ctx, plot.Key).Channels.Y1).
			To(Equal([]channel.Key{tempFTime.Key()}))
		ws := told(l, ctx, deletedMessage)
		Expect(ws).To(HaveLen(1))
		Expect(ws[0].Description).To(ContainSubstring(
			"The upgrade kept `temp_f_time`, but the calculation no longer writes to " +
				"it. These use it: Arc \"automation\" at line 4, column 1, " +
				"channel \"shared\" (index), lineplot \"plot\" (channels).",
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
		Expect(told(l, ctx, deletedMessage)).To(BeEmpty())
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
		Expect(told(l, ctx, deletedMessage)).To(BeEmpty())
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
		Expect(told(l, ctx, deletedMessage)).To(BeEmpty())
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
		ws := told(l, ctx, deletedMessage)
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
		Expect(told(l, ctx, deletedMessage)).To(BeEmpty())
	})
})
