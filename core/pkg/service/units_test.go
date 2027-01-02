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
	"encoding/json/v2"
	"fmt"
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	. "github.com/synnaxlabs/synnax/pkg/service/actions/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	channelv1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	. "github.com/synnaxlabs/synnax/pkg/service/imex/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/lineplot"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/schematic"
	"github.com/synnaxlabs/synnax/pkg/service/table"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/x/defaults"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/spatial"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// unitsSet returns the units that each batch of rec sets, in order. unitOf returns
// false for an action that sets none. It leaves out a batch with no unit, such as the
// one of a
// heal, which sends the whole record with its new channels.
func unitsSet[K comparable, A any](
	rec *Recorder[K, A],
	unitOf func(A) (any, bool),
) [][]any {
	var batches [][]any
	for _, batch := range rec.Snapshot() {
		units := lo.FilterMap(batch.Actions, func(a A, _ int) (any, bool) {
			return unitOf(a)
		})
		if len(units) > 0 {
			batches = append(batches, units)
		}
	}
	return batches
}

var _ = Describe("Units on screens", func() {
	var (
		node testutil.Node
		l    *service.Layer
		key  channel.Key
		name string
		// command is the channel that each control sends to.
		command channel.Key
		sch     schematic.Schematic
		tbl     table.Table
		plot    lineplot.LinePlot
	)
	const redline = `{"bands":[{"key":"high","threshold":800,"color":"#ff0000"}]}`
	// nodes returns a readout with a redline, a setpoint, and a pump that sends its
	// rate, each with a number of the channel in unit.
	nodes := func(unit string) []schematic.Node {
		GinkgoHelper()
		var s schematic.Schematic
		Expect(json.Unmarshal([]byte(fmt.Sprintf(`{"nodes":[
			{"key":"readout","config":{
				"variant":"readout","channel":%[1]d,"units":%[2]q,"redline":%[3]s
			}},
			{"key":"setpoint","config":{
				"variant":"setpoint","command_channel":%[4]d,"units":%[2]q
			}},
			{"key":"pump","config":{
				"variant":"symbol",
				"spec":{"type":"builtin","name":"pump"},
				"states":[{
					"key":"rate",
					"source":{"type":"channel","command":%[4]d,"key":%[1]d},
					"bounds":{"lower":0,"upper":800},
					"units":%[2]q
				}]
			}}
		]}`, key, unit, redline, command)), &s)).To(Succeed())
		return s.Nodes
	}
	// cells returns a readout with a redline and a setpoint, as nodes does.
	cells := func(unit string) []table.Row {
		GinkgoHelper()
		var t table.Table
		Expect(json.Unmarshal([]byte(fmt.Sprintf(
			`{"rows":[{"key":"r","size":30,"cells":[
			{"key":"readout","config":{
				"variant":"readout","channel":%[1]d,"units":%[2]q,"redline":%[3]s
			}},
			{"key":"setpoint","config":{
				"variant":"setpoint","command_channel":%[4]d,"units":%[2]q
			}}
		]}]}`, key, unit, redline, command,
		)), &t)).To(Succeed())
		return t.Rows
	}
	inTx := func(ctx context.Context, f func(tx gorp.Tx) error) {
		GinkgoHelper()
		Expect(node.DB.WithTx(ctx, f)).To(Succeed())
	}
	// pick gives each number on the schematic and the table a unit, as a person does.
	pick := func(ctx context.Context, unit string) {
		GinkgoHelper()
		inTx(ctx, func(tx gorp.Tx) error {
			set := func(path ...string) schematic.Action {
				return schematic.NewSetAction(schematic.SetPayload{
					Path:  append([]string{"nodes"}, append(path, "units")...),
					Value: unit,
				})
			}
			if _, err := l.Schematic.NewWriter(tx).Apply(ctx, sch.Key,
				set("readout", "config"),
				set("setpoint", "config"),
				set("pump", "config", "states", "rate"),
			); err != nil {
				return err
			}
			cell := func(key string) table.Action {
				return table.NewSetAction(table.SetPayload{
					Path:  []string{"rows", "r", "cells", key, "config", "units"},
					Value: unit,
				})
			}
			_, err := l.Table.NewWriter(tx).
				Apply(ctx, tbl.Key, cell("readout"), cell("setpoint"))
			return err
		})
	}
	setAxisUnits := func(ctx context.Context, unit string) {
		GinkgoHelper()
		inTx(ctx, func(tx gorp.Tx) error {
			_, err := l.LinePlot.NewWriter(tx).Apply(ctx, plot.Key,
				lineplot.NewSetAxisUnitsAction(lineplot.SetAxisUnitsPayload{
					Key: lineplot.AxisKeyY1, Units: unit,
				}),
			)
			return err
		})
	}
	BeforeEach(func(ctx SpecContext) {
		node = testutil.NewNode(ctx)
		l = MustSucceed(layer.Open(ctx, node))
		DeferCleanup(func(ctx SpecContext) { Expect(l.Close(ctx)).To(Succeed()) })
		ch := channel.Channel{Name: UniqueChannelName(), DataType: telem.Float64T}
		Create(ctx, node.DB, l.Channel, &ch)
		key, command, name = ch.Key(), ch.Key(), ch.Name
		proj := project.Project{Name: "Stand"}
		sch = schematic.Schematic{Name: "stand", Nodes: nodes("bar")}
		tbl = defaults.Fill(table.Table{
			Name:    "stand",
			Columns: []table.Column{{Key: "a", Size: 80}, {Key: "b", Size: 80}},
			Rows:    cells("bar"),
		})
		plot = defaults.Fill(lineplot.LinePlot{
			Name:     "stand",
			Channels: lineplot.Channels{Y1: []channel.Key{key}},
			Rules: []lineplot.Rule{{
				Key: "limit", Axis: lineplot.AxisKeyY1, LineWidth: 1, Position: 750,
			}},
		})
		plot.Axes.Y1.Bounds = &spatial.ClosedBounds{Lower: 0, Upper: 800}
		plot.Axes.Y1.ManualBounds = lineplot.ManualBounds{Upper: true}
		inTx(ctx, func(tx gorp.Tx) error {
			if err := l.Project.NewWriter(tx).Create(ctx, &proj); err != nil {
				return err
			}
			sch.Project, tbl.Project, plot.Project = &proj.Key, &proj.Key, &proj.Key
			if err := l.Schematic.NewWriter(tx).Create(ctx, &sch); err != nil {
				return err
			}
			if err := l.Table.NewWriter(tx).Create(ctx, &tbl); err != nil {
				return err
			}
			return l.LinePlot.NewWriter(tx).Create(ctx, &plot)
		})
	})
	// expectScreens expects each number on the schematic and the table to be in unit,
	// with the redline, the range, and the command channel that it had.
	expectScreens := func(ctx context.Context, unit string) {
		GinkgoHelper()
		var (
			s schematic.Schematic
			t table.Table
		)
		Expect(l.Schematic.NewRetrieve().
			Where(schematic.MatchKeys(sch.Key)).
			Entry(&s).
			Exec(ctx, node.DB)).To(Succeed())
		Expect(l.Table.NewRetrieve().
			Where(table.MatchKeys(tbl.Key)).
			Entry(&t).
			Exec(ctx, node.DB)).To(Succeed())
		// JSON holds an absent list, as nodes gives it, and an empty one the same way.
		Expect(MustSucceed(json.Marshal(s.Nodes))).
			To(MatchJSON(MustSucceed(json.Marshal(nodes(unit)))))
		Expect(MustSucceed(json.Marshal(t.Rows))).
			To(MatchJSON(MustSucceed(json.Marshal(cells(unit)))))
	}
	storedPlot := func(ctx context.Context) lineplot.LinePlot {
		GinkgoHelper()
		var p lineplot.LinePlot
		Expect(l.LinePlot.NewRetrieve().
			Where(lineplot.MatchKeys(plot.Key)).
			Entry(&p).
			Exec(ctx, node.DB)).To(Succeed())
		return p
	}
	// expectAxis expects the plot to change only in the unit of its axis.
	expectAxis := func(ctx context.Context, unit string) {
		GinkgoHelper()
		expected := plot
		expected.Axes.Y1.Units = unit
		Expect(storedPlot(ctx)).To(Equal(expected))
	}
	units := func(ctx context.Context) map[channel.Key]string {
		GinkgoHelper()
		var ch channel.Channel
		Expect(l.Channel.NewRetrieve().
			Where(channel.MatchKeys(key)).
			Entry(&ch).
			Exec(ctx, node.DB)).To(Succeed())
		if _, text := channel.UnitOf(ch, nil); text != "" {
			return map[channel.Key]string{key: text}
		}
		return nil
	}
	dispatchIn := func(
		ctx context.Context,
		tx gorp.Tx,
		acts ...channel.Action,
	) error {
		_, err := l.Tree.Dispatch(ctx, tx, "label", key, nil, acts...)
		return err
	}
	dispatch := func(ctx context.Context, acts ...channel.Action) error {
		return node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return dispatchIn(ctx, tx, acts...)
		})
	}
	label := func(text string) channel.Action {
		return channel.NewLabelUnitAction(
			channel.LabelUnitPayload{Key: channel.UnlabeledUnit, Unit: text},
		)
	}
	set := func(text string) channel.Action {
		return channel.NewSetUnitAction(channel.SetUnitPayload{Unit: text})
	}
	setPSI := set("psi")

	DescribeTable("Should keep each number when its channel gets its first unit",
		func(ctx SpecContext, act channel.Action, unit string) {
			Expect(dispatch(ctx, act)).To(Succeed())
			expectScreens(ctx, unit)
			expectAxis(ctx, unit)
		},
		Entry("from a set", setPSI, "psi"),
		Entry("from a label", label("psi"), "psi"),
		Entry("of another quantity than the screens name", label("V"), "V"),
		Entry("that Synnax does not know", label("widgets"), "widgets"),
	)

	DescribeTable("Should keep the numbers of files with no typed unit",
		func(ctx SpecContext, before, after []channel.Action, unit string) {
			if len(before) > 0 {
				Expect(dispatch(ctx, before...)).To(Succeed())
			}
			pick(ctx, "")
			setAxisUnits(ctx, "")
			ids := []resource.ID{
				schematic.ResourceID(sch.Key),
				table.ResourceID(tbl.Key),
				lineplot.ResourceID(plot.Key),
			}
			files := make([]imex.Envelope, len(ids))
			for i, id := range ids {
				files[i] = WireRoundTrip(MustSucceed(l.ImEx.Export(ctx, node.DB, id)))
			}
			if len(after) > 0 {
				Expect(dispatch(ctx, after...)).To(Succeed())
			}
			inTx(ctx, func(tx gorp.Tx) error {
				for i, file := range files {
					var err error
					if ids[i], err = l.ImEx.Import(ctx, tx, file, imex.ImportOptions{
						Parent:        project.ResourceID(*sch.Project),
						RenameIfTaken: true,
					}); err != nil {
						return err
					}
				}
				return nil
			})
			sch.Key = MustSucceed(uuid.Parse(ids[0].Key))
			tbl.Key = MustSucceed(uuid.Parse(ids[1].Key))
			expectScreens(ctx, unit)
			var p lineplot.LinePlot
			Expect(l.LinePlot.NewRetrieve().
				Where(lineplot.MatchKeys(MustSucceed(uuid.Parse(ids[2].Key)))).
				Entry(&p).
				Exec(ctx, node.DB)).To(Succeed())
			Expect(p.Axes.Y1.Units).To(Equal(unit))
			Expect(p.Rules).To(Equal(plot.Rules))
		},
		Entry("from before the channel moved",
			[]channel.Action{setPSI}, []channel.Action{set("bar")}, "psi"),
		Entry("from before the channel had a unit",
			nil, []channel.Action{setPSI, set("bar")}, "psi"),
		Entry("from between two moves",
			[]channel.Action{setPSI, set("bar")}, []channel.Action{set("kPa")}, "bar"),
		Entry("from after the channel moved",
			[]channel.Action{setPSI, set("bar")}, nil, "bar"),
		Entry("of a channel with no unit", nil, nil, ""),
	)

	It("Should keep each number when a writer names the first unit", func(
		ctx SpecContext,
	) {
		w := MustSucceed(l.Framer.OpenWriter(ctx, framer.WriterConfig{
			ControlSubject: testSubject,
			Keys:           channel.Keys{key},
			Units:          map[channel.Key]string{key: "psi"},
			Start:          telem.SecondTS,
		}))
		Expect(w.Close()).To(Succeed())
		Expect(units(ctx)).To(Equal(map[channel.Key]string{key: "psi"}))
		expectScreens(ctx, "psi")
	})

	It("Should change the screens as derived writes of the change", func(
		ctx SpecContext,
	) {
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			if err := dispatchIn(ctx, tx, setPSI); err != nil {
				return err
			}
			change := func(table string, derived bool) OmegaMatcher {
				return SatisfyAll(
					HaveField("Record.Table", table),
					HaveField("Derived", derived),
				)
			}
			Expect(gorp.ChangesOf(tx)).To(HaveExactElements(
				change("channel", false),
				change("schematic", true),
				change("table", true),
				change("lineplot", true),
			))
			return nil
		})).To(Succeed())
	})

	DescribeTable("Should keep what each program does when its channel gets", func(
		ctx SpecContext,
		before []channel.Action,
		act channel.Action,
		unit channel.UnitKey,
	) {
		if len(before) > 0 {
			Expect(dispatch(ctx, before...)).To(Succeed())
		}
		a := arc.Arc{Variant: arc.AutomationArc{Base: arc.Base{
			Name: "over",
			Source: arc.Source{Variant: arc.TextSource{Text: text.Text{
				Raw: name + " > 50psi -> over_out",
			}}},
		}}}
		calc := calculation.Calculation{Expression: "return " + name + " + 50psi"}
		inTx(ctx, func(tx gorp.Tx) error {
			if err := l.Channel.NewWriter(tx).Create(ctx, &channel.Channel{
				Name: "over_out", DataType: telem.BooleanT, Virtual: true,
			}); err != nil {
				return err
			}
			if err := l.Arc.NewWriter(tx).Create(ctx, &a); err != nil {
				return err
			}
			_, err := l.Calculation.NewWriter(tx).
				CreateOutput(ctx, &calc, channel.Channel{Name: "over_calculated"})
			return err
		})
		automation := func() arc.Base {
			GinkgoHelper()
			var stored arc.Arc
			Expect(l.Arc.NewRetrieve().
				Where(arc.MatchKeys(a.Base().Key)).
				Entry(&stored).
				Exec(ctx, node.DB)).To(Succeed())
			return stored.Base()
		}
		// hash is the one that marks a running automation as out of date.
		hash := func() string {
			GinkgoHelper()
			compiled := MustSucceed(l.Arc.CompileProgram(ctx, a.Base().Key))
			return MustSucceed(arc.HashProgram(*compiled.Program))
		}
		// The Core stores the channels that a program reads a moment after a save.
		StartRun(l.Arc.Run)
		Eventually(func() []channel.Key { return automation().Reads }).
			WithTimeout(10 * time.Second).
			Should(ConsistOf(key))
		old := hash()
		Expect(dispatch(ctx, act)).To(Succeed())
		kept := []channel.UnitUse{{Channel: key, Unit: unit}}
		Expect(automation().Units).To(Equal(kept))
		Expect(hash()).To(Equal(old))
		Expect(l.Calculation.NewRetrieve().
			Where(calculation.MatchKeys(calc.Key)).
			Entry(&calc).
			Exec(ctx, node.DB)).To(Succeed())
		Expect(calc.Units).To(Equal(kept))
	},
		Entry("its first unit", nil, label("K"), channel.UnitKey(telem.UnknownUnit)),
		Entry("another unit", []channel.Action{label("psi")}, set("bar"),
			channel.UnlabeledUnit),
		Entry("a unit of another quantity", []channel.Action{label("psi")}, set("V"),
			channel.UnlabeledUnit),
	)

	DescribeTable("Should keep each number when its channel gets another unit",
		func(ctx SpecContext, picked, expected string, acts ...channel.Action) {
			Expect(dispatch(ctx, label("psi"))).To(Succeed())
			setAxisUnits(ctx, picked)
			Expect(dispatch(ctx, acts...)).To(Succeed())
			expectScreens(ctx, expected)
			expectAxis(ctx, expected)
		},
		Entry("that converts", "psi", "psi", set("bar")),
		Entry("on a plot that names no unit", "", "psi", set("bar")),
		Entry("of another quantity", "psi", "psi", set("V")),
		Entry("and then none", "psi", "psi", set("bar"), set("")),
		Entry("and the old one back", "", "psi", set("bar"), set("psi")),
		Entry("after a corrected label in one change", "psi", "kPa",
			label("kPa"), set("bar")),
	)

	It("Should change neither the channel nor the screens when the change fails", func(
		ctx SpecContext,
	) {
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			if err := dispatchIn(ctx, tx, setPSI); err != nil {
				return err
			}
			return errors.New("the commit failed")
		})).To(MatchError("the commit failed"))
		Expect(units(ctx)).To(BeEmpty())
		expectScreens(ctx, "bar")
	})

	It("Should keep each number, limit, and command when a label is corrected", func(
		ctx SpecContext,
	) {
		Expect(dispatch(ctx, label("psi"))).To(Succeed())
		Expect(dispatch(ctx, label("kPa"))).To(Succeed())
		expectScreens(ctx, "kPa")
		expectAxis(ctx, "kPa")
	})

	It("Should keep a unit that converts the numbers when a label is corrected", func(
		ctx SpecContext,
	) {
		Expect(dispatch(ctx, label("psi"))).To(Succeed())
		pick(ctx, "bar")
		setAxisUnits(ctx, "bar")
		Expect(dispatch(ctx, label("kPa"))).To(Succeed())
		expectScreens(ctx, "bar")
		expectAxis(ctx, "bar")
	})

	It("Should keep each number through a label that a person takes back", func(
		ctx SpecContext,
	) {
		Expect(dispatch(ctx, label("psi"))).To(Succeed())
		By("Undoing the label")
		Expect(dispatch(ctx, label(""))).To(Succeed())
		expectScreens(ctx, "psi")
		expectAxis(ctx, "")
		By("Labeling the channel with its real unit")
		Expect(dispatch(ctx, label("kPa"))).To(Succeed())
		expectScreens(ctx, "kPa")
		expectAxis(ctx, "kPa")
	})

	DescribeTable("Should change the plot as a derived write of",
		func(ctx SpecContext, picked string, act channel.Action) {
			Expect(dispatch(ctx, label("psi"))).To(Succeed())
			setAxisUnits(ctx, picked)
			inTx(ctx, func(tx gorp.Tx) error {
				if err := dispatchIn(ctx, tx, act); err != nil {
					return err
				}
				Expect(gorp.ChangesOf(tx)).To(ContainElement(SatisfyAll(
					HaveField("Record.Table", "lineplot"),
					HaveField("Derived", true),
				)))
				return nil
			})
		},
		Entry("a corrected label", "psi", label("kPa")),
		Entry("a move to another unit", "", set("bar")),
	)

	DescribeTable("Should keep each number when a channel with a unit takes the path "+
		"of a deleted one",
		func(ctx SpecContext, before, expected, axis string) {
			if before != "" {
				Expect(dispatch(ctx, label(before))).To(Succeed())
			}
			if expected == "bar" {
				pick(ctx, "bar")
			}
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return l.Channel.NewWriter(tx).Delete(ctx, key, false)
			})).To(Succeed())
			Expect(l.Channel.TombstonesOf(ctx, node.DB, key)).To(HaveLen(1))
			ch := channel.Channel{
				Name:     name,
				DataType: telem.Float64T,
				Units:    map[channel.UnitKey]string{channel.UnlabeledUnit: "psi"},
			}
			Create(ctx, node.DB, l.Channel, &ch)
			// No heal moves a command to a channel that no person picked.
			key = ch.Key()
			expectScreens(ctx, expected)
			p := storedPlot(ctx)
			Expect(p.Channels.Y1).To(Equal([]channel.Key{key}))
			Expect(p.Axes.Y1.Units).To(Equal(axis))
		},
		Entry("that never had a unit", "", "psi", "psi"),
		Entry("whose number a typed unit converted", "kPa", "bar", "kPa"),
		Entry("whose number showed in its own unit", "kPa", "kPa", "kPa"),
	)

	It("Should change each screen once when two channels are made again", func(
		ctx SpecContext,
	) {
		Expect(dispatch(ctx, label("psi"))).To(Succeed())
		channelIn := func(name, unit string) channel.Channel {
			return channel.Channel{
				Name:     name,
				DataType: telem.Float64T,
				Units:    map[channel.UnitKey]string{channel.UnlabeledUnit: unit},
			}
		}
		inBar := channelIn(UniqueChannelName(), "bar")
		Create(ctx, node.DB, l.Channel, &inBar)
		readouts := fmt.Sprintf(`[
			{"key":"a","config":{"variant":"readout","channel":%d}},
			{"key":"b","config":{"variant":"readout","channel":%d}}
		]`, inBar.Key(), key)
		Expect(json.Unmarshal(
			fmt.Appendf(nil, `{"nodes":%s}`, readouts), &sch,
		)).To(Succeed())
		Expect(json.Unmarshal(fmt.Appendf(
			nil, `{"rows":[{"key":"r","size":30,"cells":%s}]}`, readouts,
		), &tbl)).To(Succeed())
		// The first channel of an axis gives it its unit, not the one that is older.
		plot.Channels = lineplot.Channels{
			Y1: []channel.Key{inBar.Key(), key}, Y2: []channel.Key{key},
		}
		plot.Axes.Y2.ManualBounds = lineplot.ManualBounds{Upper: true}
		sch.Key, tbl.Key, plot.Key = uuid.New(), uuid.New(), uuid.New()
		sch.Name, tbl.Name, plot.Name = "two", "two", "two"
		sch.Handle, tbl.Handle, plot.Handle = "", "", ""
		inTx(ctx, func(tx gorp.Tx) error {
			if err := l.Schematic.NewWriter(tx).Create(ctx, &sch); err != nil {
				return err
			}
			if err := l.Table.NewWriter(tx).Create(ctx, &tbl); err != nil {
				return err
			}
			return l.LinePlot.NewWriter(tx).Create(ctx, &plot)
		})
		var (
			schematics Recorder[schematic.Key, schematic.Action]
			tables     Recorder[table.Key, table.Action]
			plots      Recorder[lineplot.Key, lineplot.Action]
		)
		DeferCleanup(l.Schematic.OnAction(schematics.Record))
		DeferCleanup(l.Table.OnAction(tables.Record))
		DeferCleanup(l.LinePlot.OnAction(plots.Record))
		inTx(ctx, func(tx gorp.Tx) error {
			w := l.Channel.NewWriter(tx)
			for _, k := range []channel.Key{inBar.Key(), key} {
				if err := w.Delete(ctx, k, false); err != nil {
					return err
				}
			}
			return w.CreateMany(ctx, &[]channel.Channel{
				channelIn(inBar.Name, "kPa"), channelIn(name, "kPa"),
			})
		})
		once := Equal([][]any{{"bar", "psi"}})
		Expect(unitsSet(&schematics, func(a schematic.Action) (any, bool) {
			if a.Set == nil {
				return nil, false
			}
			return a.Set.Value, true
		})).To(once)
		Expect(unitsSet(&tables, func(a table.Action) (any, bool) {
			if a.Set == nil {
				return nil, false
			}
			return a.Set.Value, true
		})).To(once)
		Expect(unitsSet(&plots, func(a lineplot.Action) (any, bool) {
			if a.SetAxisUnits == nil {
				return nil, false
			}
			return a.SetAxisUnits.Units, true
		})).To(once)
	})

	It("Should keep the unit of each program when a channel in another unit takes the "+
		"path of its deleted one",
		func(ctx SpecContext) {
			StartRun(l.Arc.Run)
			retrieve := func(key arc.Key) arc.Base {
				GinkgoHelper()
				var stored arc.Arc
				Expect(l.Arc.NewRetrieve().
					Where(arc.MatchKeys(key)).
					Entry(&stored).
					Exec(ctx, node.DB)).To(Succeed())
				return stored.Base()
			}
			create := func(automation, raw string) arc.Key {
				GinkgoHelper()
				a := arc.Arc{Variant: arc.AutomationArc{Base: arc.Base{
					Name: automation,
					Source: arc.Source{
						Variant: arc.TextSource{Text: text.Text{Raw: raw}},
					},
				}}}
				inTx(ctx, func(tx gorp.Tx) error {
					return l.Arc.NewWriter(tx).Create(ctx, &a)
				})
				Eventually(
					func() []channel.Key { return retrieve(a.Base().Key).Reads },
				).
					WithTimeout(10 * time.Second).
					Should(ConsistOf(key))
				return a.Base().Key
			}
			calculate := func(output string) calculation.Key {
				GinkgoHelper()
				c := calculation.Calculation{Expression: "return " + name}
				inTx(ctx, func(tx gorp.Tx) error {
					_, err := l.Calculation.NewWriter(tx).
						CreateOutput(ctx, &c, channel.Channel{Name: output})
					return err
				})
				return c.Key
			}
			Create(ctx, node.DB, l.Channel, &channel.Channel{
				Name: "over_out", DataType: telem.BooleanT, Virtual: true,
			})
			Expect(dispatch(ctx, label("psi"))).To(Succeed())
			inPSI := create("in_psi", name+" > 50psi -> over_out")
			calculatedInPSI := calculate("calculated_in_psi")
			Expect(dispatch(ctx, set("bar"))).To(Succeed())
			inBar := create("in_bar", name+" > 3bar -> over_out")
			calculatedInBar := calculate("calculated_in_bar")
			Expect(retrieve(inBar).Units).To(BeEmpty())

			By("Deleting the channel and making one in kPa at its path")
			inTx(ctx, func(tx gorp.Tx) error {
				return l.Channel.NewWriter(tx).Delete(ctx, key, false)
			})
			ch := channel.Channel{
				Name:     name,
				DataType: telem.Float64T,
				Units:    map[channel.UnitKey]string{channel.UnlabeledUnit: "kPa"},
			}
			Create(ctx, node.DB, l.Channel, &ch)
			Expect(l.Channel.NewRetrieve().
				Where(channel.MatchKeys(ch.Key())).
				Entry(&ch).
				Exec(ctx, node.DB)).To(Succeed())
			Expect(ch.UnitText()).To(Equal("kPa"))
			expect := func(uses []channel.UnitUse, unit string) {
				GinkgoHelper()
				Expect(uses).To(HaveLen(1))
				Expect(uses[0].Channel).To(Equal(ch.Key()))
				Expect(ch.Units).To(HaveKeyWithValue(uses[0].Unit, unit))
			}
			expect(retrieve(inPSI).Units, "psi")
			expect(retrieve(inBar).Units, "bar")
			for key, unit := range map[calculation.Key]string{
				calculatedInPSI: "psi", calculatedInBar: "bar",
			} {
				var c calculation.Calculation
				Expect(l.Calculation.NewRetrieve().
					Where(calculation.MatchKeys(key)).
					Entry(&c).
					Exec(ctx, node.DB)).To(Succeed())
				expect(c.Units, unit)
			}
		})
})

