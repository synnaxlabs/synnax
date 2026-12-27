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
	"fmt"
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"github.com/synnaxlabs/arc/graph"
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/text"
	arctypes "github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	. "github.com/synnaxlabs/synnax/pkg/service/actions/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	"github.com/synnaxlabs/synnax/pkg/service/lineplot"
	"github.com/synnaxlabs/synnax/pkg/service/log"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/schematic"
	"github.com/synnaxlabs/synnax/pkg/service/schematic/symbol"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/table"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	svclayer "github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/x/defaults"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/spatial"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Channel tombstones", Ordered, func() {
	var (
		layer *service.Layer
		db    *gorp.DB
		proj  project.Project
	)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		node := testutil.NewNode(ctx)
		db = node.DB
		layer = MustOpenContext(svclayer.Open(ctx, node))
		StartRun(layer.Arc.Run)
		proj = project.Project{Name: "Tombstones"}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Project.NewWriter(tx).Create(ctx, &proj)
		})).To(Succeed())
	})

	createFolderIn := func(ctx SpecContext, parent *group.Group) group.Group {
		GinkgoHelper()
		g := group.Group{Name: UniqueChannelName(), Scope: resource.TypeChannel}
		if parent != nil {
			g.Parent = new(parent.ResourceID())
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Group.NewWriter(tx).Create(ctx, &g)
		})).To(Succeed())
		return g
	}
	createFolder := func(ctx SpecContext) group.Group {
		GinkgoHelper()
		return createFolderIn(ctx, nil)
	}

	// createShown creates a channel named name in folder g and shows it in a schematic.
	createShown := func(ctx SpecContext, g group.Group, name string) channel.Channel {
		GinkgoHelper()
		ch := channel.Channel{
			Name:     name,
			DataType: telem.Float32T,
			Virtual:  true,
			Group:    &g.Key,
		}
		var value schematic.ReadoutNodeConfig
		value.SetDefaults()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			if err := layer.Channel.NewWriter(tx).Create(ctx, &ch); err != nil {
				return err
			}
			value.Channel = ch.Key()
			return layer.Schematic.NewWriter(tx).Create(ctx, &schematic.Schematic{
				Name:    uuid.New().String(),
				Project: &proj.Key,
				Nodes: []schematic.Node{{
					Key:    "value",
					Config: schematic.NodeConfig{Variant: value},
				}},
			})
		})).To(Succeed())
		return ch
	}

	// deleteShown creates a channel in folder g, shows it in a schematic, and deletes
	// it.
	deleteShown := func(ctx SpecContext, g group.Group) channel.Channel {
		GinkgoHelper()
		ch := createShown(ctx, g, UniqueChannelName())
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Channel.NewWriter(tx).Delete(ctx, ch.Key(), false)
		})).To(Succeed())
		return ch
	}

	tombstones := func(ctx SpecContext) []channel.Tombstone {
		GinkgoHelper()
		var out []channel.Tombstone
		Expect(
			gorp.BindValues(gorp.NewRetrieve[channel.Key, *channel.Tombstone](), &out).
				Exec(ctx, db),
		).To(Succeed())
		return out
	}

	It(
		"Should delete a channel folder and its tombstones through the group writer",
		func(
			ctx SpecContext,
		) {
			g := createFolder(ctx)
			dead := deleteShown(ctx, g)
			Expect(tombstones(ctx)).To(ContainElement(
				HaveField("Key", dead.Key()),
			))
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return layer.Group.NewWriter(tx).Delete(ctx, g.Key)
			})).To(Succeed())
			Expect(tombstones(ctx)).ToNot(ContainElement(
				HaveField("Key", dead.Key()),
			))
			Expect(MustSucceed(layer.Group.NewRetrieve().
				Where(group.MatchKeys(g.Key)).
				Exists(ctx, db))).To(BeFalse())
		},
	)

	It("Should keep the tombstones of the folders that the delete does not name", func(
		ctx SpecContext,
	) {
		g := createFolder(ctx)
		other := createFolder(ctx)
		kept := deleteShown(ctx, other)
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Group.NewWriter(tx).Delete(ctx, g.Key)
		})).To(Succeed())
		Expect(tombstones(ctx)).To(ContainElement(HaveField("Key", kept.Key())))
	})

	Describe("A folder delete plan", func() {
		It("Should list each tombstone of the folder with its path", func(
			ctx SpecContext,
		) {
			parent := createFolder(ctx)
			g := createFolderIn(ctx, &parent)
			dead := deleteShown(ctx, g)
			plan := MustSucceed(layer.Tree.PlanDelete(ctx, db, []group.Key{g.Key}))
			Expect(plan.Records).To(Equal([]resource.ID{g.ResourceID()}))
			Expect(plan.Entries).To(Equal([]impact.Entry{{
				Record: channel.ResourceID(dead.Key()),
				Effect: impact.EffectDelete,
				Path:   new(parent.Name + "." + g.Name + "." + dead.Name),
			}}))
			Expect(plan.Token).ToNot(BeEmpty())
		})

		It(
			"Should refuse a folder that is not a channel folder",
			func(ctx SpecContext) {
				g := group.Group{
					Name:  UniqueChannelName(),
					Scope: resource.TypeSchematic,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return layer.Group.NewWriter(tx).Create(ctx, &g)
				})).To(Succeed())
				Expect(layer.Tree.PlanDelete(ctx, db, []group.Key{g.Key})).
					Error().To(MatchError(validate.ErrValidation))
			},
		)

		It("Should apply the delete with the token of its plan", func(ctx SpecContext) {
			g := createFolder(ctx)
			dead := deleteShown(ctx, g)
			plan := MustSucceed(layer.Tree.PlanDelete(ctx, db, []group.Key{g.Key}))
			var applied impact.Plan
			Expect(db.WithTx(ctx, func(tx gorp.Tx) (err error) {
				applied, err = layer.Tree.ApplyDelete(
					ctx,
					tx,
					[]group.Key{g.Key},
					plan.Token,
				)
				return err
			})).To(Succeed())
			Expect(applied).To(Equal(plan))
			Expect(tombstones(ctx)).ToNot(ContainElement(HaveField("Key", dead.Key())))
			Expect(MustSucceed(layer.Group.NewRetrieve().
				Where(group.MatchKeys(g.Key)).
				Exists(ctx, db))).To(BeFalse())
		})

		It("Should fail with the new plan when a tombstone joins the folder", func(
			ctx SpecContext,
		) {
			g := createFolder(ctx)
			plan := MustSucceed(layer.Tree.PlanDelete(ctx, db, []group.Key{g.Key}))
			dead := deleteShown(ctx, g)
			err := db.WithTx(ctx, func(tx gorp.Tx) error {
				_, err := layer.Tree.ApplyDelete(
					ctx,
					tx,
					[]group.Key{g.Key},
					plan.Token,
				)
				return err
			})
			changed := MustBeOK(errors.AsType[impact.PlanChangedError](err))
			Expect(changed.Plan.Entries).To(ConsistOf(
				HaveField("Record", channel.ResourceID(dead.Key())),
			))
			Expect(MustSucceed(layer.Group.NewRetrieve().
				Where(group.MatchKeys(g.Key)).
				Exists(ctx, db))).To(BeTrue())
		})
	})

	Describe("A channel delete plan", func() {
		// renameOnto puts ch at the path of name with a plain rename. A create there
		// would heal the tombstone at that path.
		renameOnto := func(ctx SpecContext, ch channel.Channel, name string) {
			GinkgoHelper()
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return layer.Channel.NewWriter(tx).Rename(ctx, ch.Key(), name, false)
			})).To(Succeed())
		}

		It("Should list the tombstone that the delete replaces", func(ctx SpecContext) {
			g := createFolder(ctx)
			dead := deleteShown(ctx, g)
			live := createShown(ctx, g, UniqueChannelName())
			renameOnto(ctx, live, dead.Name)
			plan := MustSucceed(layer.Impact.Plan(
				ctx,
				db,
				[]resource.ID{channel.ResourceID(live.Key())},
				impact.PlanOptions{},
			))
			Expect(plan.Entries).To(ContainElement(impact.Entry{
				Record: channel.ResourceID(dead.Key()),
				Effect: impact.EffectDelete,
				Path:   new(g.Name + "." + dead.Name),
			}))
		})

		It("Should list no tombstone when nothing shows the channel", func(
			ctx SpecContext,
		) {
			g := createFolder(ctx)
			dead := deleteShown(ctx, g)
			live := channel.Channel{
				Name:     UniqueChannelName(),
				DataType: telem.Float32T,
				Virtual:  true,
				Group:    &g.Key,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return layer.Channel.NewWriter(tx).Create(ctx, &live)
			})).To(Succeed())
			renameOnto(ctx, live, dead.Name)
			plan := MustSucceed(layer.Impact.Plan(
				ctx,
				db,
				[]resource.ID{channel.ResourceID(live.Key())},
				impact.PlanOptions{},
			))
			Expect(plan.Entries).To(BeEmpty())
		})
	})

	// deleteInSchematic creates a channel in folder g that a schematic shows and
	// deletes it, so a tombstone keeps its path.
	deleteInSchematic := func(
		ctx SpecContext,
		g group.Group,
	) (channel.Channel, schematic.Schematic) {
		GinkgoHelper()
		dead := channel.Channel{
			Name:     UniqueChannelName(),
			DataType: telem.Float32T,
			Virtual:  true,
			Group:    &g.Key,
		}
		var value schematic.ReadoutNodeConfig
		value.SetDefaults()
		sch := schematic.Schematic{Name: uuid.New().String(), Project: &proj.Key}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			if err := layer.Channel.NewWriter(tx).Create(ctx, &dead); err != nil {
				return err
			}
			value.Channel = dead.Key()
			sch.Nodes = []schematic.Node{{
				Key:    "value",
				Config: schematic.NodeConfig{Variant: value},
			}}
			return layer.Schematic.NewWriter(tx).Create(ctx, &sch)
		})).To(Succeed())
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Channel.NewWriter(tx).Delete(ctx, dead.Key(), false)
		})).To(Succeed())
		return dead, sch
	}
	// expectShows checks that sch shows only the channel with key k.
	expectShows := func(ctx SpecContext, sch schematic.Schematic, k channel.Key) {
		GinkgoHelper()
		var stored schematic.Schematic
		Expect(layer.Schematic.NewRetrieve().
			Where(schematic.MatchKeys(sch.Key)).
			Entry(&stored).
			Exec(ctx, db)).To(Succeed())
		Expect(stored.Nodes).To(HaveLen(1))
		Expect(stored.Nodes[0].Config.Variant).To(HaveField("Channel", k))
	}

	It("Should heal a schematic's link onto a channel made at a tombstone path", func(
		ctx SpecContext,
	) {
		g := createFolder(ctx)
		dead, sch := deleteInSchematic(ctx, g)
		live := channel.Channel{
			Name:     dead.Name,
			DataType: telem.Float32T,
			Virtual:  true,
			Group:    &g.Key,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Channel.NewWriter(tx).Create(ctx, &live)
		})).To(Succeed())
		expectShows(ctx, sch, live.Key())
		Expect(tombstones(ctx)).ToNot(ContainElement(HaveField("Key", dead.Key())))
	})

	It(
		"Should heal the extra channels of a table's sparkline onto a channel made at a "+
			"tombstone path",
		func(ctx SpecContext) {
			g := createFolder(ctx)
			create := func(name string) channel.Channel {
				GinkgoHelper()
				ch := channel.Channel{
					Name:     name,
					DataType: telem.Float32T,
					Virtual:  true,
					Group:    &g.Key,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return layer.Channel.NewWriter(tx).Create(ctx, &ch)
				})).To(Succeed())
				return ch
			}
			dead, kept := create(UniqueChannelName()), create(UniqueChannelName())
			t := defaults.Fill(table.Table{
				Name:    uuid.New().String(),
				Project: &proj.Key,
				Columns: []table.Column{{Key: "column", Size: 72}},
				Rows: []table.Row{{Key: "row", Size: 36, Cells: []table.Cell{
					{
						Key: "cell",
						Config: defaults.Fill(
							table.CellConfig{Variant: table.ReadoutCellConfig{
								Sparkline: table.Sparkline{
									Channels: []channel.Key{dead.Key(), kept.Key()},
								},
							}},
						),
					},
				}}},
			})
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return layer.Table.NewWriter(tx).Create(ctx, &t)
			})).To(Succeed())
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return layer.Channel.NewWriter(tx).Delete(ctx, dead.Key(), false)
			})).To(Succeed())
			live := create(dead.Name)
			var res table.Table
			Expect(layer.Table.NewRetrieve().
				Where(table.MatchKeys(t.Key)).
				Entry(&res).
				Exec(ctx, db)).To(Succeed())
			cell, ok := res.Rows[0].Cells[0].Config.Variant.(table.ReadoutCellConfig)
			Expect(ok).To(BeTrue())
			Expect(
				cell.Sparkline.Channels,
			).To(Equal([]channel.Key{live.Key(), kept.Key()}))
		},
	)

	Describe("Line plot and log heals", func() {
		create := func(ctx SpecContext, g *group.Key, name string) channel.Channel {
			GinkgoHelper()
			ch := channel.Channel{
				Name:     name,
				DataType: telem.Float32T,
				Virtual:  true,
				Group:    g,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return layer.Channel.NewWriter(tx).Create(ctx, &ch)
			})).To(Succeed())
			return ch
		}
		deleteAll := func(ctx SpecContext, chs ...channel.Channel) {
			GinkgoHelper()
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return Delete(ctx, layer.Channel, tx, channel.KeysFromChannels(chs)...)
			})).To(Succeed())
		}
		// moveOnto moves ch into g, where a deleted channel has its name.
		moveOnto := func(ctx SpecContext, ch channel.Channel, g group.Key) {
			GinkgoHelper()
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				_, err := layer.Tree.Apply(
					ctx, tx, layer.Tree.Move([]channel.Key{ch.Key()}, &g), nil,
					impact.ApplyOptions{},
				)
				return err
			})).To(Succeed())
		}
		createPlot := func(
			ctx SpecContext, chs lineplot.Channels, lines ...lineplot.Line,
		) lineplot.LinePlot {
			GinkgoHelper()
			plot := defaults.Fill(lineplot.LinePlot{
				Name: uuid.New().
					String(),
				Project:  &proj.Key,
				Channels: chs,
				Lines:    lines,
			})
			if chs.X1 != nil {
				plot.Axes.X1.Kind = lineplot.XAxisKind{
					Variant: lineplot.ValueXAxisKind{},
				}
				plot.Axes.X1.Bounds = &spatial.ClosedBounds{Lower: 1, Upper: 2}
				plot.Axes.X1.ManualBounds = lineplot.ManualBounds{
					Lower: true, Upper: true,
				}
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return layer.LinePlot.NewWriter(tx).Create(ctx, &plot)
			})).To(Succeed())
			return plot
		}
		retrievePlot := func(ctx SpecContext, k lineplot.Key) lineplot.LinePlot {
			GinkgoHelper()
			var p lineplot.LinePlot
			Expect(layer.LinePlot.NewRetrieve().
				Where(lineplot.MatchKeys(k)).
				Entry(&p).
				Exec(ctx, db)).To(Succeed())
			return p
		}
		createLog := func(ctx SpecContext, entries ...log.ChannelEntry) log.Log {
			GinkgoHelper()
			l := defaults.Fill(log.Log{
				Name: uuid.New().String(), Project: &proj.Key, Channels: entries,
			})
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return layer.Log.NewWriter(tx).Create(ctx, &l)
			})).To(Succeed())
			return l
		}
		retrieveLog := func(ctx SpecContext, k log.Key) log.Log {
			GinkgoHelper()
			var l log.Log
			Expect(layer.Log.NewRetrieve().
				Where(log.MatchKeys(k)).
				Entry(&l).
				Exec(ctx, db)).To(Succeed())
			return l
		}

		It("Should move a plot's axes and styled lines onto channels made again", func(
			ctx SpecContext,
		) {
			g := createFolder(ctx)
			x := create(ctx, &g.Key, UniqueChannelName())
			gone := create(ctx, &g.Key, UniqueChannelName())
			kept := create(ctx, &g.Key, UniqueChannelName())
			plot := createPlot(ctx, lineplot.Channels{
				X1: new(x.Key()),
				Y1: []channel.Key{gone.Key(), kept.Key()},
				Y2: []channel.Key{gone.Key()},
			}, lineplot.Line{
				YAxis:       lineplot.YAxisKeyY1,
				YChannel:    gone.Key(),
				StrokeWidth: 7,
			}, lineplot.Line{
				YAxis:       lineplot.YAxisKeyY2,
				YChannel:    gone.Key(),
				StrokeWidth: 8,
			})
			deleteAll(ctx, x, gone)
			rec := &Recorder[lineplot.Key, lineplot.Action]{}
			DeferCleanup(layer.LinePlot.OnAction(rec.Record))
			live := create(ctx, &g.Key, gone.Name)
			liveX := create(ctx, &g.Key, x.Name)
			res := retrievePlot(ctx, plot.Key)
			Expect(res.Channels).To(Equal(lineplot.Channels{
				X1: new(liveX.Key()),
				Y1: []channel.Key{live.Key(), kept.Key()},
				Y2: []channel.Key{live.Key()},
			}))
			Expect(res.Axes.X1).To(Equal(plot.Axes.X1))
			styleOf := func(axis lineplot.YAxisKey, y channel.Key, width float64) any {
				return SatisfyAll(
					HaveField("YAxis", axis),
					HaveField("YChannel", y),
					HaveField("StrokeWidth", width),
				)
			}
			Expect(res.Lines).To(HaveExactElements(
				styleOf(lineplot.YAxisKeyY1, live.Key(), 7),
				styleOf(lineplot.YAxisKeyY1, kept.Key(), plot.Lines[1].StrokeWidth),
				styleOf(lineplot.YAxisKeyY2, live.Key(), 8),
			))
			seen := rec.Snapshot()
			Expect(seen).To(HaveLen(2))
			Expect(seen[1].Key).To(Equal(plot.Key))
			Expect(seen[1].Actions).To(HaveLen(1))
			Expect(seen[1].Actions[0].Create.LinePlot).To(Equal(res))
		})

		It("Should plot against time once a timestamp channel takes the x1 path", func(
			ctx SpecContext,
		) {
			g := createFolder(ctx)
			x := create(ctx, &g.Key, UniqueChannelName())
			y := create(ctx, &g.Key, UniqueChannelName())
			plot := createPlot(ctx, lineplot.Channels{
				X1: new(x.Key()), Y1: []channel.Key{y.Key()},
			})
			deleteAll(ctx, x)
			index := channel.Channel{
				Name:     x.Name,
				DataType: telem.TimestampT,
				Group:    &g.Key,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return layer.Channel.NewWriter(tx).Create(ctx, &index)
			})).To(Succeed())
			res := retrievePlot(ctx, plot.Key)
			Expect(res.Channels.X1).To(HaveValue(Equal(index.Key())))
			Expect(res.Axes.X1.Kind).To(Equal(lineplot.XAxisKind{
				Variant: lineplot.TimeXAxisKind{Mode: lineplot.TimeModeAbsolute},
			}))
			Expect(res.Axes.X1.Bounds).To(BeNil())
			Expect(res.Axes.X1.ManualBounds).To(Equal(lineplot.ManualBounds{}))
		})

		It("Should keep one line, with its own style, on an axis that already plots "+
			"the channel", func(ctx SpecContext) {
			g := createFolder(ctx)
			dead := create(ctx, &g.Key, UniqueChannelName())
			live := create(ctx, nil, dead.Name)
			styled := func(k channel.Key, width float64) lineplot.Line {
				return lineplot.Line{
					YAxis: lineplot.YAxisKeyY1, YChannel: k, StrokeWidth: width,
				}
			}
			plot := createPlot(
				ctx,
				lineplot.Channels{Y1: []channel.Key{dead.Key(), live.Key()}},
				styled(dead.Key(), 7),
				styled(live.Key(), 8),
			)
			deleteAll(ctx, dead)
			moveOnto(ctx, live, g.Key)
			res := retrievePlot(ctx, plot.Key)
			Expect(res.Channels.Y1).To(Equal([]channel.Key{live.Key()}))
			Expect(res.Lines).To(HaveExactElements(SatisfyAll(
				HaveField("YChannel", live.Key()),
				HaveField("StrokeWidth", 8.0),
			)))
		})

		It("Should move a log's entry onto a channel made again and keep its alias",
			func(ctx SpecContext) {
				g := createFolder(ctx)
				gone := create(ctx, &g.Key, UniqueChannelName())
				kept := create(ctx, &g.Key, UniqueChannelName())
				l := createLog(
					ctx,
					log.ChannelEntry{Channel: gone.Key(), Alias: "gone"},
					log.ChannelEntry{Channel: kept.Key(), Alias: "kept"},
				)
				deleteAll(ctx, gone)
				rec := &Recorder[log.Key, log.Action]{}
				DeferCleanup(layer.Log.OnAction(rec.Record))
				live := create(ctx, &g.Key, gone.Name)
				res := retrieveLog(ctx, l.Key)
				Expect(res.Channels).To(HaveExactElements(
					SatisfyAll(
						HaveField("Channel", live.Key()),
						HaveField("Alias", "gone"),
					),
					SatisfyAll(
						HaveField("Channel", kept.Key()),
						HaveField("Alias", "kept"),
					),
				))
				seen := rec.Snapshot()
				Expect(seen).To(HaveLen(1))
				Expect(seen[0].Key).To(Equal(l.Key))
				Expect(seen[0].Actions).To(HaveLen(1))
				Expect(seen[0].Actions[0].Create.Log).To(Equal(res))
			})

		It("Should keep one entry of a log that already shows the channel", func(
			ctx SpecContext,
		) {
			g := createFolder(ctx)
			dead := create(ctx, &g.Key, UniqueChannelName())
			live := create(ctx, nil, dead.Name)
			l := createLog(
				ctx,
				log.ChannelEntry{Channel: dead.Key(), Alias: "dead"},
				log.ChannelEntry{Channel: live.Key(), Alias: "live"},
			)
			deleteAll(ctx, dead)
			moveOnto(ctx, live, g.Key)
			Expect(retrieveLog(ctx, l.Key).Channels).To(HaveExactElements(SatisfyAll(
				HaveField("Channel", live.Key()),
				HaveField("Alias", "live"),
			)))
		})
	})

	// deleteWith creates a channel in folder g that a schematic shows in a value node
	// and commands from the node that command makes for the channel's key, and deletes
	// it, so a tombstone keeps its path.
	deleteWith := func(
		ctx SpecContext,
		g group.Group,
		command func(channel.Key) schematic.NodeConfig,
	) (channel.Channel, schematic.Schematic) {
		GinkgoHelper()
		dead := channel.Channel{
			Name:     UniqueChannelName(),
			DataType: telem.Float32T,
			Virtual:  true,
			Group:    &g.Key,
		}
		var value schematic.ReadoutNodeConfig
		value.SetDefaults()
		sch := schematic.Schematic{Name: uuid.New().String(), Project: &proj.Key}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			if err := layer.Channel.NewWriter(tx).Create(ctx, &dead); err != nil {
				return err
			}
			value.Channel = dead.Key()
			sch.Nodes = []schematic.Node{
				{Key: "value", Config: schematic.NodeConfig{Variant: value}},
				{Key: "command", Config: command(dead.Key())},
			}
			return layer.Schematic.NewWriter(tx).Create(ctx, &sch)
		})).To(Succeed())
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Channel.NewWriter(tx).Delete(ctx, dead.Key(), false)
		})).To(Succeed())
		return dead, sch
	}
	button := func(k channel.Key) schematic.NodeConfig {
		var b schematic.ButtonNodeConfig
		b.SetDefaults()
		b.CommandChannel = k
		return schematic.NodeConfig{Variant: b}
	}
	buttonCommand := func(c schematic.NodeConfig) channel.Key {
		GinkgoHelper()
		b, ok := c.Variant.(schematic.ButtonNodeConfig)
		Expect(ok).To(BeTrue())
		return b.CommandChannel
	}
	// createSymbol creates a custom symbol with the number state "level" and the
	// command "vent".
	createSymbol := func(ctx SpecContext) symbol.Symbol {
		GinkgoHelper()
		sym := defaults.Fill(symbol.Symbol{
			Name: uuid.New().String(),
			Data: symbol.Spec{
				Drawing: symbol.Drawing{Variant: symbol.SVGDrawing{Markup: "<svg/>"}},
				States: []symbol.State{{Variant: symbol.NumberState{
					BaseState: symbol.BaseState{Key: "level", Name: "Level"},
				}}},
				Commands: []symbol.Command{{
					Key:  "vent",
					Name: "Vent",
					Value: symbol.CommandValue{
						Variant: symbol.FixedCommandValue{Value: 1},
					},
				}},
			},
		})
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Schematic.Symbol.NewWriter(tx).Create(ctx, &sym)
		})).To(Succeed())
		return sym
	}
	// expectNodes checks that sch shows the channel shown in its value node and that
	// commandOf reads the channel commanded in its command node.
	expectNodes := func(
		ctx SpecContext,
		sch schematic.Schematic,
		shown, commanded channel.Key,
		commandOf func(schematic.NodeConfig) channel.Key,
	) {
		GinkgoHelper()
		var stored schematic.Schematic
		Expect(layer.Schematic.NewRetrieve().
			Where(schematic.MatchKeys(sch.Key)).
			Entry(&stored).
			Exec(ctx, db)).To(Succeed())
		Expect(stored.Nodes).To(HaveLen(2))
		Expect(stored.Nodes[0].Config.Variant).To(HaveField("Channel", shown))
		Expect(commandOf(stored.Nodes[1].Config)).To(Equal(commanded))
	}

	DescribeTable(
		"Should leave a command field on a deleted channel when a create heals its path",
		func(
			ctx SpecContext,
			command func(SpecContext) (
				func(channel.Key) schematic.NodeConfig,
				func(schematic.NodeConfig) channel.Key,
			),
		) {
			g := createFolder(ctx)
			nodeOf, commandOf := command(ctx)
			dead, sch := deleteWith(ctx, g, nodeOf)
			live := channel.Channel{
				Name:     dead.Name,
				DataType: telem.Float32T,
				Virtual:  true,
				Group:    &g.Key,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return layer.Channel.NewWriter(tx).Create(ctx, &live)
			})).To(Succeed())
			expectNodes(ctx, sch, live.Key(), dead.Key(), commandOf)
		},
		Entry("a button's command channel", func(SpecContext) (
			func(channel.Key) schematic.NodeConfig,
			func(schematic.NodeConfig) channel.Key,
		) {
			return button, buttonCommand
		}),
		Entry("an equipment symbol's command", func(ctx SpecContext) (
			func(channel.Key) schematic.NodeConfig,
			func(schematic.NodeConfig) channel.Key,
		) {
			sym := createSymbol(ctx)
			return func(k channel.Key) schematic.NodeConfig {
					return defaults.Fill(schematic.NodeConfig{
						Variant: schematic.SymbolNodeConfig{
							Spec: symbol.Ref{Variant: symbol.CustomRef{Key: sym.Key}},
							Commands: []schematic.CommandBinding{
								{Key: "vent", Channel: k},
							},
						},
					})
				}, func(c schematic.NodeConfig) channel.Key {
					GinkgoHelper()
					s, ok := c.Variant.(schematic.SymbolNodeConfig)
					Expect(ok).To(BeTrue())
					return s.Commands[0].Channel
				}
		}),
		Entry("an equipment symbol's state command", func(ctx SpecContext) (
			func(channel.Key) schematic.NodeConfig,
			func(schematic.NodeConfig) channel.Key,
		) {
			sym := createSymbol(ctx)
			return func(k channel.Key) schematic.NodeConfig {
					return defaults.Fill(schematic.NodeConfig{
						Variant: schematic.SymbolNodeConfig{
							Spec: symbol.Ref{Variant: symbol.CustomRef{Key: sym.Key}},
							States: []schematic.StateBinding{{
								Key: "level",
								Source: &schematic.Source{
									Variant: schematic.ChannelSource{Command: &k},
								},
							}},
						},
					})
				}, func(c schematic.NodeConfig) channel.Key {
					GinkgoHelper()
					s, ok := c.Variant.(schematic.SymbolNodeConfig)
					Expect(ok).To(BeTrue())
					src, ok := s.States[0].Source.Variant.(schematic.ChannelSource)
					Expect(ok).To(BeTrue())
					return *src.Command
				}
		}),
	)

	It("Should plan a move's heal of a schematic as a retarget that leaves its "+
		"button's command", func(ctx SpecContext) {
		g := createFolder(ctx)
		dead, sch := deleteWith(ctx, g, button)
		live := channel.Channel{
			Name:     dead.Name,
			DataType: telem.Float32T,
			Virtual:  true,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Channel.NewWriter(tx).Create(ctx, &live)
		})).To(Succeed())
		keys := []channel.Key{live.Key()}
		planned := MustSucceed(layer.Tree.Plan(
			ctx,
			db,
			layer.Tree.Move(keys, &g.Key),
			nil,
			impact.PlanOptions{},
		))
		Expect(planned.Entries).To(ContainElement(SatisfyAll(
			HaveField("Record", schematic.ResourceID(sch.Key)),
			HaveField("Effect", impact.EffectRetarget),
		)))
		Expect(planned.Kept).To(BeZero())
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			_, err := layer.Tree.Apply(
				ctx,
				tx,
				layer.Tree.Move(keys, &g.Key),
				nil,
				impact.ApplyOptions{Token: planned.Token},
			)
			return err
		})).To(Succeed())
		expectNodes(ctx, sch, live.Key(), dead.Key(), buttonCommand)
	})

	It("Should count a schematic whose only link to a deleted channel is a "+
		"button's command as kept", func(ctx SpecContext) {
		g := createFolder(ctx)
		dead := channel.Channel{
			Name:     UniqueChannelName(),
			DataType: telem.Float32T,
			Virtual:  true,
			Group:    &g.Key,
		}
		var button schematic.ButtonNodeConfig
		button.SetDefaults()
		sch := schematic.Schematic{Name: uuid.New().String(), Project: &proj.Key}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			if err := layer.Channel.NewWriter(tx).Create(ctx, &dead); err != nil {
				return err
			}
			button.CommandChannel = dead.Key()
			sch.Nodes = []schematic.Node{
				{Key: "button", Config: schematic.NodeConfig{Variant: button}},
			}
			return layer.Schematic.NewWriter(tx).Create(ctx, &sch)
		})).To(Succeed())
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Channel.NewWriter(tx).Delete(ctx, dead.Key(), false)
		})).To(Succeed())
		live := channel.Channel{
			Name:     dead.Name,
			DataType: telem.Float32T,
			Virtual:  true,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Channel.NewWriter(tx).Create(ctx, &live)
		})).To(Succeed())
		planned := MustSucceed(layer.Tree.Plan(
			ctx,
			db,
			layer.Tree.Move([]channel.Key{live.Key()}, &g.Key),
			nil,
			impact.PlanOptions{},
		))
		Expect(planned.Entries).ToNot(ContainElement(
			HaveField("Record", schematic.ResourceID(sch.Key)),
		))
		Expect(planned.Kept).To(BeEquivalentTo(1))
	})

	It("Should heal a schematic's link onto a channel that an ungroup moves", func(
		ctx SpecContext,
	) {
		p := createFolder(ctx)
		g := createFolderIn(ctx, &p)
		dead, sch := deleteInSchematic(ctx, p)
		live := channel.Channel{
			Name:     dead.Name,
			DataType: telem.Float32T,
			Virtual:  true,
			Group:    &g.Key,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Channel.NewWriter(tx).Create(ctx, &live)
		})).To(Succeed())
		expectShows(ctx, sch, dead.Key())
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			_, err := layer.Tree.ApplyUngroup(ctx, tx, []group.Key{g.Key}, nil, nil, "")
			return err
		})).To(Succeed())
		expectShows(ctx, sch, live.Key())
		Expect(tombstones(ctx)).ToNot(ContainElement(HaveField("Key", dead.Key())))
	})

	Describe("Calculation heals", func() {
		createIn := func(
			ctx SpecContext,
			g group.Group,
			name string,
			dt telem.DataType,
		) channel.Channel {
			GinkgoHelper()
			ch := channel.Channel{
				Name:     name,
				DataType: dt,
				Virtual:  true,
				Group:    &g.Key,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return layer.Channel.NewWriter(tx).Create(ctx, &ch)
			})).To(Succeed())
			return ch
		}
		// pathIn returns the path of ch in the top-level folder g.
		pathIn := func(g group.Group, ch channel.Channel) string {
			return g.Name + "." + ch.Name
		}
		del := func(ctx SpecContext, key channel.Key) {
			GinkgoHelper()
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return layer.Channel.NewWriter(tx).Delete(ctx, key, false)
			})).To(Succeed())
		}
		createOutput := func(
			ctx SpecContext,
			c *calculation.Calculation,
			name string,
			g *group.Key,
		) error {
			return db.WithTx(ctx, func(tx gorp.Tx) error {
				_, err := layer.Calculation.NewWriter(tx).
					CreateOutput(ctx, c, channel.Channel{Name: name, Group: g})
				return err
			})
		}
		stored := func(ctx SpecContext, key calculation.Key) calculation.Calculation {
			GinkgoHelper()
			var c calculation.Calculation
			Expect(layer.Calculation.NewRetrieve().
				Where(calculation.MatchKeys(key)).
				Entry(&c).
				Exec(ctx, db)).To(Succeed())
			return c
		}
		resetOn := func(reset channel.Key) []calculation.Operation {
			return []calculation.Operation{{Variant: calculation.AvgOperation{
				Window: calculation.Window{Reset: &reset},
			}}}
		}

		It("Should keep a calculation valid when a heal moves its primary", func(
			ctx SpecContext,
		) {
			g := createFolder(ctx)
			dead := createIn(ctx, g, UniqueChannelName(), telem.Float32T)
			c := calculation.Calculation{
				Expression: fmt.Sprintf("return %s * 2", pathIn(g, dead)),
				Primary:    new(dead.Key()),
			}
			Expect(createOutput(ctx, &c, UniqueChannelName(), nil)).To(Succeed())
			del(ctx, dead.Key())
			live := createIn(ctx, g, dead.Name, telem.Float32T)
			healed := stored(ctx, c.Key)
			Expect(healed.Primary).To(HaveValue(Equal(live.Key())))
			Expect(healed.Reads).To(Equal([]channel.Key{live.Key()}))
		})

		It(
			"Should move the reset of a calculation onto a channel made at its path",
			func(
				ctx SpecContext,
			) {
				g := createFolder(ctx)
				in := createIn(ctx, g, UniqueChannelName(), telem.Float32T)
				dead := createIn(ctx, g, UniqueChannelName(), telem.BooleanT)
				c := calculation.Calculation{
					Expression: fmt.Sprintf("return %s * 2", pathIn(g, in)),
					Operations: resetOn(dead.Key()),
				}
				Expect(createOutput(ctx, &c, UniqueChannelName(), nil)).To(Succeed())
				del(ctx, dead.Key())
				live := createIn(ctx, g, dead.Name, telem.BooleanT)
				Expect(stored(ctx, c.Key).Operations).To(Equal(resetOn(live.Key())))
			},
		)

		It(
			"Should count a calculation in a delete plan after a heal of its read",
			func(ctx SpecContext) {
				g := createFolder(ctx)
				dead := createIn(ctx, g, UniqueChannelName(), telem.Float32T)
				c := calculation.Calculation{
					Expression: fmt.Sprintf("return %s * 2", pathIn(g, dead)),
				}
				Expect(createOutput(ctx, &c, UniqueChannelName(), nil)).To(Succeed())
				del(ctx, dead.Key())
				live := createIn(ctx, g, dead.Name, telem.Float32T)
				Expect(stored(ctx, c.Key).Reads).To(Equal([]channel.Key{live.Key()}))
				plan := MustSucceed(layer.Impact.Plan(
					ctx,
					db,
					[]resource.ID{channel.ResourceID(live.Key())},
					impact.PlanOptions{},
				))
				Expect(plan.Entries).To(BeEmpty())
				Expect(plan.Kept).To(Equal(uint32(1)))
			},
		)

		// failure returns the description of the error status of the calculation with
		// key k, or "" when it has none.
		failure := func(ctx SpecContext, k calculation.Key) string {
			GinkgoHelper()
			var statuses []calculation.Status
			Expect(layer.Status.NewRetrieve[struct{}]().
				Where(status.MatchOwners[struct{}](calculation.ResourceID(k))).
				Entries(&statuses).
				Exec(ctx, db)).To(Succeed())
			for _, s := range statuses {
				if s.Variant == status.VariantError {
					return s.Description
				}
			}
			return ""
		}

		It("Should heal one of two deleted reads of a calculation", func(
			ctx SpecContext,
		) {
			g := createFolder(ctx)
			a := createIn(ctx, g, UniqueChannelName(), telem.Float32T)
			b := createIn(ctx, g, UniqueChannelName(), telem.Float32T)
			c := calculation.Calculation{
				Expression: fmt.Sprintf("return %s + %s", pathIn(g, a), pathIn(g, b)),
			}
			Expect(createOutput(ctx, &c, UniqueChannelName(), nil)).To(Succeed())
			del(ctx, a.Key())
			del(ctx, b.Key())
			liveA := createIn(ctx, g, a.Name, telem.Float32T)
			Expect(stored(ctx, c.Key).Reads).To(ConsistOf(liveA.Key(), b.Key()))
			Eventually(func() string { return failure(ctx, c.Key) }).
				WithTimeout(2 * time.Second).
				Should(ContainSubstring(b.Name))
			liveB := createIn(ctx, g, b.Name, telem.Float32T)
			Expect(stored(ctx, c.Key).Reads).To(ConsistOf(liveA.Key(), liveB.Key()))
			Eventually(func() string { return failure(ctx, c.Key) }).
				WithTimeout(2 * time.Second).
				Should(BeEmpty())
		})

		It("Should move the primary of a calculation that does not compile", func(
			ctx SpecContext,
		) {
			g := createFolder(ctx)
			a := createIn(ctx, g, UniqueChannelName(), telem.Float32T)
			b := createIn(ctx, g, UniqueChannelName(), telem.Float32T)
			c := calculation.Calculation{
				Expression: fmt.Sprintf("return %s + %s", pathIn(g, a), pathIn(g, b)),
				Primary:    new(a.Key()),
			}
			Expect(createOutput(ctx, &c, UniqueChannelName(), nil)).To(Succeed())
			del(ctx, a.Key())
			del(ctx, b.Key())
			liveA := createIn(ctx, g, a.Name, telem.Float32T)
			healed := stored(ctx, c.Key)
			Expect(healed.Primary).To(HaveValue(Equal(liveA.Key())))
			Expect(healed.Reads).To(ConsistOf(liveA.Key(), b.Key()))
		})

		It("Should heal a read onto a channel of a type the expression refuses", func(
			ctx SpecContext,
		) {
			g := createFolder(ctx)
			dead := createIn(ctx, g, UniqueChannelName(), telem.Float32T)
			c := calculation.Calculation{
				Expression: fmt.Sprintf("return %s * 2", pathIn(g, dead)),
			}
			Expect(createOutput(ctx, &c, UniqueChannelName(), nil)).To(Succeed())
			del(ctx, dead.Key())
			live := createIn(ctx, g, dead.Name, telem.StringT)
			Expect(stored(ctx, c.Key).Reads).To(Equal([]channel.Key{live.Key()}))
			Eventually(func() string { return failure(ctx, c.Key) }).
				WithTimeout(2 * time.Second).
				Should(ContainSubstring("cannot use str"))
		})

		It("Should refuse an ungroup that heals a reset into a cycle while a read is "+
			"missing", func(ctx SpecContext) {
			p := createFolder(ctx)
			g := createFolderIn(ctx, &p)
			in := createIn(ctx, p, UniqueChannelName(), telem.Float32T)
			dead := createIn(ctx, p, UniqueChannelName(), telem.BooleanT)
			c := calculation.Calculation{
				Expression: fmt.Sprintf("return %s * 2", pathIn(p, in)),
				Operations: resetOn(dead.Key()),
			}
			outputName := UniqueChannelName()
			Expect(createOutput(ctx, &c, outputName, nil)).To(Succeed())
			del(ctx, in.Key())
			del(ctx, dead.Key())
			loop := calculation.Calculation{
				Expression: fmt.Sprintf("return %s > 3", outputName),
			}
			Expect(createOutput(ctx, &loop, dead.Name, &g.Key)).To(Succeed())
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				_, err := layer.Tree.ApplyUngroup(
					ctx,
					tx,
					[]group.Key{g.Key},
					nil,
					nil,
					"",
				)
				return err
			})).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("read each other")),
			))
			Expect(stored(ctx, c.Key).Operations).To(Equal(resetOn(dead.Key())))
			Expect(tombstones(ctx)).To(ContainElement(HaveField("Key", dead.Key())))
		})

		It(
			"Should refuse a channel at the path of a reset that would read itself",
			func(
				ctx SpecContext,
			) {
				g := createFolder(ctx)
				in := createIn(ctx, g, UniqueChannelName(), telem.Float32T)
				dead := createIn(ctx, g, UniqueChannelName(), telem.BooleanT)
				c := calculation.Calculation{
					Expression: fmt.Sprintf("return %s * 2", pathIn(g, in)),
					Operations: resetOn(dead.Key()),
				}
				outputName := UniqueChannelName()
				Expect(createOutput(ctx, &c, outputName, nil)).To(Succeed())
				del(ctx, dead.Key())
				loop := calculation.Calculation{
					Expression: fmt.Sprintf("return %s > 3", outputName),
				}
				Expect(createOutput(ctx, &loop, dead.Name, &g.Key)).To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring("read each other")),
				))
				Expect(stored(ctx, c.Key).Operations).To(Equal(resetOn(dead.Key())))
				Expect(tombstones(ctx)).To(ContainElement(HaveField("Key", dead.Key())))
			},
		)
	})

	Describe("Arc heals", func() {
		// createChannelsIn creates a channel in folder g, or at the top level when g is
		// nil, for each of names.
		createChannelsIn := func(
			ctx SpecContext,
			g *group.Key,
			names ...string,
		) []channel.Channel {
			GinkgoHelper()
			channels := make([]channel.Channel, len(names))
			for i, name := range names {
				channels[i] = channel.Channel{
					Name:     name,
					DataType: telem.Float64T,
					Virtual:  true,
					Group:    g,
				}
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return layer.Channel.NewWriter(tx).CreateMany(ctx, &channels)
			})).To(Succeed())
			return channels
		}
		createChannels := func(ctx SpecContext, names ...string) []channel.Channel {
			GinkgoHelper()
			return createChannelsIn(ctx, nil, names...)
		}
		deleteChannels := func(ctx SpecContext, channels ...channel.Channel) {
			GinkgoHelper()
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				w := layer.Channel.NewWriter(tx)
				for _, ch := range channels {
					if err := w.Delete(ctx, ch.Key(), false); err != nil {
						return err
					}
				}
				return nil
			})).To(Succeed())
		}
		createArc := func(ctx SpecContext, src arc.Source) arc.Key {
			GinkgoHelper()
			a := arc.Arc{Variant: arc.AutomationArc{Base: arc.Base{
				Name:   UniqueChannelName(),
				Source: src,
			}}}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return layer.Arc.NewWriter(tx).Create(ctx, &a)
			})).To(Succeed())
			return a.Base().Key
		}
		retrieveArc := func(ctx SpecContext, k arc.Key) arc.Base {
			GinkgoHelper()
			var a arc.Arc
			Expect(layer.Arc.NewRetrieve().
				Where(arc.MatchKeys(k)).
				Entry(&a).
				Exec(ctx, db)).To(Succeed())
			return a.Base()
		}
		graphInputs := func(ctx SpecContext, k arc.Key) map[string]msgpack.EncodedJSON {
			GinkgoHelper()
			src, ok := retrieveArc(ctx, k).Source.Variant.(arc.GraphSource)
			Expect(ok).To(BeTrue())
			return src.Graph.Inputs
		}
		holdsChannel := func(k channel.Key) types.GomegaMatcher {
			return HaveKeyWithValue("channel", BeNumerically("==", k))
		}
		// healText creates a text Arc that reads two channels and writes two, waits for
		// its lists, deletes the first channel it reads and the first it writes, and
		// makes one at each path in one transaction. It returns the Arc's key, the Arc
		// before the delete, the Arc in the transaction of the heal, and the channels
		// it made at the read path and the write path.
		healText := func(
			ctx SpecContext,
		) (arc.Key, arc.Base, arc.Base, []channel.Channel) {
			GinkgoHelper()
			made := createChannels(
				ctx,
				UniqueChannelName(),
				UniqueChannelName(),
				UniqueChannelName(),
				UniqueChannelName(),
			)
			k := createArc(ctx, arc.Source{Variant: arc.TextSource{Text: text.Text{
				Raw: made[0].Name + " * 2.0 -> " + made[2].Name + "\n" +
					made[1].Name + " * 2.0 -> " + made[3].Name,
			}}})
			reads := []channel.Key{made[0].Key(), made[1].Key()}
			writes := []channel.Key{made[2].Key(), made[3].Key()}
			Eventually(func(g Gomega) {
				b := retrieveArc(ctx, k)
				g.Expect(b.Reads).To(Equal(reads))
				g.Expect(b.Writes).To(Equal(writes))
			}).WithTimeout(10 * time.Second).Should(Succeed())
			before := retrieveArc(ctx, k)
			deleteChannels(ctx, made[0], made[2])
			live := []channel.Channel{
				{Name: made[0].Name, DataType: telem.Float64T, Virtual: true},
				{Name: made[2].Name, DataType: telem.Float64T, Virtual: true},
			}
			var healed arc.Arc
			// A compile after the commit binds the text again, so the Arc is read in
			// the transaction of the heal.
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				if err := layer.Channel.NewWriter(tx).
					CreateMany(ctx, &live); err != nil {
					return err
				}
				return layer.Arc.NewRetrieve().
					Where(arc.MatchKeys(k)).
					Entry(&healed).
					Exec(ctx, tx)
			})).To(Succeed())
			return k, before, healed.Base(), live
		}
		// createGraphArc creates a graph Arc with functions and a node for each entry
		// of inputs.
		createGraphArc := func(
			ctx SpecContext,
			functions ir.Functions,
			inputs map[string]msgpack.EncodedJSON,
		) arc.Key {
			GinkgoHelper()
			nodes := make(graph.Nodes, 0, len(inputs))
			for key := range inputs {
				nodes = append(nodes, graph.Node{Key: key})
			}
			return createArc(
				ctx,
				arc.Source{Variant: arc.GraphSource{Graph: graph.Graph{
					Functions: functions,
					Nodes:     nodes,
					Inputs:    inputs,
				}}},
			)
		}
		// drive returns a function drive that writes to its channel param target, which
		// has direction d.
		drive := func(d arctypes.ChanDirection) ir.Functions {
			target := arctypes.Chan(arctypes.F64())
			target.ChanDirection = d
			return ir.Functions{{
				Key:    "drive",
				Inputs: arctypes.Params{{Name: "target", Type: target}},
				Body:   ir.Body{Raw: "{ target = 1.0 }"},
			}}
		}
		// planMove creates a channel at the top level for each channel of dead, then
		// plans their move into folder g, where dead were.
		planMove := func(
			ctx SpecContext,
			g group.Group,
			dead ...channel.Channel,
		) ([]channel.Key, impact.Plan) {
			GinkgoHelper()
			names := make([]string, len(dead))
			for i, ch := range dead {
				names[i] = ch.Name
			}
			keys := channel.KeysFromChannels(createChannels(ctx, names...))
			return keys, MustSucceed(layer.Tree.Plan(
				ctx,
				db,
				layer.Tree.Move(keys, &g.Key),
				nil,
				impact.PlanOptions{},
			))
		}

		It(
			"Should move the read node of a graph onto the channel made at its path "+
				"and keep its write node on the deleted channel in one create",
			func(
				ctx SpecContext,
			) {
				dead := createChannels(ctx, UniqueChannelName(), UniqueChannelName())
				k := createGraphArc(ctx, nil, map[string]msgpack.EncodedJSON{
					"source": {"type": "on", "channel": float64(dead[0].Key())},
					"sink":   {"type": "write", "channel": float64(dead[1].Key())},
				})
				deleteChannels(ctx, dead...)
				rec := &Recorder[arc.Key, arc.Action]{}
				DeferCleanup(layer.Arc.OnAction(rec.Record))
				live := createChannels(ctx, dead[0].Name, dead[1].Name)
				inputs := graphInputs(ctx, k)
				Expect(inputs["source"]).To(holdsChannel(live[0].Key()))
				Expect(inputs["sink"]).To(holdsChannel(dead[1].Key()))
				seen := rec.Snapshot()
				Expect(seen).To(HaveLen(1))
				Expect(seen[0].Key).To(Equal(k))
				Expect(seen[0].Actions).To(HaveLen(1))
				Expect(seen[0].Actions[0].Create).ToNot(BeNil())
				Expect(
					seen[0].Actions[0].Create.Arc.Base(),
				).To(Equal(retrieveArc(ctx, k)))
				Expect(tombstones(ctx)).ToNot(ContainElement(HaveField(
					"Key",
					BeElementOf(channel.KeysFromChannels(dead)),
				)))
			},
		)

		DescribeTable(
			"Should move the read node of a graph onto the channel made at its path "+
				"and keep a node whose channel param can write on the deleted channel "+
				"in one create",
			func(ctx SpecContext, d arctypes.ChanDirection) {
				dead := createChannels(ctx, UniqueChannelName(), UniqueChannelName())
				k := createGraphArc(ctx, drive(d), map[string]msgpack.EncodedJSON{
					"source": {"type": "on", "channel": float64(dead[0].Key())},
					"drive":  {"type": "drive", "target": float64(dead[1].Key())},
				})
				deleteChannels(ctx, dead...)
				live := createChannels(ctx, dead[0].Name, dead[1].Name)
				inputs := graphInputs(ctx, k)
				Expect(inputs["source"]).To(holdsChannel(live[0].Key()))
				Expect(inputs["drive"]).To(
					HaveKeyWithValue("target", BeNumerically("==", dead[1].Key())),
				)
			},
			Entry("with no direction", arctypes.ChanDirectionNone),
			Entry("with both directions", arctypes.ChanDirectionReadWrite),
		)

		It(
			"Should move a graph Arc's lists onto the channel made at the path of one "+
				"that its function reads and writes by name and keep its write node "+
				"on the deleted channel in one create",
			func(ctx SpecContext) {
				trigger := createChannels(ctx, UniqueChannelName())
				dead := createChannels(ctx, UniqueChannelName())
				name := dead[0].Name
				k := createArc(
					ctx,
					arc.Source{Variant: arc.GraphSource{Graph: graph.Graph{
						Functions: ir.Functions{
							{
								Key: "open_valve",
								Inputs: arctypes.Params{
									{Name: "v", Type: arctypes.F64()},
								},
								Outputs: arctypes.Params{
									{Name: ir.DefaultOutputParam, Type: arctypes.F64()},
								},
								Body: ir.Body{
									Raw: "{\n\t" + name + " = v + " + name +
										"\n\treturn v\n}",
								},
							},
						},
						Nodes: graph.Nodes{
							{Key: "source"},
							{Key: "open_valve"},
							{Key: "sink"},
						},
						Edges: graph.Edges{
							{
								Key: "trigger",
								Source: ir.Handle{
									Node:  "source",
									Param: ir.DefaultOutputParam,
								},
								Target: ir.Handle{Node: "open_valve", Param: "v"},
							},
							{
								Key: "drive",
								Source: ir.Handle{
									Node:  "open_valve",
									Param: ir.DefaultOutputParam,
								},
								Target: ir.Handle{
									Node:  "sink",
									Param: ir.DefaultInputParam,
								},
							},
						},
						Inputs: map[string]msgpack.EncodedJSON{
							"source": {
								"type":    "on",
								"channel": float64(trigger[0].Key()),
							},
							"open_valve": {"type": "open_valve"},
							"sink": {
								"type":    "write",
								"channel": float64(dead[0].Key()),
							},
						},
					}}},
				)
				held := []channel.Key{dead[0].Key()}
				Eventually(func(g Gomega) {
					b := retrieveArc(ctx, k)
					g.Expect(b.Reads).To(Equal(held))
					g.Expect(b.Writes).To(Equal(held))
				}).WithTimeout(10 * time.Second).Should(Succeed())
				deleteChannels(ctx, dead...)
				live := []channel.Channel{
					{Name: name, DataType: telem.Float64T, Virtual: true},
				}
				var healed arc.Arc
				// A compile after the commit binds the function again, so the Arc is
				// read in the transaction of the heal.
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					if err := layer.Channel.NewWriter(tx).
						CreateMany(ctx, &live); err != nil {
						return err
					}
					return layer.Arc.NewRetrieve().
						Where(arc.MatchKeys(k)).
						Entry(&healed).
						Exec(ctx, tx)
				})).To(Succeed())
				b := healed.Base()
				moved := []channel.Key{live[0].Key()}
				Expect(b.Reads).To(Equal(moved))
				Expect(b.Writes).To(Equal(moved))
				src, ok := b.Source.Variant.(arc.GraphSource)
				Expect(ok).To(BeTrue())
				Expect(src.Graph.Inputs["sink"]).To(holdsChannel(dead[0].Key()))
			},
		)

		It("Should move a text Arc's reads and writes onto the channels made at the "+
			"paths of ones it used and keep its text", func(ctx SpecContext) {
			_, before, healed, live := healText(ctx)
			Expect(
				healed.Reads,
			).To(Equal([]channel.Key{before.Reads[1], live[0].Key()}))
			Expect(
				healed.Writes,
			).To(Equal([]channel.Key{before.Writes[1], live[1].Key()}))
			Expect(healed.Source).To(Equal(before.Source))
		})

		DescribeTable(
			"Should count a graph Arc that can write a deleted channel as kept in the "+
				"plan of a move to its path",
			func(
				ctx SpecContext,
				functions ir.Functions,
				inputs func(channel.Key) map[string]msgpack.EncodedJSON,
			) {
				g := createFolder(ctx)
				dead := createChannelsIn(ctx, &g.Key, UniqueChannelName())
				k := createGraphArc(ctx, functions, inputs(dead[0].Key()))
				deleteChannels(ctx, dead...)
				_, planned := planMove(ctx, g, dead...)
				Expect(planned.Entries).ToNot(ContainElement(
					HaveField("Record", arc.ResourceID(k)),
				))
				Expect(planned.Kept).To(BeEquivalentTo(1))
			},
			Entry(
				"through a write node",
				ir.Functions(nil),
				func(k channel.Key) map[string]msgpack.EncodedJSON {
					return map[string]msgpack.EncodedJSON{
						"sink": {"type": "write", "channel": float64(k)},
					}
				},
			),
			Entry(
				"through a node that can write the channel that a read node reads",
				drive(arctypes.ChanDirectionNone),
				func(k channel.Key) map[string]msgpack.EncodedJSON {
					return map[string]msgpack.EncodedJSON{
						"source": {"type": "on", "channel": float64(k)},
						"drive":  {"type": "drive", "target": float64(k)},
					}
				},
			),
		)

		It(
			"Should plan a move's heal of a text Arc that only writes a deleted "+
				"channel as a retarget that moves its writes and keeps its text",
			func(ctx SpecContext) {
				g := createFolder(ctx)
				dead := createChannelsIn(ctx, &g.Key, UniqueChannelName())
				src := createChannels(ctx, UniqueChannelName())
				k := createArc(ctx, arc.Source{Variant: arc.TextSource{Text: text.Text{
					Raw: src[0].Name + " * 2.0 -> " + g.Name + "." + dead[0].Name,
				}}})
				Eventually(func(g Gomega) {
					g.Expect(
						retrieveArc(ctx, k).Writes,
					).To(Equal([]channel.Key{dead[0].Key()}))
				}).WithTimeout(10 * time.Second).Should(Succeed())
				before := retrieveArc(ctx, k)
				deleteChannels(ctx, dead...)
				keys, planned := planMove(ctx, g, dead...)
				var entries []impact.Entry
				Expect(planned.Entries).To(ContainElement(
					HaveField("Record", arc.ResourceID(k)),
					&entries,
				))
				Expect(
					entries,
				).To(ConsistOf(HaveField("Effect", impact.EffectRetarget)))
				Expect(planned.Kept).To(BeZero())
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					_, err := layer.Tree.Apply(
						ctx,
						tx,
						layer.Tree.Move(keys, &g.Key),
						nil,
						impact.ApplyOptions{Token: planned.Token},
					)
					return err
				})).To(Succeed())
				after := retrieveArc(ctx, k)
				Expect(after.Writes).To(Equal(keys))
				Expect(after.Source).To(Equal(before.Source))
				Expect(
					MustSucceed(layer.Channel.Uses(ctx, db, keys))[0],
				).To(ContainElement(
					SatisfyAll(
						HaveField("Holder.Key", k.String()),
						HaveField("Direction", channel.DirectionWrite),
					),
				))
			},
		)

		It("Should plan a move's heal of a graph Arc as one retarget that moves its "+
			"read node and keeps its write node", func(ctx SpecContext) {
			g := createFolder(ctx)
			dead := createChannelsIn(
				ctx,
				&g.Key,
				UniqueChannelName(),
				UniqueChannelName(),
			)
			k := createGraphArc(ctx, nil, map[string]msgpack.EncodedJSON{
				"source": {"type": "on", "channel": float64(dead[0].Key())},
				"sink":   {"type": "write", "channel": float64(dead[1].Key())},
			})
			deleteChannels(ctx, dead...)
			keys, planned := planMove(ctx, g, dead...)
			var entries []impact.Entry
			Expect(planned.Entries).To(ContainElement(
				HaveField("Record", arc.ResourceID(k)),
				&entries,
			))
			Expect(entries).To(ConsistOf(HaveField("Effect", impact.EffectRetarget)))
			Expect(planned.Kept).To(BeZero())
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				_, err := layer.Tree.Apply(
					ctx,
					tx,
					layer.Tree.Move(keys, &g.Key),
					nil,
					impact.ApplyOptions{Token: planned.Token},
				)
				return err
			})).To(Succeed())
			inputs := graphInputs(ctx, k)
			Expect(inputs["source"]).To(holdsChannel(keys[0]))
			Expect(inputs["sink"]).To(holdsChannel(dead[1].Key()))
		})

		It("Should count an Arc in the delete plan of a channel made at the path of "+
			"one it read", func(ctx SpecContext) {
			k, _, _, made := healText(ctx)
			live := made[0]
			uses := MustSucceed(layer.Channel.Uses(ctx, db, []channel.Key{live.Key()}))
			Expect(uses[0]).To(ConsistOf(channel.Use{
				Holder:    gorp.NewTarget(string(resource.TypeArc), k),
				Direction: channel.DirectionRead,
			}))
			plan := MustSucceed(layer.Impact.Plan(
				ctx,
				db,
				[]resource.ID{channel.ResourceID(live.Key())},
				impact.PlanOptions{},
			))
			Expect(plan.Kept).To(BeEquivalentTo(1))
		})

		It("Should resync the task of a deployed graph Arc that a heal moves and keep "+
			"the channels the Driver took", func(ctx SpecContext) {
			made := createChannels(ctx, UniqueChannelName(), UniqueChannelName())
			k := createArc(ctx, arc.Source{Variant: arc.GraphSource{Graph: graph.Graph{
				Nodes: graph.Nodes{{Key: "source"}, {Key: "sink"}},
				Edges: graph.Edges{{
					Key:    "edge",
					Source: ir.Handle{Node: "source", Param: ir.DefaultOutputParam},
					Target: ir.Handle{Node: "sink", Param: ir.DefaultInputParam},
				}},
				Inputs: map[string]msgpack.EncodedJSON{
					"source": {"type": "on", "channel": float64(made[0].Key())},
					"sink":   {"type": "write", "channel": float64(made[1].Key())},
				},
			}}})
			rck := MustSucceed(
				layer.Rack.RetrieveOrCreateEmbedded(ctx, UniqueChannelName()),
			)
			var tsk *task.Task
			Expect(db.WithTx(ctx, func(tx gorp.Tx) (err error) {
				tsk, err = layer.Arc.NewWriter(tx).
					UpdateTask(ctx, k, arc.TaskUpdate{Rack: &rck.Key})
				return err
			})).To(Succeed())
			MustSucceed(layer.Arc.DeployProgram(ctx, k, rck.Key))
			renamed := UniqueChannelName()
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return layer.Arc.NewWriter(tx).Apply(ctx, k, arc.NewSetAction(
					arc.SetPayload{Path: []string{"name"}, Value: renamed},
				))
			})).To(Succeed())
			// The resync that renames the task also runs the one that the create
			// scheduled, so no resync is pending at the heal.
			Eventually(func(g Gomega) string {
				var t task.Task
				g.Expect(layer.Task.NewRetrieve().
					Where(task.MatchKeys(tsk.Key)).
					Entry(&t).
					Exec(ctx, db)).To(Succeed())
				return t.Name
			}).WithTimeout(10 * time.Second).Should(Equal(renamed))
			deleteChannels(ctx, made[0])
			createChannels(ctx, made[0].Name)
			healed := MustSucceed(arc.Hash(retrieveArc(ctx, k)))
			Eventually(func(g Gomega) {
				g.Expect(layer.Arc.RetrieveDrift(ctx, db, k)).To(HaveKeyWithValue(
					k,
					SatisfyAll(
						HaveField("Stored.Text", healed),
						HaveField("Reads", Equal([]channel.Key{made[0].Key()})),
					),
				))
			}).WithTimeout(10 * time.Second).Should(Succeed())
		})
	})
})

