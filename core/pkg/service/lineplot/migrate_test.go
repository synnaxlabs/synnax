// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package lineplot_test

import (
	"encoding/hex"
	"fmt"
	"os"
	"slices"
	"strings"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/color"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/lineplot"
	"github.com/synnaxlabs/synnax/pkg/service/lineplot/versions"
	v10 "github.com/synnaxlabs/synnax/pkg/service/lineplot/versions/v10"
	v11 "github.com/synnaxlabs/synnax/pkg/service/lineplot/versions/v11"
	v7 "github.com/synnaxlabs/synnax/pkg/service/lineplot/versions/v7"
	ontology "github.com/synnaxlabs/synnax/pkg/service/ontology/versions/v0"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/ranger"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/text"
	"github.com/synnaxlabs/x/defaults"
	"github.com/synnaxlabs/x/encoding/orc"
	"github.com/synnaxlabs/x/spatial"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// openChannels opens a node with a channel service on its DB, and creates count
// channels. It returns the DB and the channel keys.
func openChannels(
	ctx SpecContext,
	count int,
) (*gorp.DB, channel.Keys, *channel.Service) {
	GinkgoHelper()
	node := testutil.NewNode(ctx)
	statusSvc := MustOpen(status.OpenService(ctx, status.ServiceConfig{
		DB: node.DB,
	}))
	groupSvc := channeltestutil.OpenGroups(ctx, node.DB)
	channelSvc := channeltestutil.OpenService(ctx, node, statusSvc, groupSvc)
	keys := MustSucceed(channeltestutil.CreateVirtual(ctx, node.DB, channelSvc, count))
	return node.DB, keys, channelSvc
}

// openSynced opens a line plot service on db and syncs the x1 kind of every plot, as
// the Core does at start, with changed as the channels whose data types changed.
func openSynced(
	ctx SpecContext,
	db *gorp.DB,
	chs *channel.Service,
	changed ...channel.Key,
) {
	GinkgoHelper()
	MustOpen(text.OpenService(ctx, text.ServiceConfig{DB: db}))
	svc := MustOpen(lineplot.OpenService(ctx, lineplot.ServiceConfig{
		DB:      db,
		ImEx:    imex.NewService(),
		Color:   colorSvc,
		Ranger:  rangerSvc,
		Channel: chs,
	}))
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return svc.NewWriter(tx).SyncAllKinds(ctx, changed...)
	})).To(Succeed())
}

