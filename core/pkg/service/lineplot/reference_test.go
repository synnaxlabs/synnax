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
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	. "github.com/synnaxlabs/synnax/pkg/service/actions/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	colortestutil "github.com/synnaxlabs/synnax/pkg/service/color/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	. "github.com/synnaxlabs/synnax/pkg/service/imex/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/lineplot"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/ranger"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/text"
	texttestutil "github.com/synnaxlabs/synnax/pkg/service/text/testutil"
	"github.com/synnaxlabs/x/defaults"
	"github.com/synnaxlabs/x/spatial"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Channel references", func() {
	retrieve := func(ctx SpecContext, key lineplot.Key) lineplot.LinePlot {
		GinkgoHelper()
		var res lineplot.LinePlot
		Expect(svc.NewRetrieve().
			Where(lineplot.MatchKeys(key)).
			Entry(&res).
			Exec(ctx, db)).To(Succeed())
		return res
	}

	It(
		"Should keep a deleted channel with its lines and styles, and send no change",
		func(ctx SpecContext) {
			keys := MustSucceed(channeltestutil.CreateVirtual(ctx, db, channelSvc, 4))
			x, gone, kept, y2 := keys[0], keys[1], keys[2], keys[3]
			plot := valued(defaults.Fill(lineplot.LinePlot{
				Project: &proj.Key,
				Name:    "weak",
				Channels: lineplot.Channels{
					X1: &x,
					Y1: []channel.Key{gone, kept},
					Y2: []channel.Key{y2},
				},
				Lines: []lineplot.Line{
					{
						YAxis:       lineplot.YAxisKeyY1,
						YChannel:    gone,
						StrokeWidth: 7,
					},
				},
			}))
			plot.Axes.X1.Bounds = &spatial.ClosedBounds{Lower: 1, Upper: 2}
			plot.Axes.X1.ManualBounds = lineplot.ManualBounds{Lower: true, Upper: true}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Create(ctx, &plot)
			})).To(Succeed())
			DeferCleanup(func(ctx SpecContext) {
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).Delete(ctx, plot.Key)
				})).To(Succeed())
			})
			rec := &Recorder[lineplot.Key, lineplot.Action]{}
			DeferCleanup(svc.OnAction(rec.Record))
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channeltestutil.Delete(ctx, channelSvc, tx, gone, x)
			})).To(Succeed())
			res := retrieve(ctx, plot.Key)
			Expect(res).To(Equal(plot))
			Expect(res.Lines[0].StrokeWidth).To(Equal(7.0))
			Expect(rec.Snapshot()).To(BeEmpty())
		},
	)

	It("Should take an edit of a plot that holds a deleted channel", func(
		ctx SpecContext,
	) {
		keys := MustSucceed(channeltestutil.CreateVirtual(ctx, db, channelSvc, 1))
		plot := defaults.Fill(lineplot.LinePlot{
			Project:  &proj.Key,
			Name:     "before",
			Channels: lineplot.Channels{Y1: keys},
		})
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &plot)
		})).To(Succeed())
		DeferCleanup(func(ctx SpecContext) {
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Delete(ctx, plot.Key)
			})).To(Succeed())
		})
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return channelSvc.NewWriter(tx).Delete(ctx, keys[0], false)
		})).To(Succeed())
		Expect(dispatch(ctx, plot.Key, "", []lineplot.Action{
			lineplot.NewSetAction(lineplot.SetPayload{
				Path: []string{"name"}, Value: "after",
			}),
		})).To(Succeed())
		res := retrieve(ctx, plot.Key)
		Expect(res.Name).To(Equal("after"))
		Expect(res.Channels.Y1).To(Equal([]channel.Key(keys)))
	})

	Describe("A deleted x1 channel", func() {
		deletedX := func(ctx SpecContext) (channel.Key, lineplot.LinePlot) {
			GinkgoHelper()
			x := MustSucceed(channeltestutil.CreateVirtual(ctx, db, channelSvc, 1))[0]
			plot := valued(defaults.Fill(lineplot.LinePlot{
				Project:  &proj.Key,
				Name:     "deleted x",
				Channels: lineplot.Channels{X1: &x, Y1: []channel.Key{ch5}},
			}))
			plot.Axes.X1.Bounds = &spatial.ClosedBounds{Lower: 1, Upper: 2}
			plot.Axes.X1.ManualBounds = lineplot.ManualBounds{Lower: true, Upper: true}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Create(ctx, &plot)
			})).To(Succeed())
			DeferCleanup(func(ctx SpecContext) {
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).Delete(ctx, plot.Key)
				})).To(Succeed())
			})
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).Delete(ctx, x, false)
			})).To(Succeed())
			return x, plot
		}

		It("Should stay with its kind and bounds through a sync", func(
			ctx SpecContext,
		) {
			x, plot := deletedX(ctx)
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				w := svc.NewWriter(tx)
				if err := w.SyncAllKinds(ctx); err != nil {
					return err
				}
				return w.SyncKinds(ctx, x)
			})).To(Succeed())
			Expect(retrieve(ctx, plot.Key)).To(Equal(plot))
		})

		It("Should come back when an undo sets it again", func(ctx SpecContext) {
			x, plot := deletedX(ctx)
			Expect(dispatch(ctx, plot.Key, "", []lineplot.Action{
				setTimeMode(lineplot.TimeModeAbsolute),
			})).To(Succeed())
			Expect(retrieve(ctx, plot.Key).Channels.X1).To(BeNil())
			Expect(dispatch(ctx, plot.Key, "", []lineplot.Action{
				lineplot.NewSetXChannelAction(
					lineplot.SetXChannelPayload{Channel: &x, Kind: xValue},
				),
			})).To(Succeed())
			res := retrieve(ctx, plot.Key)
			Expect(res.Channels.X1).To(HaveValue(Equal(x)))
			Expect(res.Axes.X1.Kind).To(Equal(xValue))
		})

		It("Should stay on a plot imported from a current file", func(
			ctx SpecContext,
		) {
			x, plot := deletedX(ctx)
			env := MustSucceed(svc.Export(ctx, db, lineplot.ResourceID(plot.Key)))
			var id resource.ID
			Expect(db.WithTx(ctx, func(tx gorp.Tx) (err error) {
				id, err = imexSvc.Import(ctx, tx, WireRoundTrip(env),
					imex.ImportOptions{
						Parent:        proj.ResourceID(),
						RenameIfTaken: true,
					})
				return err
			})).To(Succeed())
			res := retrieve(ctx, MustSucceed(uuid.Parse(id.Key)))
			Expect(res.Channels.X1).To(HaveValue(Equal(x)))
			Expect(res.Axes.X1).To(Equal(plot.Axes.X1))
		})
	})

	It("Should refuse a channel the Core never issued", func(ctx SpecContext) {
		plot := defaults.Fill(lineplot.LinePlot{
			Project:  &proj.Key,
			Name:     "missing",
			Channels: lineplot.Channels{Y1: []channel.Key{ch5, 404}},
		})
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &plot)
		})).
			To(MatchError(ContainSubstring("channels: channel 404 was never issued")))
	})

	It(
		"Should keep a deleted channel of an imported plot",
		func(ctx SpecContext) {
			keys := MustSucceed(channeltestutil.CreateVirtual(ctx, db, channelSvc, 2))
			kept, gone := keys[0], keys[1]
			plot := defaults.Fill(lineplot.LinePlot{
				Project:  &proj.Key,
				Name:     "export",
				Channels: lineplot.Channels{Y1: []channel.Key{kept, gone}},
			})
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Create(ctx, &plot)
			})).To(Succeed())
			env := MustSucceed(svc.Export(ctx, db, lineplot.ResourceID(plot.Key)))
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).Delete(ctx, gone, false)
			})).To(Succeed())
			var id resource.ID
			Expect(db.WithTx(ctx, func(tx gorp.Tx) (err error) {
				id, err = imexSvc.Import(ctx, tx, WireRoundTrip(env),
					imex.ImportOptions{
						Parent:        proj.ResourceID(),
						RenameIfTaken: true,
					})
				return err
			})).To(Succeed())
			res := retrieve(ctx, MustSucceed(uuid.Parse(id.Key)))
			Expect(res.Channels.Y1).To(Equal([]channel.Key{kept, gone}))
			Expect(lineKeysOf(res.Lines)).To(Equal([]string{
				lk(res.Key, 0, kept),
				lk(res.Key, 0, gone),
			}))
		},
	)
})

