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
	"encoding/json/v2"
	"strings"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	. "github.com/synnaxlabs/synnax/pkg/service/imex/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/lineplot"
	"github.com/synnaxlabs/synnax/pkg/service/log"
	modbustestutil "github.com/synnaxlabs/synnax/pkg/service/modbus/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/panel"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/schematic"
	"github.com/synnaxlabs/synnax/pkg/service/table"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	svclayer "github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/synnax/pkg/service/video"
	"github.com/synnaxlabs/x/defaults"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/notation"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// readAll lets the subject of an export or an import retrieve every record.
func readAll(resource.ID) bool { return true }

// numbers returns every number in the decoded JSON value v.
func numbers(v any) []float64 {
	switch v := v.(type) {
	case float64:
		return []float64{v}
	case []any:
		var out []float64
		for _, e := range v {
			out = append(out, numbers(e)...)
		}
		return out
	case map[string]any:
		var out []float64
		for _, e := range v {
			out = append(out, numbers(e)...)
		}
		return out
	}
	return nil
}

// inProject returns the one entry of entries whose project is proj.
func inProject[E any](entries []E, project func(E) *project.Key, proj project.Key) E {
	GinkgoHelper()
	var found []E
	for _, e := range entries {
		if p := project(e); p != nil && *p == proj {
			found = append(found, e)
		}
	}
	Expect(found).To(HaveLen(1))
	return found[0]
}