var _ = Describe("Units of programs", func() {
	It("Should keep an Arc from v0.62 as it is at the first unit of its channel", func(
		ctx SpecContext,
	) {
		n := testutil.NewNode(ctx)
		stored := storeV062(
			ctx,
			n,
			[]string{"pt", "out"},
			func(cs []channelv1.Channel) {
				cs[0].DataType, cs[1].DataType = telem.Float64T, telem.Float64T
			},
		)
		pt := stored[0].Key()
		key := storeArcs(ctx, n, []string{"pt + 1psi -> out"}, nil)[0]
		l := MustOpenContext(layer.Open(ctx, n))
		before := MustSucceed(l.Arc.CompileProgram(ctx, key)).Program.WASM
		By("Giving the channel a unit before the Core compiles the Arc on its own")
		Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
			_, err := l.Channel.NewWriter(tx).Apply(ctx, pt,
				channel.NewLabelUnitAction(channel.LabelUnitPayload{Unit: "K"}))
			return err
		})).To(Succeed())
		Expect(
			MustSucceed(l.Arc.CompileProgram(ctx, key)).Program.WASM,
		).To(Equal(before))
	})

	It("Should compile a program in its own unit after the Core opens again", func(
		ctx SpecContext,
	) {
		n := testutil.NewNode(ctx)
		l := MustSucceed(layer.Open(ctx, n))
		stop := StartRun(l.Arc.Run)
		pt := channel.Channel{
			Name:     "pt",
			DataType: telem.Float64T,
			Units:    map[channel.UnitKey]string{channel.UnlabeledUnit: "psi"},
		}
		Create(ctx, n.DB, l.Channel, &pt)
		Create(ctx, n.DB, l.Channel, &channel.Channel{
			Name: "high", DataType: telem.BooleanT, Virtual: true,
		})
		a := arc.Arc{Variant: arc.AutomationArc{Base: arc.Base{
			Name: "abort",
			Source: arc.Source{
				Variant: arc.TextSource{Text: text.Text{Raw: "pt > 50 -> high"}},
			},
		}}}
		Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return l.Arc.NewWriter(tx).Create(ctx, &a)
		})).To(Succeed())
		retrieve := func() arc.Base {
			GinkgoHelper()
			var stored arc.Arc
			Expect(l.Arc.NewRetrieve().
				Where(arc.MatchKeys(a.Base().Key)).
				Entry(&stored).
				Exec(ctx, n.DB)).To(Succeed())
			return stored.Base()
		}
		Eventually(func() []channel.Key { return retrieve().Reads }).
			WithTimeout(10 * time.Second).
			Should(ConsistOf(pt.Key()))
		Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
			_, err := l.Channel.NewWriter(tx).Apply(ctx, pt.Key(),
				channel.NewSetUnitAction(channel.SetUnitPayload{Unit: "bar"}))
			return err
		})).To(Succeed())
		before := MustSucceed(l.Arc.CompileProgram(ctx, a.Base().Key))
		stop()
		Expect(l.Close(ctx)).To(Succeed())

		l = MustOpenContext(layer.Open(ctx, n))
		Expect(retrieve().Units).To(Equal([]channel.UnitUse{{Channel: pt.Key()}}))
		after := MustSucceed(l.Arc.CompileProgram(ctx, a.Base().Key))
		Expect(after.Program.WASM).To(Equal(before.Program.WASM))
		Expect(
			after.ProgramUnits,
		).To(ContainElement(channel.UnitUse{Channel: pt.Key()}))
	})
})
