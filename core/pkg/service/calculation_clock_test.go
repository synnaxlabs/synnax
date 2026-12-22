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
	// restart stops the old Core, replaces the applied steps with what edit returns for
	// them, and starts the Core again.
	restart := func(ctx SpecContext, edit func([]string) []string) core {
		GinkgoHelper()
		stop(ctx, old)
		record := []byte("gorp.migration.Composition")
		b, closer := MustSucceed2(store.KV.Get(record))
		var applied []string
		Expect(json.Unmarshal(b, &applied)).To(Succeed())
		Expect(closer.Close()).To(Succeed())
		Expect(store.KV.Set(ctx, record, MustSucceed(json.Marshal(edit(applied))))).
			To(Succeed())
		c := start(ctx)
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
	// holder returns the text by which the warning names the record with key in table,
	// which holds the channel named name through ref.
	holder := func(table resource.Type, key gorp.Target, ref, name string) string {
		return string(table) + " " + key.Key + " (" + ref + ", `" + name + "`)"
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

		l := upgrade(ctx)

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
			To(HaveKeyWithValue("channel", BeNumerically("==", clock)))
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
		kept := ws[0].Description
		Expect(kept).To(ContainSubstring("These records keep the deleted channel: "))
		arcKey := gorp.NewTarget(string(resource.TypeArc), writeArc.Base().Key)
		Expect(kept).To(ContainSubstring(
			holder(resource.TypeArc, arcKey, "write_inputs", "temp_f_time"),
		))
		driftKey := gorp.NewTarget(arc.DriftTable, tsk.Key)
		for _, ref := range []string{"reads", "writes"} {
			Expect(kept).To(ContainSubstring(
				holder(arc.DriftTable, driftKey, ref, "temp_f_time"),
			))
		}
		// No retarget changes text, so each moved Arc read is listed for a check.
		Expect(kept).To(ContainSubstring(holder(
			resource.TypeArc,
			gorp.NewTarget(string(resource.TypeArc), readArc.Base().Key),
			"reads",
			"temp_f_time",
		)))
		schKey := gorp.NewTarget(string(resource.TypeSchematic), sch.Key)
		Expect(kept).To(ContainSubstring(
			string(resource.TypeSchematic) + " " + schKey.Key + " (",
		))
		Expect(kept).ToNot(ContainSubstring(
			gorp.NewTarget(string(resource.TypeLineplot), plot.Key).Key,
		))
		Expect(kept).ToNot(ContainSubstring(
			gorp.NewTarget(string(resource.TypeLog), lg.Key).Key,
		))
	})

	It("Should keep a time channel that a record refuses to lose and retire the "+
		"others", func(ctx SpecContext) {
		temperature := stored(ctx, "temperature")
		primary := temperature.Key()
		tempF, tempFTime := calculated(
			ctx,
			"temp_f",
			"return temperature * 1.8 + 32",
			&primary,
		)
		doubled, doubledTime := calculated(
			ctx,
			"doubled",
			"return temperature * 2",
			&primary,
		)
		plot := createPlot(ctx, doubledTime.Key())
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

		l := upgrade(ctx)

		Expect(retrieveChannel(l, ctx, tempFTime.Key()).IsIndex).To(BeTrue())
		Expect(retrieveChannel(l, ctx, tempF.Key()).LocalIndex).To(BeZero())
		Expect(exists(l, ctx, doubledTime.Key())).To(BeFalse())
		Expect(retrieveChannel(l, ctx, doubled.Key()).LocalIndex).To(BeZero())
		Expect(retrievePlot(l, ctx, plot.Key).Channels.Y1).
			To(Equal([]channel.Key{temperature.Index()}))
		ws := warnings(l, ctx)
		Expect(ws).To(HaveLen(1))
		Expect(ws[0].Description).To(ContainSubstring(
			"The upgrade kept `temp_f_time`, but the calculation no longer writes to " +
				"it. These records refuse its delete: ",
		))
		Expect(ws[0].Description).ToNot(ContainSubstring("also stay on"))
		table := sift.StreamConfig{}.CustomTypeName()
		Expect(ws[0].Description).To(ContainSubstring(holder(
			resource.Type(table),
			gorp.NewTarget(table, stream.Key),
			"channels",
			"temp_f_time",
		)))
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
				holder(
					resource.TypeChannel,
					gorp.NewTarget(string(resource.TypeChannel), shared.Key()),
					"index",
					"temp_f_time",
				) + ". These records also stay on `temp_f_time`: " +
				holder(
					resource.TypeLineplot,
					gorp.NewTarget(string(resource.TypeLineplot), plot.Key),
					"channels",
					"temp_f_time",
				) + ".",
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
		live := virtual(ctx, "live")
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
		plotKey := gorp.NewTarget(string(resource.TypeLineplot), plot.Key)
		for _, name := range []string{"from_virtual_time", "constant_time"} {
			Expect(ws[0].Description).To(ContainSubstring(
				holder(resource.TypeLineplot, plotKey, "channels", name),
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
