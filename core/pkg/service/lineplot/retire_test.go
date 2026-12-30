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
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	. "github.com/synnaxlabs/synnax/pkg/service/actions/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/lineplot"
	"github.com/synnaxlabs/x/defaults"
	"github.com/synnaxlabs/x/spatial"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("ClearX", func() {
	// old and other are timestamp channels.
	var old, other, data channel.Key
	BeforeEach(func(ctx SpecContext) {
		keys := MustSucceed(channeltestutil.CreateVirtual(ctx, db, channelSvc, 3))
		old, other, data = keys[0], keys[1], keys[2]
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			w := channelSvc.NewWriter(tx)
			if err := w.ChangeDataType(ctx, old, telem.TimestampT); err != nil {
				return err
			}
			return w.ChangeDataType(ctx, other, telem.TimestampT)
		})).To(Succeed())
	})
	// create stores a plot of old and data on y1 against x, on a time axis with bounds
	// that a person set.
	create := func(ctx SpecContext, x channel.Key) lineplot.LinePlot {
		GinkgoHelper()
		plot := defaults.Fill(lineplot.LinePlot{
			Project:  &proj.Key,
			Name:     "retire",
			Channels: lineplot.Channels{X1: &x, Y1: []channel.Key{old, data}},
			Lines: []lineplot.Line{
				{YAxis: lineplot.YAxisKeyY1, YChannel: data, StrokeWidth: 7},
			},
		})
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
		return plot
	}
	clearX := func(ctx SpecContext, keys ...channel.Key) {
		GinkgoHelper()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).ClearX(ctx, keys)
		})).To(Succeed())
	}
	retrieve := func(ctx SpecContext, key lineplot.Key) (res lineplot.LinePlot) {
		GinkgoHelper()
		Expect(svc.NewRetrieve().Where(lineplot.MatchKeys(key)).Entry(&res).
			Exec(ctx, db)).To(Succeed())
		return res
	}

	It("Should plot against time, and keep the axis, the lines, and their styles", func(
		ctx SpecContext,
	) {
		plot := create(ctx, old)
		clearX(ctx, old)
		res := retrieve(ctx, plot.Key)
		Expect(res.Channels.X1).To(BeNil())
		Expect(res.Channels.Y1).To(Equal([]channel.Key{old, data}))
		Expect(res.Axes).To(Equal(plot.Axes))
		Expect(res.Lines).To(HaveLen(2))
		Expect(res.Lines[1].StrokeWidth).To(Equal(7.0))
	})

	It("Should give each line the key that a plot against time gives it", func(
		ctx SpecContext,
	) {
		plot := create(ctx, old)
		clearX(ctx, old)
		res := retrieve(ctx, plot.Key)
		same := defaults.Fill(lineplot.LinePlot{
			Key:      plot.Key,
			Channels: lineplot.Channels{Y1: []channel.Key{old, data}},
		})
		same = MustSucceed(lineplot.Reduce(same, lineplot.NewSetXChannelAction(
			lineplot.SetXChannelPayload{Kind: plot.Axes.X1.Kind},
		)))
		Expect(res.Lines[1].Key).To(Equal(same.Lines[1].Key))
		Expect(res.Lines[1].Key).ToNot(Equal(plot.Lines[1].Key))
	})

	It("Should leave a plot against another channel as it is", func(ctx SpecContext) {
		plot := create(ctx, other)
		clearX(ctx, old)
		Expect(retrieve(ctx, plot.Key)).To(Equal(plot))
	})

	It("Should change nothing for no channels, and broadcast nothing", func(
		ctx SpecContext,
	) {
		plot := create(ctx, old)
		rec := &Recorder[lineplot.Key, lineplot.Action]{}
		DeferCleanup(svc.OnAction(rec.Record))
		clearX(ctx)
		Expect(retrieve(ctx, plot.Key)).To(Equal(plot))
		clearX(ctx, old)
		Expect(rec.Snapshot()).To(BeEmpty())
	})
})
