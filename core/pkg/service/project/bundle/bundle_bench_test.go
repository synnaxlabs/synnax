// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package bundle_test

import (
	"context"
	"fmt"
	"testing"
	"time"
	"uuid"

	"github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/graph"
	"github.com/synnaxlabs/gorp"
	disttestutil "github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/color"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	. "github.com/synnaxlabs/synnax/pkg/service/imex/testutil"
	ljdevice "github.com/synnaxlabs/synnax/pkg/service/labjack/device"
	"github.com/synnaxlabs/synnax/pkg/service/lineplot"
	"github.com/synnaxlabs/synnax/pkg/service/log"
	"github.com/synnaxlabs/synnax/pkg/service/panel"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/project/bundle"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/schematic"
	"github.com/synnaxlabs/synnax/pkg/service/table"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	svclayer "github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	xcolor "github.com/synnaxlabs/x/color"
	"github.com/synnaxlabs/x/defaults"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/encoding/zip"
	"github.com/synnaxlabs/x/notation"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// benchWorkspace is a project whose schematics, line plots, logs, tables, tasks, and
// graph Arcs link 5,000 channels in groups three deep.
type benchWorkspace struct {
	db      *gorp.DB
	node    disttestutil.Node
	layer   *service.Layer
	project project.Key
	arcs    []arc.Key
}

// openBenchWorkspace opens a Core and creates the workspace in it. The caller closes
// it before b's context ends, which stops the run of the Core.
func openBenchWorkspace(ctx context.Context, b *testing.B) benchWorkspace {
	b.Helper()
	gomega.RegisterTestingT(b)
	msgpack.RegisterUUID()
	node := disttestutil.OpenNode(ctx)
	layer := MustSucceed(svclayer.Open(ctx, node))
	w := benchWorkspace{db: node.DB, node: node, layer: layer}
	proj := project.Project{Name: "bench"}
	gomega.Expect(w.db.WithTx(ctx, func(tx gorp.Tx) error {
		return layer.Project.NewWriter(tx).Create(ctx, &proj)
	})).To(gomega.Succeed())
	w.project = proj.Key
	keys := w.createChannels(ctx)
	next := 0
	take := func() channel.Key {
		k := keys[next%len(keys)]
		next++
		return k
	}
	w.createVisualizations(ctx, take)
	w.arcs = w.createPanel(ctx, take)
	return w
}

// close closes the Core of w.
func (w benchWorkspace) close(ctx context.Context) {
	gomega.Expect(w.layer.Close(ctx)).To(gomega.Succeed())
	gomega.Expect(w.node.Close()).To(gomega.Succeed())
}

// createChannels creates 10 channels in each of 500 groups of the project, 10 x 10 x 5
// deep. One channel of each group is the output of a calculation.
func (w benchWorkspace) createChannels(ctx context.Context) []channel.Key {
	keys := make([]channel.Key, 0, 5000)
	gomega.Expect(w.db.WithTx(ctx, func(tx gorp.Tx) error {
		groups := w.layer.Group.NewWriter(tx)
		create := func(name string, parent *group.Group) (group.Group, error) {
			g := group.Group{Name: name, Scope: resource.TypeChannel}
			g.Parent = new(project.ResourceID(w.project))
			if parent != nil {
				g.Parent = new(parent.ResourceID())
			}
			err := groups.Create(ctx, &g)
			return g, err
		}
		for a := range 10 {
			top, err := create(fmt.Sprintf("area_%d", a), nil)
			if err != nil {
				return err
			}
			for s := range 10 {
				mid, err := create(fmt.Sprintf("system_%d", s), &top)
				if err != nil {
					return err
				}
				for l := range 5 {
					leaf, err := create(fmt.Sprintf("line_%d", l), &mid)
					if err != nil {
						return err
					}
					prefix := fmt.Sprintf("ch_%d_%d_%d", a, s, l)
					path := fmt.Sprintf("%s.%s.%s", top.Name, mid.Name, leaf.Name)
					created, err := w.createLeaf(ctx, tx, leaf, path, prefix)
					if err != nil {
						return err
					}
					keys = append(keys, created...)
				}
			}
		}
		return nil
	})).To(gomega.Succeed())
	return keys
}

// createLeaf creates the channels of createLeafChannels in leaf, the group at path, and
// a calculation of the last one from the first.
func (w benchWorkspace) createLeaf(
	ctx context.Context,
	tx gorp.Tx,
	leaf group.Group,
	path, prefix string,
) ([]channel.Key, error) {
	created, err := w.createLeafChannels(ctx, tx, leaf, prefix)
	if err != nil {
		return nil, err
	}
	if err = w.layer.Calculation.NewWriter(tx).Create(
		ctx, &calculation.Calculation{
			Output:     created[len(created)-1],
			Expression: fmt.Sprintf("return %s.%s_0 * 2", path, prefix),
		},
	); err != nil {
		return nil, err
	}
	return created, nil
}

// createLeafChannels creates 10 channels named prefix_<i> in the group leaf.
func (w benchWorkspace) createLeafChannels(
	ctx context.Context,
	tx gorp.Tx,
	leaf group.Group,
	prefix string,
) ([]channel.Key, error) {
	chs := make([]channel.Channel, 10)
	for i := range chs {
		chs[i] = channel.Channel{
			Name:     fmt.Sprintf("%s_%d", prefix, i),
			DataType: telem.Float32T,
			Virtual:  true,
			Group:    &leaf.Key,
			Project:  &w.project,
		}
	}
	if err := w.layer.Channel.NewWriter(tx).CreateMany(ctx, &chs); err != nil {
		return nil, err
	}
	return channel.KeysFromChannels(chs), nil
}

// createVisualizations creates 50 schematics with 100 links each, 20 line plots with 20
// channels each, 10 logs with 20 channels each, and 10 tables with 50 cells each.
func (w benchWorkspace) createVisualizations(
	ctx context.Context,
	take func() channel.Key,
) {
	gomega.Expect(w.db.WithTx(ctx, func(tx gorp.Tx) error {
		for s := range 50 {
			if err := w.layer.Schematic.NewWriter(tx).Create(
				ctx,
				new(benchSchematic(w.project, s, take)),
			); err != nil {
				return err
			}
		}
		for p := range 20 {
			lp := defaults.Fill(lineplot.LinePlot{
				Name:    fmt.Sprintf("plot_%d", p),
				Project: &w.project,
			})
			for range 20 {
				lp.Channels.Y1 = append(lp.Channels.Y1, take())
			}
			if err := w.layer.LinePlot.NewWriter(tx).Create(ctx, &lp); err != nil {
				return err
			}
		}
		for l := range 10 {
			if err := w.layer.Log.NewWriter(tx).
				Create(ctx, new(benchLog(w.project, l, take))); err != nil {
				return err
			}
		}
		for t := range 10 {
			if err := w.layer.Table.NewWriter(tx).
				Create(ctx, new(benchTable(w.project, t, take))); err != nil {
				return err
			}
		}
		return nil
	})).To(gomega.Succeed())
}

// createPanel creates 20 LabJack read tasks with 64 channels each and 10 graph Arcs
// with 20 channel inputs each, and a panel of the project with a tab for each. A
// bundle reaches tasks and Arcs only through the tabs of its panels. It returns the
// keys of the Arcs.
func (w benchWorkspace) createPanel(
	ctx context.Context,
	take func() channel.Key,
) []arc.Key {
	var arcs []arc.Key
	gomega.Expect(w.db.WithTx(ctx, func(tx gorp.Tx) error {
		r := rack.Rack{Name: "bench"}
		if err := w.layer.Rack.NewWriter(tx).Create(ctx, &r); err != nil {
			return err
		}
		dev := ljdevice.Device{
			Rack:       r.Key,
			Name:       "T7",
			Serial:     470010001,
			Connection: ljdevice.ConnectionUSB,
			Model:      ljdevice.ModelT7,
		}
		if err := w.layer.LabJack.Devices.NewWriter(tx).
			Create(ctx, &dev); err != nil {
			return err
		}
		var tabs []panel.Tab
		for n := range 20 {
			t := benchTask(w.project, r.Key, dev.Key, n, take)
			if err := w.layer.Task.NewWriter(tx).Create(ctx, &t); err != nil {
				return err
			}
			tabs = append(tabs, benchTab(t.ResourceID()))
		}
		for n := range 10 {
			a := benchArc(w.project, n, take)
			if err := w.layer.Arc.NewWriter(tx).Create(ctx, &a); err != nil {
				return err
			}
			arcs = append(arcs, a.Base().Key)
			tabs = append(tabs, benchTab(arc.ResourceID(a.Base().Key)))
		}
		p := panel.Panel{
			Name:    "Operations",
			Root:    panel.Node{Variant: panel.LeafNode{Tabs: tabs}},
			Project: &w.project,
		}
		return w.layer.Panel.NewWriter(tx).Create(ctx, &p)
	})).To(gomega.Succeed())
	return arcs
}

// renameArcs renames each Arc of w, so that an import of its bundle, which places
// each Arc beside the one it was exported from, finds each name free.
func (w benchWorkspace) renameArcs(ctx context.Context) {
	gomega.Expect(w.db.WithTx(ctx, func(tx gorp.Tx) error {
		for i, k := range w.arcs {
			if err := w.layer.Arc.NewWriter(tx).Apply(ctx, k, arc.NewSetAction(
				arc.SetPayload{
					Path:  []string{"name"},
					Value: fmt.Sprintf("arc_%d_source", i),
				},
			)); err != nil {
				return err
			}
		}
		return nil
	})).To(gomega.Succeed())
}

func benchSchematic(
	proj project.Key,
	n int,
	take func() channel.Key,
) schematic.Schematic {
	sch := schematic.Schematic{Name: fmt.Sprintf("schematic_%d", n), Project: &proj}
	for i := range 100 {
		var value schematic.ReadoutNodeConfig
		value.SetDefaults()
		value.Channel = take()
		sch.Nodes = append(sch.Nodes, schematic.Node{
			Key:    fmt.Sprintf("value_%d", i),
			Config: schematic.NodeConfig{Variant: value},
		})
	}
	return sch
}

func benchLog(proj project.Key, n int, take func() channel.Key) log.Log {
	l := defaults.Fill(log.Log{Name: fmt.Sprintf("log_%d", n), Project: &proj})
	for range 20 {
		l.Channels = append(l.Channels, defaults.Fill(log.ChannelEntry{
			Channel: take(),
			Color: &color.Ref{
				Variant: color.FixedRef{Value: MustSucceed(xcolor.Parse("#ff0000"))},
			},
			Notation: notation.NotationStandard,
		}))
	}
	return l
}

func benchTable(proj project.Key, n int, take func() channel.Key) table.Table {
	t := defaults.Fill(table.Table{Name: fmt.Sprintf("table_%d", n), Project: &proj})
	for c := range 5 {
		t.Columns = append(
			t.Columns,
			table.Column{Key: fmt.Sprintf("column_%d", c), Size: 72},
		)
	}
	for r := range 10 {
		row := table.Row{Key: fmt.Sprintf("row_%d", r), Size: 36}
		for c := range 5 {
			var cell table.ReadoutCellConfig
			cell.SetDefaults()
			cell.Channel = take()
			row.Cells = append(row.Cells, table.Cell{
				Key:    fmt.Sprintf("cell_%d_%d", r, c),
				Config: table.CellConfig{Variant: cell},
			})
		}
		t.Rows = append(t.Rows, row)
	}
	return t
}

func benchTask(
	proj project.Key,
	r rack.Key,
	dev ljdevice.Key,
	n int,
	take func() channel.Key,
) task.Task {
	channels := make([]any, 64)
	for i := range channels {
		channels[i] = map[string]any{
			"type":    "analog",
			"key":     fmt.Sprintf("ai_%d", i),
			"port":    fmt.Sprintf("AIN%d", i%14),
			"channel": take(),
		}
	}
	return task.Task{
		Rack:    new(r),
		Name:    fmt.Sprintf("read_%d", n),
		Project: &proj,
		Type:    "labjack_read",
		Config: msgpack.EncodedJSON{
			"device":      dev.String(),
			"sample_rate": 100,
			"stream_rate": 25,
			"channels":    channels,
		},
	}
}

func benchArc(proj project.Key, n int, take func() channel.Key) arc.Arc {
	g := graph.Graph{Inputs: make(map[string]msgpack.EncodedJSON, 20)}
	for i := range 20 {
		key := fmt.Sprintf("on_%d", i)
		g.Nodes = append(g.Nodes, graph.Node{Key: key})
		g.Inputs[key] = msgpack.EncodedJSON{"type": "on", "channel": take()}
	}
	return arc.Arc{Variant: arc.AutomationArc{Base: arc.Base{
		Name:    fmt.Sprintf("arc_%d", n),
		Project: &proj,
		Source:  arc.Source{Variant: arc.GraphSource{Graph: g}},
	}}}
}

func benchTab(id resource.ID) panel.Tab {
	return panel.Tab{Variant: panel.ResourceTab{Key: uuid.New(), Resource: id}}
}

// exportBundle exports the project of w as a bundle.
func (w benchWorkspace) exportBundle(ctx context.Context) zip.Files {
	return Contents(
		MustSucceed(w.layer.Bundle.Export(ctx, w.db, w.project, readAll)),
	)
}

// decodeBundle decodes files as a bundle.
func (w benchWorkspace) decodeBundle(
	ctx context.Context,
	files zip.Files,
) bundle.Bundle {
	return MustSucceed(w.layer.Bundle.Decode(ctx, files, "bench", readAll, nil))
}

// BenchmarkExport measures the export of a project with 5,000 channels, 500 of which
// have a calculation, and with visualizations, tasks, and Arcs that link them.
func BenchmarkExport(b *testing.B) {
	ctx := b.Context()
	w := openBenchWorkspace(ctx, b)
	defer w.close(ctx)
	b.ReportAllocs()
	for b.Loop() {
		w.exportBundle(ctx)
	}
}

// BenchmarkDecode measures the decode of that bundle. Writes to the DB wait for it,
// since it reads one snapshot.
func BenchmarkDecode(b *testing.B) {
	ctx := b.Context()
	w := openBenchWorkspace(ctx, b)
	defer w.close(ctx)
	files := w.exportBundle(ctx)
	w.renameArcs(ctx)
	b.ReportAllocs()
	for b.Loop() {
		w.decodeBundle(ctx, files)
	}
}

// BenchmarkImport measures the decode and import of that bundle, and as locked-ms/op
// the time that the import holds the write lock of the DB. Each import rolls back, so
// the Core keeps one copy.
func BenchmarkImport(b *testing.B) {
	ctx := b.Context()
	w := openBenchWorkspace(ctx, b)
	defer w.close(ctx)
	files := w.exportBundle(ctx)
	w.renameArcs(ctx)
	b.ReportAllocs()
	var locked time.Duration
	for b.Loop() {
		decoded := w.decodeBundle(ctx, files)
		decoded.RenameIfTaken = true
		tx := w.db.OpenTx()
		start := time.Now()
		MustSucceed(w.layer.Bundle.Import(ctx, tx, decoded))
		gomega.Expect(tx.Close()).To(gomega.Succeed())
		locked += time.Since(start)
	}
	b.ReportMetric(
		float64(locked.Milliseconds())/float64(b.N), "locked-ms/op",
	)
}
