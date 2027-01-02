// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package lineplot_test

import (
	"encoding/json/v2"
	"fmt"
	"slices"
	"strings"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/lineplot"
	"github.com/synnaxlabs/x/defaults"
	"github.com/synnaxlabs/x/spatial"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("X1 kind", func() {
	retrieveIn := func(
		ctx SpecContext,
		tx gorp.Tx,
		key lineplot.Key,
	) lineplot.LinePlot {
		GinkgoHelper()
		var res lineplot.LinePlot
		Expect(svc.NewRetrieve().
			Where(lineplot.MatchKeys(key)).
			Entry(&res).
			Exec(ctx, tx)).To(Succeed())
		return res
	}

	It("Should refuse to create a plot whose kind does not match", func(
		ctx SpecContext,
	) {
		plot := defaults.Fill(lineplot.LinePlot{
			Project:  &proj.Key,
			Name:     "mismatch",
			Channels: lineplot.Channels{X1: &ch1},
		})
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &plot)
		})).To(MatchError(ContainSubstring("axes.x1.kind")))
	})

	It("Should allow an edit of a plot with a stale kind", func(ctx SpecContext) {
		plot := createPlot(ctx)
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			stale := retrieveIn(ctx, tx, plot.Key)
			stale.Axes.X1.Kind = xValue
			return gorp.NewCreate[lineplot.Key, *lineplot.LinePlot]().
				Entry(&stale).
				Exec(ctx, tx)
		})).To(Succeed())
		Expect(dispatch(ctx, plot.Key, "d1", []lineplot.Action{
			lineplot.NewSetAction(
				lineplot.SetPayload{Path: []string{"name"}, Value: "renamed"},
			),
		})).To(Succeed())
	})

	Describe("A data type change of the x1 channel", func() {
		It("Should change the kind in the same transaction", func(ctx SpecContext) {
			x := MustSucceed(channeltestutil.CreateVirtual(ctx, db, channelSvc, 1))[0]
			plot := valued(defaults.Fill(lineplot.LinePlot{
				Project:  &proj.Key,
				Name:     "flip",
				Channels: lineplot.Channels{X1: &x, Y1: []channel.Key{ch5}},
			}))
			plot.Axes.X1.Bounds = &spatial.ClosedBounds{Lower: 1, Upper: 2}
			plot.Axes.X1.ManualBounds = lineplot.ManualBounds{Lower: true, Upper: true}
			plot.Axes.X1.Units = "psi"
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Create(ctx, &plot)
			})).To(Succeed())
			tx := DeferClose(db.OpenTx())
			Expect(channelSvc.NewWriter(tx).
				ChangeDataType(ctx, x, telem.TimestampT)).To(Succeed())
			res := retrieveIn(ctx, tx, plot.Key)
			Expect(res.Channels.X1).To(HaveValue(Equal(x)))
			Expect(res.Axes.X1.Kind).To(Equal(timeKind(lineplot.TimeModeAbsolute)))
			Expect(res.Axes.X1.Bounds).To(BeNil())
			Expect(res.Axes.X1.ManualBounds).To(Equal(lineplot.ManualBounds{}))
			Expect(res.Axes.X1.Units).To(BeEmpty())
			Expect(channelSvc.NewWriter(tx).
				ChangeDataType(ctx, x, telem.Float32T)).To(Succeed())
			Expect(retrieveIn(ctx, tx, plot.Key).Axes.X1.Kind).To(Equal(xValue))
		})

		It("Should leave a plot that uses the channel only on a y axis", func(
			ctx SpecContext,
		) {
			y := MustSucceed(channeltestutil.CreateVirtual(ctx, db, channelSvc, 1))[0]
			plot := defaults.Fill(lineplot.LinePlot{
				Project:  &proj.Key,
				Name:     "y only",
				Channels: lineplot.Channels{Y1: []channel.Key{y}},
			})
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Create(ctx, &plot)
			})).To(Succeed())
			tx := DeferClose(db.OpenTx())
			Expect(channelSvc.NewWriter(tx).
				ChangeDataType(ctx, y, telem.TimestampT)).To(Succeed())
			Expect(retrieveIn(ctx, tx, plot.Key).Axes.X1.Kind).
				To(Equal(timeKind(lineplot.TimeModeAbsolute)))
		})
	})

	Describe("A record that cannot be read", func() {
		createX := func(ctx SpecContext) (channel.Key, lineplot.LinePlot) {
			GinkgoHelper()
			x := MustSucceed(channeltestutil.CreateVirtual(ctx, db, channelSvc, 1))[0]
			plot := valued(defaults.Fill(lineplot.LinePlot{
				Project:  &proj.Key,
				Name:     "unreadable",
				Channels: lineplot.Channels{X1: &x},
			}))
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Create(ctx, &plot)
			})).To(Succeed())
			return x, plot
		}

		It("Should fail a create whose x1 channel cannot be read", func(
			ctx SpecContext,
		) {
			x := MustSucceed(channeltestutil.CreateVirtual(ctx, db, channelSvc, 1))[0]
			tx := DeferClose(db.OpenTx())
			corrupt[channel.Key, *channel.Channel](ctx, tx, x)
			plot := valued(defaults.Fill(lineplot.LinePlot{
				Project:  &proj.Key,
				Name:     "unreadable",
				Channels: lineplot.Channels{X1: &x},
			}))
			Expect(svc.NewWriter(tx).Create(ctx, &plot)).
				To(MatchError(ContainSubstring(undecodable)))
		})

		It("Should fail a sync whose x1 channel cannot be read", func(
			ctx SpecContext,
		) {
			x, _ := createX(ctx)
			tx := DeferClose(db.OpenTx())
			corrupt[channel.Key, *channel.Channel](ctx, tx, x)
			Expect(svc.NewWriter(tx).SyncKinds(ctx, x)).
				To(MatchError(ContainSubstring(undecodable)))
		})

		It("Should fail a sync of all plots when a plot cannot be read", func(
			ctx SpecContext,
		) {
			_, plot := createX(ctx)
			tx := DeferClose(db.OpenTx())
			corrupt[lineplot.Key, *lineplot.LinePlot](ctx, tx, plot.Key)
			Expect(svc.NewWriter(tx).SyncAllKinds(ctx)).
				To(MatchError(ContainSubstring(undecodable)))
		})
	})

	Describe("Import", func() {
		importPlot := func(ctx SpecContext, env imex.Envelope) error {
			return db.WithTx(ctx, func(tx gorp.Tx) error {
				_, err := imexSvc.Import(
					ctx,
					tx,
					env,
					imex.ImportOptions{Parent: proj.ResourceID()},
				)
				return err
			})
		}

		It("Should give a pre-v11 plot the kind of its x1 channel", func(
			ctx SpecContext,
		) {
			var id string
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				res, err := imexSvc.Import(ctx, tx, envelope(fmt.Sprintf(`{
					"version": 5,
					"type": "lineplot",
					"name": "Old XY",
					"channels": {
						"x1": %[1]d, "x2": 0, "y1": [%[2]d],
						"y2": [], "y3": [], "y4": []
					},
					"ranges": {"x1": [], "x2": []},
					"lines": [],
					"rules": []
				}`, ch1, ch2)), imex.ImportOptions{Parent: proj.ResourceID()})
				id = res.Key
				return err
			})).To(Succeed())
			var res lineplot.LinePlot
			Expect(svc.NewRetrieve().
				Where(lineplot.MatchKeys(MustSucceed(uuid.Parse(id)))).
				Entry(&res).
				Exec(ctx, db)).To(Succeed())
			Expect(res.Channels.X1).To(HaveValue(Equal(ch1)))
			Expect(res.Axes.X1.Kind).To(Equal(xValue))
		})

		It(
			"Should drop the x1 channel of a pre-v11 plot that the Core never issued",
			func(
				ctx SpecContext,
			) {
				var id string
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					res, err := imexSvc.Import(ctx, tx, envelope(`{
					"version": 5,
					"type": "lineplot",
					"name": "Old missing",
					"channels": {
						"x1": 404, "x2": 0, "y1": [],
						"y2": [], "y3": [], "y4": []
					},
					"ranges": {"x1": [], "x2": []},
					"lines": [],
					"rules": []
				}`), imex.ImportOptions{Parent: proj.ResourceID()})
					id = res.Key
					return err
				})).To(Succeed())
				var res lineplot.LinePlot
				Expect(svc.NewRetrieve().
					Where(lineplot.MatchKeys(MustSucceed(uuid.Parse(id)))).
					Entry(&res).
					Exec(ctx, db)).To(Succeed())
				Expect(res.Channels.X1).To(BeNil())
				Expect(res.Axes.X1.Kind).To(Equal(timeKind(lineplot.TimeModeAbsolute)))
			},
		)

		It("Should refuse a current file whose kind does not match", func(
			ctx SpecContext,
		) {
			plot := valued(defaults.Fill(lineplot.LinePlot{
				Project:  &proj.Key,
				Name:     "exported",
				Channels: lineplot.Channels{X1: &ch1},
			}))
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Create(ctx, &plot)
			})).To(Succeed())
			env := MustSucceed(svc.Export(ctx, db, lineplot.ResourceID(plot.Key)))
			raw := string(MustSucceed(json.Marshal(env)))
			Expect(raw).To(ContainSubstring(`"kind":{"type":"value"}`))
			raw = strings.Replace(
				raw,
				`"kind":{"type":"value"}`,
				`"kind":{"type":"time","mode":"absolute"}`,
				1,
			)
			Expect(importPlot(ctx, envelope(raw))).
				To(MatchError(ContainSubstring("axes.x1.kind")))
		})
	})
})

// undecodable is in the error of a read of a record that corrupt overwrote.
const undecodable = "all codecs failed to decode"

// corrupt overwrites the stored record of the entry with key in tx, so that a read of
// the entry fails to decode it.
func corrupt[K gorp.Key, E gorp.Entry[K]](ctx SpecContext, tx gorp.Tx, key K) {
	GinkgoHelper()
	iter := MustSucceed(gorp.WrapReader[K, E](tx).OpenIterator(gorp.IterOptions{}))
	var raw []byte
	for iter.First(); iter.Valid(); iter.Next() {
		if iter.Value().GorpKey() == key {
			raw = slices.Clone(iter.Key())
			break
		}
	}
	Expect(iter.Close()).To(Succeed())
	Expect(raw).ToNot(BeNil())
	Expect(tx.Set(ctx, raw, []byte("corrupt"))).To(Succeed())
}
