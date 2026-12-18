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
	v8 "github.com/synnaxlabs/synnax/pkg/service/lineplot/versions/v8"
	"github.com/synnaxlabs/synnax/pkg/service/ranger"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/defaults"
	"github.com/synnaxlabs/x/spatial"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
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
		"Should attach the line plot as written to the delete that detaches a channel",
		func(ctx SpecContext) {
			keys := MustSucceed(channeltestutil.CreateVirtual(ctx, db, channelSvc, 2))
			gone, kept := keys[0], keys[1]
			plot := defaults.Fill(lineplot.LinePlot{
				Project:  &proj.Key,
				Name:     "edited",
				Channels: lineplot.Channels{Y1: []channel.Key{gone, kept}},
			})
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
				return channelSvc.NewWriter(tx).Delete(ctx, gone, false)
			})).To(Succeed())
			seen := rec.Snapshot()
			Expect(seen).To(HaveLen(1))
			Expect(seen[0].Key).To(Equal(plot.Key))
			Expect(seen[0].Actions).To(HaveLen(1))
			Expect(seen[0].Actions[0].Create).ToNot(BeNil())
			Expect(seen[0].Actions[0].Create.LinePlot.Channels.Y1).
				To(Equal([]channel.Key{kept}))
		},
	)

	It("Should refuse a channel the Core does not hold", func(ctx SpecContext) {
		plot := defaults.Fill(lineplot.LinePlot{
			Project:  &proj.Key,
			Name:     "missing",
			Channels: lineplot.Channels{Y1: []channel.Key{ch5, 404}},
		})
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &plot)
		})).
			To(MatchError(ContainSubstring("channels: channel 404 does not exist")))
	})

	It(
		"Should remove a deleted channel and keep the other channels and styles",
		func(ctx SpecContext) {
			keys := MustSucceed(channeltestutil.CreateVirtual(ctx, db, channelSvc, 4))
			x, gone, kept, y2 := keys[0], keys[1], keys[2], keys[3]
			plot := defaults.Fill(lineplot.LinePlot{
				Project: &proj.Key,
				Name:    "detach",
				Channels: lineplot.Channels{
					X1: &x,
					Y1: []channel.Key{gone, kept},
					Y2: []channel.Key{y2},
				},
			})
			plot.Axes.X1.Kind = lineplot.XAxisKind{Variant: lineplot.ValueXAxisKind{}}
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
				_, err := svc.NewWriter(tx).Apply(
					ctx,
					plot.Key,
					lineplot.NewSetLineStrokeWidthAction(
						lineplot.SetLineStrokeWidthPayload{
							Key:         plot.Lines[1].Key,
							StrokeWidth: 7,
						},
					),
				)
				return err
			})).To(Succeed())
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channeltestutil.Delete(ctx, channelSvc, tx, gone, x)
			})).To(Succeed())
			res := retrieve(ctx, plot.Key)
			Expect(res.Channels).To(Equal(lineplot.Channels{
				Y1: []channel.Key{kept},
				Y2: []channel.Key{y2},
			}))
			Expect(lineKeysOf(res.Lines)).To(Equal([]string{
				lk(plot.Key, 0, kept),
				v8.LineKey(plot.Key, lineplot.YAxisKeyY2, y2, 0),
			}))
			Expect(res.Lines[0].StrokeWidth).To(Equal(7.0))
			Expect(res.Axes.X1.Kind).To(Equal(lineplot.XAxisKind{
				Variant: lineplot.TimeXAxisKind{Mode: lineplot.TimeModeAbsolute},
			}))
			Expect(res.Axes.X1.Bounds).To(BeNil())
			Expect(res.Axes.X1.ManualBounds).To(Equal(lineplot.ManualBounds{}))
		},
	)

	It(
		"Should drop channels the Core does not hold from an imported plot",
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
					imex.ImportOptions{Parent: proj.ResourceID()})
				return err
			})).To(Succeed())
			res := retrieve(ctx, MustSucceed(uuid.Parse(id.Key)))
			Expect(res.Channels.Y1).To(Equal([]channel.Key{kept}))
			Expect(lineKeysOf(res.Lines)).To(Equal([]string{lk(res.Key, 0, kept)}))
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