var _ = Describe("Channel heals across starts", func() {
	It("Should heal a schematic's link onto a metrics channel that a start makes again",
		func(ctx SpecContext) {
			n := testutil.NewNode(ctx)
			first := MustSucceed(svclayer.Open(ctx, n))
			firstOpen := true
			DeferCleanup(func(ctx SpecContext) {
				if firstOpen {
					Expect(first.Close(ctx)).To(Succeed())
				}
			})
			const metricName = "sy_node_1_metrics_cpu_percentage"
			var dead channel.Channel
			Expect(first.Channel.NewRetrieve().
				Where(channel.MatchNames(metricName)).
				Entry(&dead).
				Exec(ctx, n.DB)).To(Succeed())
			proj := project.Project{Name: "Metrics"}
			sch := schematic.Schematic{
				Name:  "host",
				Nodes: []schematic.Node{readoutNode(dead.Key())},
			}
			Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
				if err := first.Project.NewWriter(tx).Create(ctx, &proj); err != nil {
					return err
				}
				sch.Project = &proj.Key
				return first.Schematic.NewWriter(tx).Create(ctx, &sch)
			})).To(Succeed())
			Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return first.Channel.NewWriter(tx).Delete(ctx, dead.Key(), false)
			})).To(Succeed())
			firstOpen = false
			Expect(first.Close(ctx)).To(Succeed())
			second := MustOpenContext(svclayer.Open(ctx, n))
			var live channel.Channel
			Expect(second.Channel.NewRetrieve().
				Where(channel.MatchNames(metricName)).
				Entry(&live).
				Exec(ctx, n.DB)).To(Succeed())
			Expect(live.Key()).ToNot(Equal(dead.Key()))
			var stored schematic.Schematic
			Expect(second.Schematic.NewRetrieve().
				Where(schematic.MatchKeys(sch.Key)).
				Entry(&stored).
				Exec(ctx, n.DB)).To(Succeed())
			Expect(stored.Nodes).To(HaveLen(1))
			Expect(stored.Nodes[0].Config.Variant).
				To(HaveField("Channel", live.Key()))
		})
})