var _ = Describe("Color references", func() {
	It(
		"Should inline a deleted named color wherever the plot uses it",
		func(ctx SpecContext) {
			gone := colortestutil.CreateNamed(ctx, db, colorSvc, "Fault", "#ff0000")
			kept := colortestutil.CreateNamed(ctx, db, colorSvc, "Nominal", "#00ff00")
			window := telem.Window{Variant: telem.DynamicWindow{TimeSpan: telem.Second}}
			plot := defaults.Fill(lineplot.LinePlot{
				Project:  &proj.Key,
				Name:     "colored",
				Channels: lineplot.Channels{Y1: []channel.Key{ch5, ch6}},
				Lines: []lineplot.Line{
					{
						YAxis:    lineplot.YAxisKeyY1,
						YChannel: ch5,
						Color:    colortestutil.Ref(gone),
					},
					{
						YAxis:    lineplot.YAxisKeyY1,
						YChannel: ch6,
						Color:    colortestutil.Ref(kept),
					},
				},
				Rules: []lineplot.Rule{
					{
						Key:   "r",
						Axis:  lineplot.AxisKeyY1,
						Color: colortestutil.Ref(gone),
					},
				},
				Ranges: []ranger.Ref{{Variant: ranger.WindowRef{
					Window: window, Color: colortestutil.Ref(gone),
				}}},
			})
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Create(ctx, &plot)
			})).To(Succeed())
			DeferCleanup(func(ctx SpecContext) {
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					if err := svc.NewWriter(tx).Delete(ctx, plot.Key); err != nil {
						return err
					}
					return colorSvc.NewWriter(tx).Delete(ctx, kept.Key)
				})).To(Succeed())
			})
			rec := &Recorder[lineplot.Key, lineplot.Action]{}
			DeferCleanup(svc.OnAction(rec.Record))
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return colorSvc.NewWriter(tx).Delete(ctx, gone.Key)
			})).To(Succeed())
			var res lineplot.LinePlot
			Expect(svc.NewRetrieve().
				Where(lineplot.MatchKeys(plot.Key)).
				Entry(&res).
				Exec(ctx, db)).To(Succeed())
			Expect(res.Lines).To(HaveLen(2))
			Expect(res.Lines[0].Color).To(Equal(fixed("#ff0000")))
			Expect(res.Lines[1].Color).To(Equal(colortestutil.Ref(kept)))
			Expect(res.Rules[0].Color).To(Equal(fixed("#ff0000")))
			Expect(res.Ranges).To(Equal([]ranger.Ref{{Variant: ranger.WindowRef{
				Window: window, Color: fixed("#ff0000"),
			}}}))
			seen := rec.Snapshot()
			Expect(seen).To(HaveLen(1))
			Expect(seen[0].Key).To(Equal(plot.Key))
			Expect(seen[0].Actions).To(HaveLen(1))
			Expect(seen[0].Actions[0].Create).ToNot(BeNil())
			Expect(seen[0].Actions[0].Create.LinePlot).To(Equal(res))
		},
	)
})

