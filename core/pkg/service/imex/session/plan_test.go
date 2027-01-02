// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package session_test

import (
	"encoding/json/v2"
	"fmt"
	"slices"
	"strings"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/arc/graph"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/imex/session"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	ljdevice "github.com/synnaxlabs/synnax/pkg/service/labjack/device"
	"github.com/synnaxlabs/synnax/pkg/service/lineplot"
	"github.com/synnaxlabs/synnax/pkg/service/log"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/schematic"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/table"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/x/defaults"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/notation"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// rawKeys lets the subject retrieve every record but channels, so an export writes
// each channel link as its raw key.
func rawKeys(id resource.ID) bool { return id.Type != resource.TypeChannel }

// keyOf returns the channel key that a decoded config holds as v.
func keyOf(v any) channel.Key {
	GinkgoHelper()
	switch n := v.(type) {
	case channel.Key:
		return n
	case float64:
		return channel.Key(n)
	case int64:
		return channel.Key(n)
	case uint64:
		return channel.Key(n)
	case int:
		return channel.Key(n)
	case uint32:
		return channel.Key(n)
	case int8:
		return channel.Key(n)
	case uint8:
		return channel.Key(n)
	}
	Fail(fmt.Sprintf("%v (%T) is not a channel key", v, v))
	return 0
}

// kind makes a record of one type of file that holds a link to each of a list of
// channels, and reads back the channel of each link slot of a record of that type, in
// order.
type kind struct {
	create func(ctx SpecContext, tx gorp.Tx, keys []channel.Key) (resource.ID, error)
	remove func(ctx SpecContext, tx gorp.Tx, id resource.ID) error
	links  func(ctx SpecContext, id resource.ID) []channel.Key
	parent bool
}

var _ = Describe("Import plans", func() {
	var (
		l       *service.Layer
		db      *gorp.DB
		proj    project.Project
		folder  group.Group
		kept    channel.Channel
		dropped channel.Channel
		lost    channel.Channel
		dev     ljdevice.Device
	)
	BeforeEach(func(ctx SpecContext) {
		node := testutil.NewUpgradedNode(ctx)
		db = node.DB
		l = MustOpenContext(layer.Open(ctx, node))
		proj = project.Project{Name: "Stand"}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			if err := l.Project.NewWriter(tx).Create(ctx, &proj); err != nil {
				return err
			}
			folder = group.Group{Name: UniqueChannelName(), Scope: resource.TypeChannel}
			if err := l.Group.NewWriter(tx).Create(ctx, &folder); err != nil {
				return err
			}
			chs := []channel.Channel{
				{Name: UniqueChannelName(), Group: &folder.Key},
				{Name: UniqueChannelName()},
				{Name: UniqueChannelName()},
			}
			for i := range chs {
				chs[i].DataType = telem.Float32T
				chs[i].Virtual = true
			}
			if err := l.Channel.NewWriter(tx).CreateMany(ctx, &chs); err != nil {
				return err
			}
			kept, dropped, lost = chs[0], chs[1], chs[2]
			r := rack.Rack{Name: "Stand"}
			if err := l.Rack.NewWriter(tx).Create(ctx, &r); err != nil {
				return err
			}
			dev = ljdevice.Device{
				Rack:       r.Key,
				Name:       "T7",
				Serial:     470010001,
				Connection: ljdevice.ConnectionUSB,
				Model:      ljdevice.ModelT7,
			}
			return l.LabJack.Devices.NewWriter(tx).Create(ctx, &dev)
		})).To(Succeed())
	})

	uuidOf := func(id resource.ID) uuid.UUID {
		GinkgoHelper()
		return MustSucceed(uuid.Parse(id.Key))
	}

	kinds := map[string]kind{
		"log": {
			remove: func(ctx SpecContext, tx gorp.Tx, id resource.ID) error {
				return l.Log.NewWriter(tx).Delete(ctx, uuidOf(id))
			},
			parent: true,
			create: func(
				ctx SpecContext,
				tx gorp.Tx,
				keys []channel.Key,
			) (resource.ID, error) {
				lg := defaults.Fill(log.Log{Name: "Pressures", Project: &proj.Key})
				for _, k := range keys {
					lg.Channels = append(lg.Channels, defaults.Fill(log.ChannelEntry{
						Channel:  k,
						Notation: notation.NotationStandard,
					}))
				}
				err := l.Log.NewWriter(tx).Create(ctx, &lg)
				return log.ResourceID(lg.Key), err
			},
			links: func(ctx SpecContext, id resource.ID) []channel.Key {
				GinkgoHelper()
				var lg log.Log
				Expect(l.Log.NewRetrieve().
					Where(log.MatchKeys(uuidOf(id))).
					Entry(&lg).
					Exec(ctx, db)).To(Succeed())
				keys := make([]channel.Key, len(lg.Channels))
				for i, e := range lg.Channels {
					keys[i] = e.Channel
				}
				return keys
			},
		},
		"line plot": {
			remove: func(ctx SpecContext, tx gorp.Tx, id resource.ID) error {
				return l.LinePlot.NewWriter(tx).Delete(ctx, uuidOf(id))
			},
			parent: true,
			create: func(
				ctx SpecContext,
				tx gorp.Tx,
				keys []channel.Key,
			) (resource.ID, error) {
				lp := defaults.Fill(
					lineplot.LinePlot{Name: "Pressures", Project: &proj.Key},
				)
				lp.Channels.Y1 = keys
				err := l.LinePlot.NewWriter(tx).Create(ctx, &lp)
				return lineplot.ResourceID(lp.Key), err
			},
			links: func(ctx SpecContext, id resource.ID) []channel.Key {
				GinkgoHelper()
				var lp lineplot.LinePlot
				Expect(l.LinePlot.NewRetrieve().
					Where(lineplot.MatchKeys(uuidOf(id))).
					Entry(&lp).
					Exec(ctx, db)).To(Succeed())
				return lp.Channels.Y1
			},
		},
		"schematic": {
			remove: func(ctx SpecContext, tx gorp.Tx, id resource.ID) error {
				return l.Schematic.NewWriter(tx).Delete(ctx, uuidOf(id))
			},
			parent: true,
			create: func(
				ctx SpecContext,
				tx gorp.Tx,
				keys []channel.Key,
			) (resource.ID, error) {
				sch := schematic.Schematic{Name: "Pressures", Project: &proj.Key}
				for i, k := range keys {
					var value schematic.ReadoutNodeConfig
					value.SetDefaults()
					value.Channel = k
					sch.Nodes = append(sch.Nodes, schematic.Node{
						Key:    fmt.Sprintf("value_%d", i),
						Config: schematic.NodeConfig{Variant: value},
					})
				}
				err := l.Schematic.NewWriter(tx).Create(ctx, &sch)
				return schematic.ResourceID(sch.Key), err
			},
			links: func(ctx SpecContext, id resource.ID) []channel.Key {
				GinkgoHelper()
				var sch schematic.Schematic
				Expect(l.Schematic.NewRetrieve().
					Where(schematic.MatchKeys(uuidOf(id))).
					Entry(&sch).
					Exec(ctx, db)).To(Succeed())
				keys := make([]channel.Key, 0, len(sch.Nodes))
				for _, n := range sch.Nodes {
					cfg, ok := n.Config.Variant.(schematic.ReadoutNodeConfig)
					Expect(ok).To(BeTrue())
					keys = append(keys, cfg.Channel)
				}
				return keys
			},
		},
		"table": {
			remove: func(ctx SpecContext, tx gorp.Tx, id resource.ID) error {
				return l.Table.NewWriter(tx).Delete(ctx, uuidOf(id))
			},
			parent: true,
			create: func(
				ctx SpecContext,
				tx gorp.Tx,
				keys []channel.Key,
			) (resource.ID, error) {
				t := defaults.Fill(table.Table{Name: "Pressures", Project: &proj.Key})
				t.Columns = []table.Column{{Key: "column", Size: 72}}
				for i, k := range keys {
					var cell table.ReadoutCellConfig
					cell.SetDefaults()
					cell.Channel = k
					t.Rows = append(t.Rows, table.Row{
						Key:  fmt.Sprintf("row_%d", i),
						Size: 36,
						Cells: []table.Cell{{
							Key:    fmt.Sprintf("cell_%d", i),
							Config: table.CellConfig{Variant: cell},
						}},
					})
				}
				err := l.Table.NewWriter(tx).Create(ctx, &t)
				return table.ResourceID(t.Key), err
			},
			links: func(ctx SpecContext, id resource.ID) []channel.Key {
				GinkgoHelper()
				var t table.Table
				Expect(l.Table.NewRetrieve().
					Where(table.MatchKeys(uuidOf(id))).
					Entry(&t).
					Exec(ctx, db)).To(Succeed())
				var keys []channel.Key
				for _, r := range t.Rows {
					for _, c := range r.Cells {
						cfg, ok := c.Config.Variant.(table.ReadoutCellConfig)
						Expect(ok).To(BeTrue())
						keys = append(keys, cfg.Channel)
					}
				}
				return keys
			},
		},
		"graph Arc": {
			remove: func(ctx SpecContext, tx gorp.Tx, id resource.ID) error {
				return l.Arc.NewWriter(tx).Delete(ctx, uuidOf(id))
			},
			create: func(
				ctx SpecContext,
				tx gorp.Tx,
				keys []channel.Key,
			) (resource.ID, error) {
				g := graph.Graph{
					Inputs: make(map[string]msgpack.EncodedJSON, len(keys)),
				}
				for i, k := range keys {
					key := fmt.Sprintf("on_%d", i)
					g.Nodes = append(g.Nodes, graph.Node{Key: key})
					g.Inputs[key] = msgpack.EncodedJSON{"type": "on", "channel": k}
				}
				a := arc.Arc{Variant: arc.AutomationArc{Base: arc.Base{
					Name:   UniqueChannelName(),
					Source: arc.Source{Variant: arc.GraphSource{Graph: g}},
				}}}
				err := l.Arc.NewWriter(tx).Create(ctx, &a)
				return arc.ResourceID(a.Base().Key), err
			},
			links: func(ctx SpecContext, id resource.ID) []channel.Key {
				GinkgoHelper()
				var a arc.Arc
				Expect(l.Arc.NewRetrieve().
					Where(arc.MatchKeys(uuidOf(id))).
					Entry(&a).
					Exec(ctx, db)).To(Succeed())
				src, ok := a.Base().Source.Variant.(arc.GraphSource)
				Expect(ok).To(BeTrue())
				g := src.Graph
				var keys []channel.Key
				for _, n := range g.Nodes {
					if in, ok := g.Inputs[n.Key]; ok {
						keys = append(keys, keyOf(in["channel"]))
					}
				}
				return keys
			},
		},
		"task": {
			remove: func(ctx SpecContext, tx gorp.Tx, id resource.ID) error {
				return l.Task.NewWriter(tx).Delete(ctx, uuidOf(id), false)
			},
			create: func(
				ctx SpecContext,
				tx gorp.Tx,
				keys []channel.Key,
			) (resource.ID, error) {
				channels := make([]any, len(keys))
				for i, k := range keys {
					channels[i] = map[string]any{
						"type":    "analog",
						"key":     fmt.Sprintf("ai_%d", i),
						"port":    fmt.Sprintf("AIN%d", i),
						"channel": k,
					}
				}
				t := task.Task{
					Rack: new(dev.Rack),
					Name: "Read",
					Type: "labjack_read",
					Config: msgpack.EncodedJSON{
						"device":      dev.Key.String(),
						"sample_rate": 100,
						"stream_rate": 25,
						"channels":    channels,
					},
				}
				err := l.Task.NewWriter(tx).Create(ctx, &t)
				return task.ResourceID(t.Key), err
			},
			links: func(ctx SpecContext, id resource.ID) []channel.Key {
				GinkgoHelper()
				var t task.Task
				Expect(l.Task.NewRetrieve().
					Where(task.MatchKeys(uuidOf(id))).
					Entry(&t).
					Exec(ctx, db)).To(Succeed())
				channels, ok := t.Config["channels"].([]any)
				Expect(ok).To(BeTrue())
				keys := make([]channel.Key, 0, len(channels))
				for _, c := range channels {
					entry, ok := c.(map[string]any)
					Expect(ok).To(BeTrue())
					keys = append(keys, keyOf(entry["channel"]))
				}
				return keys
			},
		},
	}

	// exportRaw creates a record of k that holds kept, dropped, and lost, and returns
	// its file with each channel link as a raw key. It then deletes the record, so an
	// import of the file finds its name free and nothing holds lost, and deletes lost.
	exportRaw := func(ctx SpecContext, k kind) string {
		GinkgoHelper()
		var id resource.ID
		Expect(db.WithTx(ctx, func(tx gorp.Tx) (err error) {
			id, err = k.create(
				ctx,
				tx,
				[]channel.Key{kept.Key(), dropped.Key(), lost.Key()},
			)
			return err
		})).To(Succeed())
		exp := session.NewExport(ctx, l.ImEx, l.Channel, db, rawKeys)
		text := string(MustSucceed(json.Marshal(MustSucceed(exp.Export(id)))))
		Expect(text).ToNot(ContainSubstring(kept.Name))
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			if err := k.remove(ctx, tx, id); err != nil {
				return err
			}
			return l.Channel.NewWriter(tx).Delete(ctx, lost.Key(), false)
		})).To(Succeed())
		return text
	}

	fileOf := func(k kind, text string, readable func(resource.ID) bool) session.File {
		f := session.File{
			Text: text,
			Options: imex.ImportOptions{
				Filename:    "Pressures.json",
				Retrievable: readable,
			},
		}
		if k.parent {
			f.Options.Parent = project.ResourceID(proj.Key)
		}
		return f
	}

	plan := func(
		ctx SpecContext,
		f session.File,
		picks map[resource.ID]impact.Effect,
	) impact.Plan {
		GinkgoHelper()
		return MustSucceed(session.PlanImport(
			ctx,
			l.ImEx,
			l.Channel,
			l.Resource,
			db,
			f,
			impact.PlanOptions{Picks: picks},
		))
	}

	apply := func(
		ctx SpecContext,
		f session.File,
		opts impact.ApplyOptions,
	) (p impact.Plan, err error) {
		GinkgoHelper()
		err = db.WithTx(ctx, func(tx gorp.Tx) error {
			p, err = session.ApplyImport(
				ctx,
				l.ImEx,
				l.Channel,
				l.Resource,
				l.Status,
				alamos.Instrumentation{},
				tx,
				f,
				opts,
			)
			return err
		})
		return p, err
	}

	keptPath := func() *string { return new(folder.Name + "." + kept.Name) }

	DescribeTable(
		"Should keep and drop the channel links of each type of file as its plan says",
		func(ctx SpecContext, name string, want func() []channel.Key) {
			k := kinds[name]
			f := fileOf(k, exportRaw(ctx, k), readAll)
			picks := map[resource.ID]impact.Effect{
				dropped.ResourceID(): impact.EffectDrop,
			}
			p := plan(ctx, f, picks)
			Expect(p.Entries).To(ConsistOf(
				impact.Entry{
					Record:  kept.ResourceID(),
					Effect:  impact.EffectKeep,
					Choices: []impact.Effect{impact.EffectKeep, impact.EffectDrop},
					Default: new(impact.EffectKeep),
					Path:    keptPath(),
				},
				impact.Entry{
					Record:  dropped.ResourceID(),
					Effect:  impact.EffectDrop,
					Choices: []impact.Effect{impact.EffectKeep, impact.EffectDrop},
					Default: new(impact.EffectKeep),
					Path:    new(dropped.Name),
				},
				impact.Entry{Record: lost.ResourceID(), Effect: impact.EffectDrop},
			))
			applied := MustSucceed(apply(ctx, f, impact.ApplyOptions{
				Token: p.Token,
				Picks: picks,
			}))
			Expect(applied.Entries).To(Equal(p.Entries))
			Expect(applied.Records).To(HaveLen(1))
			Expect(k.links(ctx, applied.Records[0])).To(Equal(want()))
		},
		Entry("a log", "log", func() []channel.Key {
			return []channel.Key{kept.Key()}
		}),
		Entry("a line plot", "line plot", func() []channel.Key {
			return []channel.Key{kept.Key()}
		}),
		Entry("a schematic", "schematic", func() []channel.Key {
			return []channel.Key{kept.Key(), 0, 0}
		}),
		Entry("a table", "table", func() []channel.Key {
			return []channel.Key{kept.Key(), 0, 0}
		}),
		Entry("a graph Arc", "graph Arc", func() []channel.Key {
			return []channel.Key{kept.Key(), 0, 0}
		}),
	)

	It(
		"Should offer only keep for the live channels of a task, and detach a key of no "+
			"channel",
		func(ctx SpecContext) {
			k := kinds["task"]
			f := fileOf(k, exportRaw(ctx, k), readAll)
			p := plan(ctx, f, nil)
			Expect(p.Entries).To(ConsistOf(
				impact.Entry{
					Record:  kept.ResourceID(),
					Effect:  impact.EffectKeep,
					Choices: []impact.Effect{impact.EffectKeep},
					Default: new(impact.EffectKeep),
					Path:    keptPath(),
				},
				impact.Entry{
					Record:  dropped.ResourceID(),
					Effect:  impact.EffectKeep,
					Choices: []impact.Effect{impact.EffectKeep},
					Default: new(impact.EffectKeep),
					Path:    new(dropped.Name),
				},
				impact.Entry{Record: lost.ResourceID(), Effect: impact.EffectDetach},
			))
			Expect(session.PlanImport(
				ctx,
				l.ImEx,
				l.Channel,
				l.Resource,
				db,
				f,
				impact.PlanOptions{Picks: map[resource.ID]impact.Effect{
					dropped.ResourceID(): impact.EffectDrop,
				}},
			)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("cannot take drop")),
			))
			applied := MustSucceed(apply(ctx, f, impact.ApplyOptions{Token: p.Token}))
			Expect(k.links(ctx, applied.Records[0])).
				To(Equal([]channel.Key{kept.Key(), dropped.Key(), 0}))
		},
	)

	It(
		"Should write what the import route writes when the apply holds no token and no "+
			"picks",
		func(ctx SpecContext) {
			k := kinds["log"]
			f := fileOf(k, exportRaw(ctx, k), readAll)
			applied := MustSucceed(apply(ctx, f, impact.ApplyOptions{}))
			Expect(applied.Entries).To(BeEmpty())
			Expect(applied.Token).To(BeEmpty())
			Expect(k.links(ctx, applied.Records[0])).
				To(Equal([]channel.Key{kept.Key(), dropped.Key()}))
			reported := func() []status.Status[any] {
				GinkgoHelper()
				var all []status.Status[any]
				Expect(l.Status.NewRetrieve[any]().Entries(&all).Exec(ctx, db)).
					To(Succeed())
				return lo.Filter(all, func(s status.Status[any], _ int) bool {
					return s.Message == "Imported with links by channel key"
				})
			}
			Expect(reported()).To(BeEmpty())
			By("Importing as a person who may create a status")
			f.Options.Allows = func(access.Action, resource.ID) bool { return true }
			f.Options.RenameIfTaken = true
			made := MustSucceed(apply(ctx, f, impact.ApplyOptions{})).Records
			names := MustSucceed(l.Resource.Names(ctx, db, made))
			Expect(names[0]).To(HaveSuffix(" (1)"))
			Expect(reported()).To(ConsistOf(SatisfyAll(
				HaveField("Name", names[0]),
				HaveField("Description", SatisfyAll(
					ContainSubstring(
						"key %d is `%s.%s`",
						kept.Key(),
						folder.Name,
						kept.Name,
					),
					ContainSubstring("key %d is `%s`", dropped.Key(), dropped.Name),
					ContainSubstring("key %d", lost.Key()),
				)),
			)))
			By("Importing with a plan, which shows each link")
			p := plan(ctx, f, nil)
			MustSucceed(apply(ctx, f, impact.ApplyOptions{Token: p.Token}))
			Expect(reported()).To(HaveLen(1))
		},
	)

	It(
		"Should drop a raw key of a deleted channel on the import route, where a "+
			"schematic once kept it",
		func(ctx SpecContext) {
			k := kinds["schematic"]
			var env imex.Envelope
			Expect(json.Unmarshal([]byte(exportRaw(ctx, k)), &env)).To(Succeed())
			imp := session.NewImport(ctx, l.ImEx, l.Channel, db, uuid.Nil(), readAll)
			write := MustSucceed(imp.Decode(env, "Pressures.json"))
			Expect(imp.Err()).To(Succeed())
			var id resource.ID
			Expect(db.WithTx(ctx, func(tx gorp.Tx) (err error) {
				id, err = write(ctx, tx, fileOf(k, "", readAll).Options)
				return err
			})).To(Succeed())
			Expect(k.links(ctx, id)).
				To(Equal([]channel.Key{kept.Key(), dropped.Key(), 0}))
		},
	)

	It("Should show no path through a group that the subject cannot retrieve", func(
		ctx SpecContext,
	) {
		k := kinds["log"]
		f := fileOf(k, exportRaw(ctx, k), func(id resource.ID) bool {
			return id != folder.ResourceID()
		})
		p := plan(ctx, f, nil)
		i := slices.IndexFunc(p.Entries, func(e impact.Entry) bool {
			return e.Record == kept.ResourceID()
		})
		Expect(i).ToNot(Equal(-1))
		Expect(p.Entries[i].Path).To(BeNil())
		Expect(p.Entries[i].Choices).To(HaveLen(2))
	})

	It("Should name each path that matches no channel, and plan nothing", func(
		ctx SpecContext,
	) {
		k := kinds["log"]
		text := exportRaw(ctx, k)
		text = strings.Replace(
			text,
			fmt.Sprintf(`"channel":%d`, kept.Key()),
			`"channel":"plant.missing"`,
			1,
		)
		Expect(session.PlanImport(
			ctx,
			l.ImEx,
			l.Channel,
			l.Resource,
			db,
			fileOf(k, text, readAll),
			impact.PlanOptions{},
		)).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring(`no channel is at "plant.missing"`)),
		))
	})

	It("Should refuse a file that is not JSON", func(ctx SpecContext) {
		Expect(session.PlanImport(
			ctx,
			l.ImEx,
			l.Channel,
			l.Resource,
			db,
			fileOf(kinds["log"], "{", readAll),
			impact.PlanOptions{},
		)).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("invalid file")),
		))
	})

	It("Should give a pick on the entry of a key of no channel no effect", func(
		ctx SpecContext,
	) {
		k := kinds["log"]
		f := fileOf(k, exportRaw(ctx, k), readAll)
		Expect(plan(ctx, f, map[resource.ID]impact.Effect{
			lost.ResourceID(): impact.EffectDrop,
		})).To(Equal(plan(ctx, f, nil)))
	})

	It("Should refuse a pick that the entry of a live channel does not offer", func(
		ctx SpecContext,
	) {
		k := kinds["log"]
		Expect(session.PlanImport(
			ctx,
			l.ImEx,
			l.Channel,
			l.Resource,
			db,
			fileOf(k, exportRaw(ctx, k), readAll),
			impact.PlanOptions{Picks: map[resource.ID]impact.Effect{
				kept.ResourceID(): impact.EffectDelete,
			}},
		)).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("cannot take delete")),
		))
	})

	Describe("Token", func() {
		It("Should change with the picks, the file, and the import options", func(
			ctx SpecContext,
		) {
			k := kinds["log"]
			f := fileOf(k, exportRaw(ctx, k), readAll)
			base := plan(ctx, f, nil).Token
			Expect(plan(ctx, f, nil).Token).To(Equal(base))
			picked := plan(ctx, f, map[resource.ID]impact.Effect{
				kept.ResourceID(): impact.EffectDrop,
			}).Token
			renamed := f
			renamed.Options.Filename = "Other.json"
			grouped := f
			grouped.Options.Group = new(uuid.New())
			edited := f
			edited.Text = strings.Replace(f.Text, "Pressures", "Temperatures", 1)
			Expect([]string{
				base,
				picked,
				plan(ctx, renamed, nil).Token,
				plan(ctx, grouped, nil).Token,
				plan(ctx, edited, nil).Token,
			}).To(HaveEach(Not(BeEmpty())))
			Expect(picked).ToNot(Equal(base))
			Expect(plan(ctx, renamed, nil).Token).ToNot(Equal(base))
			Expect(plan(ctx, grouped, nil).Token).ToNot(Equal(base))
			Expect(plan(ctx, edited, nil).Token).ToNot(Equal(base))
		})

		It("Should refuse an apply with the token of another plan, and write nothing",
			func(ctx SpecContext) {
				k := kinds["log"]
				f := fileOf(k, exportRaw(ctx, k), readAll)
				stale := plan(ctx, f, nil)
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return l.Channel.NewWriter(tx).Delete(ctx, dropped.Key(), false)
				})).To(Succeed())
				var logs []log.Log
				Expect(l.Log.NewRetrieve().Entries(&logs).Exec(ctx, db)).To(Succeed())
				before := len(logs)
				Expect(apply(ctx, f, impact.ApplyOptions{Token: stale.Token})).Error().
					To(SatisfyAll(
						BeAssignableToTypeOf(impact.PlanChangedError{}),
						MatchError(
							ContainSubstring("the records that the change touches"),
						),
					))
				Expect(l.Log.NewRetrieve().Entries(&logs).Exec(ctx, db)).To(Succeed())
				Expect(logs).To(HaveLen(before))
			})

		It("Should refuse an apply as a changed plan once a picked channel is gone",
			func(ctx SpecContext) {
				k := kinds["log"]
				f := fileOf(k, exportRaw(ctx, k), readAll)
				picks := map[resource.ID]impact.Effect{
					dropped.ResourceID(): impact.EffectDrop,
				}
				stale := plan(ctx, f, picks)
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return l.Channel.NewWriter(tx).Delete(ctx, dropped.Key(), false)
				})).To(Succeed())
				Expect(apply(ctx, f, impact.ApplyOptions{
					Token: stale.Token,
					Picks: picks,
				})).Error().To(BeAssignableToTypeOf(impact.PlanChangedError{}))
			})
	})
})
