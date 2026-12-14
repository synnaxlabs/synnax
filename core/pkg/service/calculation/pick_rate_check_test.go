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
	"slices"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	disttestutil "github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Pick rate checks", func() {
	var (
		node     disttestutil.Node
		channels *channel.Service
		svc      *calculation.Service
	)
	BeforeEach(func(ctx SpecContext) {
		node = disttestutil.NewNode(ctx)
		statuses := MustOpen(status.OpenService(ctx, status.ServiceConfig{DB: node.DB}))
		groups := MustOpen(group.OpenService(ctx, group.ServiceConfig{
			DB:        node.DB,
			NameRules: channeltestutil.NameRules(),
		}))
		channels = MustOpen(channel.OpenService(ctx, channel.ServiceConfig{
			Channel: node.Channel,
			TS:      node.Storage.TS,
			Framer:  node.Framer,
			DB:      node.DB,
			HostKey: node.Identity.HostKey,
			Status:  statuses,
			Group:   groups,
		}))
		svc = MustOpen(calculation.OpenService(ctx, calculation.ServiceConfig{
			DB:      node.DB,
			Channel: channels,
			Framer:  node.Framer,
		}))
	})

	start := 10 * telem.SecondTS
	createChannel := func(ctx SpecContext, ch channel.Channel) channel.Channel {
		GinkgoHelper()
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return channels.NewWriter(tx).Create(ctx, &ch)
		})).To(Succeed())
		return ch
	}
	// stored creates a channel whose index holds, in one stretch, a stamp at start and
	// one more after each of intervals.
	stored := func(
		ctx SpecContext,
		name string,
		intervals ...telem.TimeSpan,
	) channel.Channel {
		GinkgoHelper()
		index := createChannel(ctx, channel.Channel{
			Name:     name + "_time",
			DataType: telem.TimestampT,
			IsIndex:  true,
		})
		if len(intervals) > 0 {
			stamps := make([]telem.TimeStamp, len(intervals)+1)
			stamps[0] = start
			for i, span := range intervals {
				stamps[i+1] = stamps[i].Add(span)
			}
			w := MustSucceed(node.Framer.OpenWriter(ctx, writer.Config{
				Keys:           channel.Keys{index.Key()},
				Start:          start,
				Sync:           new(true),
				ControlSubject: control.Subject{Name: "pick_rate_check"},
			}))
			Expect(w.Write(frame.NewUnary(index.Key(), telem.NewSeriesV(stamps...)))).
				To(BeTrue())
			_, authorized := MustSucceed2(w.Commit())
			Expect(authorized).To(BeTrue())
			Expect(w.Close()).To(Succeed())
		}
		return createChannel(ctx, channel.Channel{
			Name:       name,
			DataType:   telem.Float32T,
			LocalIndex: index.LocalKey,
		})
	}
	repeat := func(n int, span telem.TimeSpan) []telem.TimeSpan {
		return slices.Repeat([]telem.TimeSpan{span}, n)
	}
	create := func(ctx SpecContext, expression string) calculation.Calculation {
		GinkgoHelper()
		out := createChannel(ctx, channel.Channel{
			Name:     "out",
			DataType: telem.Float32T,
			Virtual:  true,
		})
		c := calculation.Calculation{Output: out.Key(), Expression: expression}
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &c)
		})).To(Succeed())
		return c
	}

	DescribeTable("Should rate an input by the median of its newest 16 intervals", func(
		ctx SpecContext,
		intervals []telem.TimeSpan,
		steadySpan telem.TimeSpan,
		winner string,
	) {
		keys := map[string]channel.Key{
			"rated":  stored(ctx, "rated", intervals...).Key(),
			"steady": stored(ctx, "steady", repeat(16, steadySpan)...).Key(),
		}
		Expect(create(ctx, "return rated + steady").Primary).
			To(Equal(new(keys[winner])))
	},
		// The mean of the intervals is about 719 ms, and the largest and the newest are
		// 10 s.
		Entry(
			"with a pause that raises the mean, the largest, and the newest interval",
			slices.Concat(
				repeat(15, 100*telem.Millisecond),
				repeat(1, 10*telem.Second),
			),
			500*telem.Millisecond,
			"rated",
		),
		// The smallest and the newest interval are 10 ms.
		Entry(
			"with a short interval that lowers the smallest and the newest interval",
			slices.Concat(repeat(15, telem.Second), repeat(1, 10*telem.Millisecond)),
			500*telem.Millisecond,
			"steady",
		),
		// The two middle intervals are 200 ms and 600 ms, so the median is 400 ms.
		Entry(
			"with two middle intervals whose mean is below the steady interval",
			slices.Concat(
				repeat(8, 200*telem.Millisecond),
				repeat(8, 600*telem.Millisecond),
			),
			500*telem.Millisecond,
			"rated",
		),
		Entry(
			"with two middle intervals whose mean is above the steady interval",
			slices.Concat(
				repeat(8, 200*telem.Millisecond),
				repeat(8, 600*telem.Millisecond),
			),
			300*telem.Millisecond,
			"steady",
		),
	)

	It("Should pick the first input in the text at the upgrade, though its key is "+
		"larger", func(ctx SpecContext) {
		a := stored(ctx, "a")
		b := stored(ctx, "b")
		Expect(b.Key()).To(BeNumerically(">", a.Key()))
		c := create(ctx, "return b + a")
		Expect(gorp.NewUpdate[calculation.Key, *calculation.Calculation]().
			Where(gorp.MatchKeys[calculation.Key, *calculation.Calculation](c.Key)).
			Change(func(
				_ gorp.Context,
				c *calculation.Calculation,
			) *calculation.Calculation {
				c.Primary = nil
				return c
			}).
			Exec(ctx, node.DB)).To(Succeed())
		Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
			DB:         node.DB,
			Namespace:  "pick_rate_check",
			Migrations: []gorp.Migration{svc.PrimaryMigration()},
		})).To(Succeed())
		var upgraded calculation.Calculation
		Expect(svc.NewRetrieve().
			Where(calculation.MatchKeys(c.Key)).
			Entry(&upgraded).
			Exec(ctx, node.DB)).To(Succeed())
		Expect(upgraded.Primary).To(Equal(new(b.Key())))
	})
})