var _ = Describe("Text style references", func() {
	It(
		"Should inline a deleted text style wherever the plot uses it",
		func(ctx SpecContext) {
			gone := texttestutil.Create(ctx, db, textSvc, text.Style{
				Name: "Alarm", Size: 20, Weight: 700, Project: &proj.Key,
			})
			plot := defaults.Fill(lineplot.LinePlot{
				Project: &proj.Key,
				Name:    "styled",
				Title:   lineplot.Title{TextStyle: texttestutil.Ref(gone)},
				Axes: lineplot.Axes{
					X1: lineplot.XAxis{LabelStyle: texttestutil.Ref(gone)},
					Y2: lineplot.YAxis{LabelStyle: texttestutil.Ref(gone)},
				},
			})
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Create(ctx, &plot)
			})).To(Succeed())
			Expect(db.WithSnapshot(ctx, func(snap gorp.Snapshot) error {
				Expect(textSvc.Uses(ctx, snap, gone.Key)).
					To(Equal([]resource.ID{plot.ResourceID()}))
				return nil
			})).To(Succeed())
			rec := &Recorder[lineplot.Key, lineplot.Action]{}
			DeferCleanup(svc.OnAction(rec.Record))
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return textSvc.NewWriter(tx).Delete(ctx, gone.Key)
			})).To(Succeed())
			var res lineplot.LinePlot
			Expect(svc.NewRetrieve().
				Where(lineplot.MatchKeys(plot.Key)).
				Entry(&res).
				Exec(ctx, db)).To(Succeed())
			fixed := texttestutil.Fixed(20, 700)
			Expect(res.Title.TextStyle).To(Equal(fixed))
			Expect(res.Axes.X1.LabelStyle).To(Equal(fixed))
			Expect(res.Axes.Y2.LabelStyle).To(Equal(fixed))
			Expect(res.Axes.Y1.LabelStyle).To(Equal(texttestutil.Builtin("Note")))
			seen := rec.Snapshot()
			Expect(seen).ToNot(BeEmpty())
			last := seen[len(seen)-1]
			Expect(last.Key).To(Equal(plot.Key))
			Expect(last.Actions).To(HaveLen(1))
			Expect(last.Actions[0].Create).ToNot(BeNil())
			Expect(last.Actions[0].Create.LinePlot).To(Equal(res))
		},
	)

	It("Should refuse a text style of another project", func(ctx SpecContext) {
		other := project.Project{Name: "other"}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return projectSvc.NewWriter(tx).Create(ctx, &other)
		})).To(Succeed())
		style := texttestutil.Create(ctx, db, textSvc, text.Style{
			Name: "Alarm", Size: 20, Weight: 700, Project: &other.Key,
		})
		plot := defaults.Fill(lineplot.LinePlot{
			Project: &proj.Key,
			Name:    "styled",
			Title:   lineplot.Title{TextStyle: texttestutil.Ref(style)},
		})
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &plot)
		})).To(MatchError(validate.ErrValidation))
	})
})