var _ = Describe("Channel paths in files", Ordered, func() {
	var (
		l    *service.Layer
		db   *gorp.DB
		proj project.Project
		key  channel.Key
		path string
		// tasks are the tasks of the project, one for each type.
		tasks []task.Task
	)

	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		node := testutil.NewNode(ctx)
		db = node.DB
		l = MustOpenContext(svclayer.Open(ctx, node))
		folder, name := UniqueChannelName(), UniqueChannelName()
		path = folder + "." + name
		proj = project.Project{Name: "Paths"}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			if err := l.Project.NewWriter(tx).Create(ctx, &proj); err != nil {
				return err
			}
			g := group.Group{Name: folder, Scope: resource.TypeChannel}
			if err := l.Group.NewWriter(tx).Create(ctx, &g); err != nil {
				return err
			}
			ch := channel.Channel{
				Name:     name,
				DataType: telem.Float32T,
				Virtual:  true,
				Group:    new(g.Key),
			}
			if err := l.Channel.NewWriter(tx).Create(ctx, &ch); err != nil {
				return err
			}
			key = ch.Key()
			sch := schematic.Schematic{
				Name:    "Schematic",
				Project: &proj.Key,
				Nodes: []schematic.Node{readoutNode(key), {
					Key: "button",
					Config: defaults.Fill(schematic.NodeConfig{
						Variant: schematic.ButtonNodeConfig{
							CommandChannel: key,
							StateChannel:   key,
						},
					}),
				}},
			}
			if err := l.Schematic.NewWriter(tx).Create(ctx, &sch); err != nil {
				return err
			}
			tbl := defaults.Fill(table.Table{
				Name:    "Table",
				Project: &proj.Key,
				Columns: []table.Column{{Key: "c0", Size: 80}, {Key: "c1", Size: 80}},
				Rows: []table.Row{{Key: "r0", Size: 30, Cells: []table.Cell{{
					Key: "cell",
					Config: defaults.Fill(table.CellConfig{
						Variant: table.ReadoutCellConfig{
							Channel:   key,
							Sparkline: table.Sparkline{Channels: []channel.Key{key}},
						},
					}),
				}, {
					Key: "button",
					Config: defaults.Fill(table.CellConfig{
						Variant: table.ButtonCellConfig{
							CommandChannel: key,
							StateChannel:   key,
						},
					}),
				}}}},
			})
			if err := l.Table.NewWriter(tx).Create(ctx, &tbl); err != nil {
				return err
			}
			lp := defaults.Fill(lineplot.LinePlot{Name: "Plot", Project: &proj.Key})
			lp.Channels.Y1 = []channel.Key{key}
			if err := l.LinePlot.NewWriter(tx).Create(ctx, &lp); err != nil {
				return err
			}
			lg := defaults.Fill(log.Log{Name: "Log", Project: &proj.Key})
			lg.Channels = []log.ChannelEntry{defaults.Fill(log.ChannelEntry{
				Channel:  key,
				Notation: notation.NotationStandard,
			})}
			if err := l.Log.NewWriter(tx).Create(ctx, &lg); err != nil {
				return err
			}
			vid := video.Video{Name: "Video", Project: &proj.Key, Channel: &key}
			if err := l.Video.NewWriter(tx).Create(ctx, &vid); err != nil {
				return err
			}
			dev := modbustestutil.NewServer(l.Rack.EmbeddedKey)
			if err := l.Modbus.Servers.NewWriter(tx).Create(ctx, &dev); err != nil {
				return err
			}
			field := icd.JSONField{Variant: icd.FloatJSONField{}}
			field.SetBase(icd.JSONBaseField{
				Key: uuid.New(), Name: "value", Scale: 1, Pointer: "/value",
			})
			msg := icd.Message{
				Key:  uuid.New(),
				Name: "Value",
				Payload: icd.Payload{Variant: icd.JSONPayload{
					Fields: []icd.JSONField{field},
				}},
			}
			ic := icd.ICD{
				Name:     "Plant",
				Project:  &proj.Key,
				Messages: []icd.Message{msg},
			}
			if err := l.ICD.NewWriter(tx).Create(ctx, &ic); err != nil {
				return err
			}
			tasks = []task.Task{
				{
					Name: "Modbus read",
					Type: "modbus_read",
					Config: msgpack.EncodedJSON{
						"device": dev.Key,
						"channels": []any{map[string]any{
							"type":    "coil",
							"key":     "coil-1",
							"channel": key,
						}},
					},
				},
				{
					Name: "WebSocket read",
					Type: "websocket_read",
					Config: msgpack.EncodedJSON{"entries": []any{map[string]any{
						"key": "entry-1",
						"icd": ic.Key,
						"messages": []any{map[string]any{
							"message": msg.Key,
							"bindings": []any{map[string]any{
								"field": field.Base().Key, "channel": key,
							}},
						}},
					}}},
				},
				{
					Name: "WebSocket write",
					Type: "websocket_write",
					Config: msgpack.EncodedJSON{"targets": []any{map[string]any{
						"key": "target-1",
						"icd": ic.Key,
						"message": map[string]any{
							"message": msg.Key,
							"bindings": []any{map[string]any{
								"type":    "channel",
								"field":   field.Base().Key,
								"channel": key,
							}},
						},
					}}},
				},
			}
			tabs := make([]panel.Tab, len(tasks))
			for i := range tasks {
				tasks[i].Project = &proj.Key
				if err := l.Task.NewWriter(tx).Create(ctx, &tasks[i]); err != nil {
					return err
				}
				tabs[i] = panel.Tab{Variant: panel.ResourceTab{
					Key:      uuid.New(),
					Resource: tasks[i].ResourceID(),
				}}
			}
			pn := panel.Panel{
				Name:    "Panel",
				Project: &proj.Key,
				Root:    panel.Node{Variant: panel.LeafNode{Tabs: tabs}},
			}
			return l.Panel.NewWriter(tx).Create(ctx, &pn)
		})).To(Succeed())
	})

	It("Should name the channel by its path in every member", func(ctx SpecContext) {
		files := Contents(MustSucceed(l.Bundle.Export(ctx, db, proj.Key, readAll)))
		linked := 0
		for p, data := range files {
			var body map[string]any
			Expect(json.Unmarshal(data, &body)).To(Succeed())
			switch body["type"] {
			case nil, "project", "panel", "icd", "color", "text_style", "modbus_server":
				continue
			}
			linked++
			By(p)
			Expect(string(data)).To(ContainSubstring(`"` + path + `"`))
			Expect(numbers(body)).ToNot(ContainElement(BeNumerically("==", key)))
		}
		Expect(linked).To(Equal(5 + len(tasks)))
	})

	It("Should bind the channel of every member again on import", func(
		ctx SpecContext,
	) {
		files := Contents(MustSucceed(l.Bundle.Export(ctx, db, proj.Key, readAll)))
		b := MustSucceed(l.Bundle.Decode(ctx, files, "Paths.zip", readAll, nil))
		b.RenameIfTaken = true
		tx := DeferClose(db.OpenTx())
		imported := MustSucceed(l.Bundle.Import(ctx, tx, b)).Key
		Expect(imported).ToNot(Equal(proj.Key))

		var schs []schematic.Schematic
		Expect(l.Schematic.NewRetrieve().Entries(&schs).Exec(ctx, tx)).To(Succeed())
		sch := inProject(schs, func(s schematic.Schematic) *project.Key {
			return s.Project
		}, imported)
		value, ok := sch.Nodes[0].Config.Variant.(schematic.ReadoutNodeConfig)
		Expect(ok).To(BeTrue())
		Expect(value.Channel).To(Equal(key))
		button, ok := sch.Nodes[1].Config.Variant.(schematic.ButtonNodeConfig)
		Expect(ok).To(BeTrue())
		Expect(button.CommandChannel).To(Equal(key))
		Expect(button.StateChannel).To(Equal(key))

		var tbls []table.Table
		Expect(l.Table.NewRetrieve().Entries(&tbls).Exec(ctx, tx)).To(Succeed())
		tbl := inProject(tbls, func(t table.Table) *project.Key {
			return t.Project
		}, imported)
		cell, ok := tbl.Rows[0].Cells[0].Config.Variant.(table.ReadoutCellConfig)
		Expect(ok).To(BeTrue())
		Expect(cell.Channel).To(Equal(key))
		Expect(cell.Sparkline.Channels).To(Equal([]channel.Key{key}))
		press, ok := tbl.Rows[0].Cells[1].Config.Variant.(table.ButtonCellConfig)
		Expect(ok).To(BeTrue())
		Expect(press.CommandChannel).To(Equal(key))
		Expect(press.StateChannel).To(Equal(key))

		var lps []lineplot.LinePlot
		Expect(l.LinePlot.NewRetrieve().Entries(&lps).Exec(ctx, tx)).To(Succeed())
		Expect(inProject(lps, func(p lineplot.LinePlot) *project.Key {
			return p.Project
		}, imported).Channels.Y1).To(Equal([]channel.Key{key}))

		var lgs []log.Log
		Expect(l.Log.NewRetrieve().Entries(&lgs).Exec(ctx, tx)).To(Succeed())
		Expect(inProject(lgs, func(lg log.Log) *project.Key {
			return lg.Project
		}, imported).Channels[0].Channel).To(Equal(key))

		var vids []video.Video
		Expect(l.Video.NewRetrieve().Entries(&vids).Exec(ctx, tx)).To(Succeed())
		Expect(inProject(vids, func(v video.Video) *project.Key {
			return v.Project
		}, imported).Channel).To(HaveValue(Equal(key)))

		var icds []icd.ICD
		Expect(l.ICD.NewRetrieve().Entries(&icds).Exec(ctx, tx)).To(Succeed())
		owner := func(i icd.ICD) *project.Key { return i.Project }
		original := inProject(icds, owner, proj.Key).Key.String()
		copied := inProject(icds, owner, imported).Key.String()
		// The config of a task holds the key of the task, and of an ICD of its project.
		config := func(t task.Task) string {
			GinkgoHelper()
			delete(t.Config, "key")
			raw := MustSucceed(json.Marshal(t.Config))
			return strings.ReplaceAll(string(raw), copied, original)
		}
		for _, t := range tasks {
			By(t.Type)
			var all []task.Task
			Expect(l.Task.NewRetrieve().
				Where(task.MatchTypes(t.Type)).
				Entries(&all).
				Exec(ctx, tx)).To(Succeed())
			Expect(all).To(HaveLen(2))
			Expect(all[0].Key).ToNot(Equal(all[1].Key))
			Expect(config(all[0])).To(MatchJSON(config(all[1])))
		}
	})
})