var _ = Describe("Stored v7 line plots", func() {
	It(
		"Should keep key references to ranges the Core does not hold",
		func(ctx SpecContext) {
			db, keys, chs := openChannels(ctx, 1)
			ch := keys[0]
			// Mark the chain through v7 as applied, so only the later steps run on
			// open.
			last := slices.IndexFunc(versions.Migrations, func(m gorp.Migration) bool {
				return m.Key() == v7.Migration.Key()
			})
			Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
				DB:         db,
				Namespace:  "LinePlot",
				Migrations: versions.Migrations[:last+1],
			})).To(Succeed())
			saved := ranger.Range{
				Key:       uuid.New(),
				Name:      "saved",
				TimeRange: telem.TimeRange{Start: 1, End: 2},
			}
			Expect(gorp.NewCreate[ranger.Key, *ranger.Range]().
				Entry(&saved).Exec(ctx, db)).To(Succeed())
			local := uuid.New().String()
			old := v7.LinePlot{
				Key:      uuid.New(),
				Name:     "plot",
				Channels: v7.Channels{Y1: []channel.Key{ch}},
				Ranges: v7.Ranges{X1: []string{
					saved.Key.String(), local, "not-a-uuid", "rolling1m",
				}},
				Lines: []v7.Line{
					{
						Key: fmt.Sprintf(
							"y1---x1---%s---0---%d",
							saved.Key,
							ch,
						),
						StrokeWidth: 3,
					},
					{
						Key:         fmt.Sprintf("y1---x1---%s---0---%d", local, ch),
						StrokeWidth: 4,
					},
					{
						Key:         fmt.Sprintf("y1---x1---rolling1m---0---%d", ch),
						StrokeWidth: 5,
					},
				},
			}
			Expect(gorp.NewCreate[v7.Key, *v7.LinePlot]().
				Entry(&old).Exec(ctx, db)).To(Succeed())
			projects := MustOpen(project.OpenService(ctx, project.ServiceConfig{
				DB: db,
			}))
			proj := project.Project{Name: "Project"}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return projects.NewWriter(tx).Create(ctx, &proj)
			})).To(Succeed())
			owner := ontology.Relationship{
				From: resource.ID{Type: resource.TypeProject, Key: proj.Key.String()},
				Type: ontology.RelationshipTypeParentOf,
				To:   resource.ID{Type: resource.TypeLineplot, Key: old.Key.String()},
			}
			Expect(gorp.NewCreate[string, *ontology.Relationship]().
				Entry(&owner).
				Exec(ctx, db)).To(Succeed())
			MustOpen(text.OpenService(ctx, text.ServiceConfig{DB: db}))
			MustOpen(lineplot.OpenService(ctx, lineplot.ServiceConfig{
				DB:      db,
				ImEx:    imex.NewService(),
				Color:   colorSvc,
				Ranger:  rangerSvc,
				Channel: chs,
			}))
			var got lineplot.LinePlot
			Expect(gorp.BindValue(gorp.NewRetrieve[lineplot.Key, *lineplot.LinePlot]().
				Where(gorp.MatchKeys[lineplot.Key, *lineplot.LinePlot](old.Key)),
				&got).Exec(ctx, db)).To(Succeed())
			Expect(got.Ranges).To(Equal([]ranger.Ref{
				keyRef(saved.Key.String()),
				keyRef(local),
				{Variant: ranger.WindowRef{
					Window: telem.Window{
						Variant: telem.DynamicWindow{TimeSpan: telem.Minute},
					},
				}},
			}))
			// The three v7 lines style one channel, so they merge into one line.
			Expect(got.Lines).To(HaveLen(1))
		},
	)

	It("Should drop channels the Core does not hold", func(ctx SpecContext) {
		db, keys, chs := openChannels(ctx, 2)
		y1, y2 := keys[0], keys[1]
		Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
			DB:         db,
			Namespace:  "LinePlot",
			Migrations: versions.Migrations,
		})).To(Succeed())
		stored := lineplot.LinePlot{
			Key:  uuid.New(),
			Name: "plot",
			Channels: lineplot.Channels{
				X1: new(channel.Key(6)),
				Y1: []channel.Key{y1, 8},
				Y2: []channel.Key{y2},
			},
			Lines: []lineplot.Line{
				{YAxis: lineplot.YAxisKeyY1, YChannel: y1, StrokeWidth: 3},
				{YAxis: lineplot.YAxisKeyY1, YChannel: 8, StrokeWidth: 4},
			},
		}
		stored.SetDefaults()
		stored.Axes.X1.Kind = lineplot.XAxisKind{Variant: lineplot.ValueXAxisKind{}}
		stored.Axes.X1.Bounds = &spatial.ClosedBounds{Lower: 1, Upper: 2}
		stored.Axes.X1.ManualBounds = lineplot.ManualBounds{Lower: true, Upper: true}
		Expect(gorp.NewCreate[lineplot.Key, *lineplot.LinePlot]().
			Entry(&stored).
			Exec(ctx, db)).To(Succeed())
		openSynced(ctx, db, chs)
		var got lineplot.LinePlot
		Expect(gorp.BindValue(gorp.NewRetrieve[lineplot.Key, *lineplot.LinePlot]().
			Where(gorp.MatchKeys[lineplot.Key, *lineplot.LinePlot](stored.Key)), &got).
			Exec(ctx, db)).To(Succeed())
		Expect(got.Channels).To(Equal(lineplot.Channels{
			Y1: []channel.Key{y1},
			Y2: []channel.Key{y2},
		}))
		Expect(got.Lines).To(HaveLen(2))
		Expect(got.Lines[0]).To(SatisfyAll(
			HaveField("YChannel", y1),
			HaveField("StrokeWidth", 3.0),
		))
		Expect(got.Axes.X1.Kind).To(Equal(lineplot.XAxisKind{
			Variant: lineplot.TimeXAxisKind{Mode: lineplot.TimeModeAbsolute},
		}))
		Expect(got.Axes.X1.Bounds).To(BeNil())
		Expect(got.Axes.X1.ManualBounds).To(Equal(lineplot.ManualBounds{}))
		Expect(got.Lines[1].YChannel).To(Equal(y2))
	})

	It("Should fix an x1 kind that does not match its channel", func(ctx SpecContext) {
		db, keys, chs := openChannels(ctx, 1)
		x := keys[0]
		Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
			DB:         db,
			Namespace:  "LinePlot",
			Migrations: versions.Migrations,
		})).To(Succeed())
		stored := lineplot.LinePlot{
			Key:      uuid.New(),
			Name:     "plot",
			Channels: lineplot.Channels{X1: &x},
		}
		stored.SetDefaults()
		stored.Axes.X1.Bounds = &spatial.ClosedBounds{Lower: 1, Upper: 2}
		stored.Axes.X1.ManualBounds = lineplot.ManualBounds{Lower: true, Upper: true}
		Expect(gorp.NewCreate[lineplot.Key, *lineplot.LinePlot]().
			Entry(&stored).
			Exec(ctx, db)).To(Succeed())
		openSynced(ctx, db, chs)
		var got lineplot.LinePlot
		Expect(gorp.BindValue(gorp.NewRetrieve[lineplot.Key, *lineplot.LinePlot]().
			Where(gorp.MatchKeys[lineplot.Key, *lineplot.LinePlot](stored.Key)), &got).
			Exec(ctx, db)).To(Succeed())
		Expect(*got.Channels.X1).To(Equal(x))
		Expect(got.Axes.X1.Kind).To(Equal(
			lineplot.XAxisKind{Variant: lineplot.ValueXAxisKind{}},
		))
		By("Keeping the bounds, as they hold for the channel")
		Expect(got.Axes.X1.Bounds).To(Equal(&spatial.ClosedBounds{Lower: 1, Upper: 2}))
		Expect(got.Axes.X1.ManualBounds).
			To(Equal(lineplot.ManualBounds{Lower: true, Upper: true}))
	})

	It("Should reset the bounds of a plot whose x1 channel changed data type", func(
		ctx SpecContext,
	) {
		db, keys, chs := openChannels(ctx, 2)
		changed, kept := keys[0], keys[1]
		Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
			DB:         db,
			Namespace:  "LinePlot",
			Migrations: versions.Migrations,
		})).To(Succeed())
		store := func(x channel.Key) lineplot.LinePlot {
			GinkgoHelper()
			p := lineplot.LinePlot{
				Key:      uuid.New(),
				Name:     "plot",
				Channels: lineplot.Channels{X1: &x},
			}
			p.SetDefaults()
			p.Axes.X1.Bounds = &spatial.ClosedBounds{Lower: 1, Upper: 2}
			p.Axes.X1.ManualBounds = lineplot.ManualBounds{Lower: true, Upper: true}
			Expect(gorp.NewCreate[lineplot.Key, *lineplot.LinePlot]().
				Entry(&p).
				Exec(ctx, db)).To(Succeed())
			return p
		}
		changedPlot, keptPlot := store(changed), store(kept)
		openSynced(ctx, db, chs, changed)
		get := func(key lineplot.Key) lineplot.LinePlot {
			GinkgoHelper()
			var got lineplot.LinePlot
			Expect(gorp.BindValue(gorp.NewRetrieve[lineplot.Key, *lineplot.LinePlot]().
				Where(gorp.MatchKeys[lineplot.Key, *lineplot.LinePlot](key)), &got).
				Exec(ctx, db)).To(Succeed())
			return got
		}
		value := lineplot.XAxisKind{Variant: lineplot.ValueXAxisKind{}}
		got := get(changedPlot.Key)
		Expect(got.Axes.X1.Kind).To(Equal(value))
		Expect(got.Axes.X1.Bounds).To(BeNil())
		Expect(got.Axes.X1.ManualBounds).To(Equal(lineplot.ManualBounds{}))
		got = get(keptPlot.Key)
		Expect(got.Axes.X1.Kind).To(Equal(value))
		Expect(got.Axes.X1.Bounds).To(Equal(&spatial.ClosedBounds{Lower: 1, Upper: 2}))
	})

	It("Should keep a deleted x1 channel and its kind when the Core opens again", func(
		ctx SpecContext,
	) {
		db, keys, chs := openChannels(ctx, 2)
		x, y := keys[0], keys[1]
		Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
			DB:         db,
			Namespace:  "LinePlot",
			Migrations: versions.Migrations,
		})).To(Succeed())
		stored := lineplot.LinePlot{
			Key:      uuid.New(),
			Name:     "plot",
			Channels: lineplot.Channels{X1: &x, Y1: []channel.Key{y}},
		}
		stored.SetDefaults()
		stored.Axes.X1.Kind = lineplot.XAxisKind{Variant: lineplot.ValueXAxisKind{}}
		Expect(gorp.NewCreate[lineplot.Key, *lineplot.LinePlot]().
			Entry(&stored).
			Exec(ctx, db)).To(Succeed())
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return chs.NewWriter(tx).Delete(ctx, x, false)
		})).To(Succeed())
		openSynced(ctx, db, chs)
		var got lineplot.LinePlot
		Expect(gorp.BindValue(gorp.NewRetrieve[lineplot.Key, *lineplot.LinePlot]().
			Where(gorp.MatchKeys[lineplot.Key, *lineplot.LinePlot](stored.Key)), &got).
			Exec(ctx, db)).To(Succeed())
		Expect(got.Channels).To(Equal(stored.Channels))
		Expect(got.Axes.X1).To(Equal(stored.Axes.X1))
	})
})

