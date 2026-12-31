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

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/lineplot"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	svclayer "github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/x/defaults"
	"github.com/synnaxlabs/x/spatial"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Line plot x1 kind at start", func() {
	It("Should reset the x1 bounds of a plot whose channel hydration repairs", func(
		ctx SpecContext,
	) {
		node := testutil.NewNode(ctx)
		db := node.DB
		first := MustSucceed(svclayer.Open(ctx, node))
		base := channel.Channel{
			Handle:     UniqueChannelName(),
			DataType: telem.Float32T,
			Virtual:  true,
		}
		var output channel.Channel
		proj := project.Project{Name: "Plots"}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			if err := first.Project.NewWriter(tx).Create(ctx, &proj); err != nil {
				return err
			}
			if err := first.Channel.NewWriter(tx).Create(ctx, &base); err != nil {
				return err
			}
			c := calculation.Calculation{
				Expression: fmt.Sprintf("return %s * 2", base.Handle),
			}
			outputs, err := first.Calculation.NewWriter(tx).CreateOutput(
				ctx,
				&c,
				channel.Channel{Handle: UniqueChannelName(), Virtual: true},
			)
			if err != nil {
				return err
			}
			output = outputs[0]
			return nil
		})).To(Succeed())
		x := output.Key()
		plot := defaults.Fill(lineplot.LinePlot{
			Name:     "plot",
			Project:  &proj.Key,
			Channels: lineplot.Channels{X1: &x},
		})
		plot.Axes.X1.Kind = lineplot.XAxisKind{Variant: lineplot.ValueXAxisKind{}}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return first.LinePlot.NewWriter(tx).Create(ctx, &plot)
		})).To(Succeed())
		Expect(first.Close(ctx)).To(Succeed())

		By("Storing a stale timestamp type and a time axis with manual bounds")
		output.DataType = telem.TimestampT
		Expect(gorp.NewCreate[channel.Key, *channel.Channel]().
			Entry(&output).
			Exec(ctx, db)).To(Succeed())
		plot.Axes.X1.Kind = lineplot.XAxisKind{
			Variant: lineplot.TimeXAxisKind{Mode: lineplot.TimeModeAbsolute},
		}
		plot.Axes.X1.Bounds = &spatial.ClosedBounds{Lower: 1, Upper: 2}
		plot.Axes.X1.ManualBounds = lineplot.ManualBounds{Lower: true, Upper: true}
		Expect(gorp.NewCreate[lineplot.Key, *lineplot.LinePlot]().
			Entry(&plot).
			Exec(ctx, db)).To(Succeed())

		second := MustSucceed(svclayer.Open(ctx, node))
		DeferCleanup(func(ctx SpecContext) {
			Expect(second.Close(ctx)).To(Succeed())
		})
		var got lineplot.LinePlot
		Expect(second.LinePlot.NewRetrieve().
			Where(lineplot.MatchKeys(plot.Key)).
			Entry(&got).
			Exec(ctx, db)).To(Succeed())
		Expect(got.Axes.X1.Kind).
			To(Equal(lineplot.XAxisKind{Variant: lineplot.ValueXAxisKind{}}))
		Expect(got.Axes.X1.Bounds).To(BeNil())
		Expect(got.Axes.X1.ManualBounds).To(Equal(lineplot.ManualBounds{}))
	})
})
