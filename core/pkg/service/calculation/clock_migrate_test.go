// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package calculation_test

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	disttestutil "github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("ClockMigration", func() {
	It("Should stop with the error of its context and move no record", func(
		ctx SpecContext,
	) {
		var (
			node     = disttestutil.NewNode(ctx)
			statuses = MustOpen(status.OpenService(
				ctx,
				status.ServiceConfig{DB: node.DB},
			))
			channels = channeltestutil.OpenService(
				ctx,
				node,
				statuses,
				channeltestutil.OpenGroups(ctx, node.DB),
			)
			svc     = openCalculations(ctx, node, channels)
			upgrade = openPickUpgrade(ctx, node, channels, statuses, svc)
		)
		for _, name := range []string{"a", "b"} {
			index := channel.Channel{
				Handle:     name + "_time",
				DataType: telem.TimestampT,
			}
			var data channel.Channel
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				w := channels.NewWriter(tx)
				if err := w.Create(ctx, &index); err != nil {
					return err
				}
				data = channel.Channel{
					Handle:     name,
					DataType: telem.Float32T,
				}
				if err := w.Create(ctx, &data); err != nil {
					return err
				}
				channeltestutil.StageIndexFacts(ctx, tx, index.Key(), data.Key())
				return nil
			})).To(Succeed())
			w := MustSucceed(node.Framer.OpenWriter(ctx, writer.Config{
				Keys:             channel.Keys{data.Key()},
				Start:            telem.SecondTS,
				EnableAutoCommit: new(true),
				ControlSubject:   control.Subject{Name: "clock_migrate"},
			}))
			Expect(w.Write(frame.NewMulti(
				channel.Keys{w.Clocks()[data.Key()], data.Key()},
				[]telem.Series{
					telem.NewSeriesSecondsTSV(1, 2, 3),
					telem.NewSeriesV[float32](1, 2, 3),
				},
			))).To(BeTrue())
			Expect(w.Close()).To(Succeed())
		}
		out, _ := upgrade.create(ctx, "return a + b")
		holder := upgrade.hold(ctx, out)
		before := upgrade.held(ctx, holder)
		ended, cancel := context.WithCancel(ctx)
		cancel()
		migration := upgrade.migration()
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return migration.Run(ended, tx, alamos.Instrumentation{})
		})).To(MatchError(context.Canceled))
		Expect(upgrade.held(ctx, holder)).To(Equal(before))
		Expect(upgrade.run(ctx)).To(Succeed())
		Expect(upgrade.held(ctx, holder)).ToNot(Equal(before))
	})
})