var _ = Describe("Stored v10 line plots", func() {
	It("Should keep a plot with a small tick spacing editable", func(ctx SpecContext) {
		db, _, chs := openChannels(ctx, 0)
		last := slices.IndexFunc(versions.Migrations, func(m gorp.Migration) bool {
			return m.Key() == v11.Migration.Key()
		})
		Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
			DB:         db,
			Namespace:  "LinePlot",
			Migrations: versions.Migrations[:last],
		})).To(Succeed())
		projects := MustOpen(project.OpenService(ctx, project.ServiceConfig{DB: db}))
		proj := project.Project{Name: "Project"}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return projects.NewWriter(tx).Create(ctx, &proj)
		})).To(Succeed())
		old := defaults.Fill(v10.LinePlot{
			Key: uuid.New(), Name: "plot", Project: &proj.Key,
		})
		old.Axes.X1.TickSpacing = 10
		old.Axes.Y1.TickSpacing = 1
		Expect(gorp.NewCreate[v10.Key, *v10.LinePlot]().
			Entry(&old).Exec(ctx, db)).To(Succeed())
		MustOpen(text.OpenService(ctx, text.ServiceConfig{DB: db}))
		svc := MustOpen(lineplot.OpenService(ctx, lineplot.ServiceConfig{
			DB:      db,
			ImEx:    imex.NewService(),
			Color:   colorSvc,
			Ranger:  rangerSvc,
			Channel: chs,
		}))
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			_, err := svc.NewWriter(tx).Apply(ctx, old.Key,
				lineplot.NewSetTitleVisibleAction(
					lineplot.SetTitleVisiblePayload{Visible: true},
				),
			)
			return err
		})).To(Succeed())
		var got lineplot.LinePlot
		Expect(svc.NewRetrieve().
			Where(lineplot.MatchKeys(old.Key)).
			Entry(&got).
			Exec(ctx, db)).To(Succeed())
		Expect(got.Title.Visible).To(BeTrue())
		Expect(got.Axes.X1.TickSpacing).To(Equal(50.0))
		Expect(got.Axes.Y1.TickSpacing).To(Equal(15.0))
	})

	It("Should keep each rule that core/v0.62.2 stored", func(ctx SpecContext) {
		node := testutil.NewNode(ctx)
		db := node.DB
		statuses := MustOpen(status.OpenService(ctx, status.ServiceConfig{DB: db}))
		groups := channeltestutil.OpenGroups(ctx, db)
		chs := channeltestutil.OpenService(ctx, node, statuses, groups)
		colors := MustOpen(color.OpenService(ctx, color.ServiceConfig{
			DB:    db,
			Group: groups,
		}))
		last := slices.IndexFunc(versions.Migrations, func(m gorp.Migration) bool {
			return m.Key() == v11.Migration.Key()
		})
		Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
			DB:         db,
			Namespace:  "LinePlot",
			Migrations: versions.Migrations[:last],
		})).To(Succeed())
		raw := MustSucceed(os.ReadFile("testdata/released/v0.62.2/limits.hex"))
		stored := MustSucceed(hex.DecodeString(
			strings.ReplaceAll(string(raw), "\n", ""),
		))
		var old v10.LinePlot
		Expect(orc.Codec.Decode(stored, &old)).To(Succeed())
		Expect(gorp.NewCreate[v10.Key, *v10.LinePlot]().
			Entry(&old).Exec(ctx, db)).To(Succeed())
		MustOpen(text.OpenService(ctx, text.ServiceConfig{DB: db}))
		svc := MustOpen(lineplot.OpenService(ctx, lineplot.ServiceConfig{
			DB:      db,
			ImEx:    imex.NewService(),
			Color:   colors,
			Ranger:  rangerSvc,
			Channel: chs,
		}))
		var got lineplot.LinePlot
		Expect(svc.NewRetrieve().
			Where(lineplot.MatchKeys(old.Key)).
			Entry(&got).
			Exec(ctx, db)).To(Succeed())
		series := MustSucceed(colors.Series(ctx, db))
		Expect(got.Rules).To(Equal([]lineplot.Rule{
			{
				Key:       "max",
				Label:     "Max pressure",
				Color:     fixed("#FF3B3080"),
				Axis:      lineplot.AxisKeyY1,
				LineWidth: 2.5,
				LineDash:  6,
				Units:     "psi",
				Position:  412.5,
			},
			{
				Key:       "min",
				Label:     "Min temperature",
				Color:     &color.Ref{Variant: color.NamedRef{Key: series[0]}},
				Axis:      lineplot.AxisKeyY2,
				LineWidth: 1,
				Units:     "°C",
				Position:  -12.25,
			},
			{
				Key:       "t0",
				Label:     "Ignition",
				Color:     fixed("#20A4F3"),
				Axis:      lineplot.AxisKeyX1,
				LineWidth: 4,
				LineDash:  12,
				Position:  1.7e18,
			},
		}))
	})
})
