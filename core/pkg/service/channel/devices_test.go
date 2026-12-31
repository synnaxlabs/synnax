// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package channel_test

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("MatchDevices", func() {
	var (
		node testutil.Node
		svc  *channel.Service
		a, b channel.Channel
		// asked holds the devices, and read the snapshot, of the last call to
		// DeviceChannels.
		asked []resource.ID
		read  gorp.Snapshot
		left  = resource.ID{Type: "labjack", Key: "left"}
		right = resource.ID{Type: "labjack", Key: "right"}
	)
	open := func(ctx SpecContext, cfgs ...channel.ServiceConfig) {
		GinkgoHelper()
		node = testutil.NewNode(ctx)
		svc = openService(ctx, node, cfgs...)
		chs := []channel.Channel{
			{Handle: "a", DataType: telem.Float32T, Virtual: true},
			{Handle: "b", DataType: telem.Float32T, Virtual: true},
		}
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).CreateMany(ctx, &chs)
		})).To(Succeed())
		a, b = chs[0], chs[1]
	}
	// onDevices puts a on left and b on right.
	onDevices := channel.ServiceConfig{
		DeviceChannels: func(
			_ context.Context,
			snap gorp.Snapshot,
			devices []resource.ID,
		) (channel.Keys, error) {
			asked, read = devices, snap
			var keys channel.Keys
			for _, d := range devices {
				if d == left {
					keys = append(keys, a.Key())
				} else {
					keys = append(keys, b.Key())
				}
			}
			return keys, nil
		},
	}
	matched := func(
		ctx SpecContext,
		q channel.Retrieve,
		snap gorp.Snapshot,
	) []channel.Key {
		GinkgoHelper()
		var res []channel.Channel
		Expect(q.
			Where(channel.MatchKeys(a.Key(), b.Key())).
			Entries(&res).
			Exec(ctx, snap)).To(Succeed())
		return channel.KeysFromChannels(res)
	}

	It("Should match the channels that DeviceChannels returns", func(ctx SpecContext) {
		open(ctx, onDevices)
		q := svc.NewRetrieve().Where(channel.MatchDevices(left))
		Expect(matched(ctx, q, node.DB)).To(ConsistOf(a.Key()))
		Expect(asked).To(Equal([]resource.ID{left}))
	})

	It("Should pass DeviceChannels the snapshot that the query reads", func(
		ctx SpecContext,
	) {
		open(ctx, onDevices)
		tx := DeferClose(node.DB.OpenTx())
		matched(ctx, svc.NewRetrieve().Where(channel.MatchDevices(left)), tx)
		Expect(read).To(BeIdenticalTo(gorp.Snapshot(tx)))
	})

	It("Should leave out a device that Allow refuses, set before or after Where", func(
		ctx SpecContext,
	) {
		open(ctx, onDevices)
		allowed := func(id resource.ID) bool { return id != left }
		both := channel.MatchDevices(left, right)
		Expect(matched(ctx, svc.NewRetrieve().Allow(allowed).Where(both), node.DB)).
			To(ConsistOf(b.Key()))
		Expect(asked).To(Equal([]resource.ID{right}))
		Expect(matched(ctx, svc.NewRetrieve().Where(both).Allow(allowed), node.DB)).
			To(ConsistOf(b.Key()))
	})

	It("Should fail a query on a service with no DeviceChannels", func(
		ctx SpecContext,
	) {
		open(ctx)
		var res []channel.Channel
		Expect(svc.NewRetrieve().
			Where(channel.MatchDevices(left)).
			Entries(&res).
			Exec(ctx, node.DB)).
			To(MatchError(ContainSubstring("no source of the channels of devices")))
	})
})
