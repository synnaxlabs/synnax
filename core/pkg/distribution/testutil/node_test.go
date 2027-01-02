// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package testutil_test

import (
	"context"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/distribution"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer"
	"github.com/synnaxlabs/synnax/pkg/distribution/node"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	storagetestutil "github.com/synnaxlabs/synnax/pkg/storage/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Node", func() {
	It("Should open a node with host key 1", func(ctx SpecContext) {
		n := DeferClose(testutil.OpenNode(ctx))
		Expect(n.Identity.HostKey).To(Equal(node.KeyBootstrapper))
		Expect(n.Host.Key).To(Equal(node.KeyBootstrapper))
	})

	It("Should record the channels it creates for the framer", func(ctx SpecContext) {
		n := testutil.NewNode(ctx)
		ch := MustSucceed(n.CreateChannels(ctx, []channel.Channel{{
			Name:     "SG_01",
			DataType: telem.TimestampT,
		}}))[0]
		Expect(ch.Key().Free()).To(BeFalse())
		iter := MustSucceed(n.Framer.OpenIterator(ctx, framer.IteratorConfig{
			Keys:   channel.Keys{ch.Key()},
			Bounds: telem.TimeRangeMax,
		}))
		Expect(iter.Close()).To(Succeed())
	})

	It(
		"Should create channels while a transaction holds the write lock",
		func(ctx SpecContext) {
			n := testutil.NewNode(ctx)
			tx := DeferClose(n.DB.OpenTx())
			Expect(n.CreateChannels(ctx, []channel.Channel{{
				Name:     "SG_02",
				DataType: telem.Float64T,
				Virtual:  true,
			}})).To(HaveLen(1))
			Expect(tx.Commit(ctx)).To(Succeed())
		},
		NodeTimeout(10*time.Second),
	)

	It("Should use the storage layer an override passes", func(ctx SpecContext) {
		store := DeferClose(storagetestutil.OpenLayer(ctx))
		n := testutil.NewNode(ctx, distribution.LayerConfig{Storage: store.Layer})
		Expect(n.Storage).To(BeIdenticalTo(store.Layer))
	})

	DescribeTable("Should give keys that count as old only on an upgraded node",
		func(
			ctx SpecContext, open func(context.Context) testutil.Node, upgraded bool,
		) {
			n := open(ctx)
			Expect(n.Channel.Reserve(ctx, nil)).To(Succeed())
			for _, free := range []bool{true, false} {
				key := MustSucceed(n.Channel.Allocate(ctx, 1, free))[0]
				Expect(n.Channel.IssuedAtFirstOpen(key)).To(Equal(upgraded))
			}
		},
		Entry("upgraded", testutil.NewUpgradedNode, true),
		Entry(
			"new",
			func(ctx context.Context) testutil.Node { return testutil.NewNode(ctx) },
			false,
		),
	)

	It("Should close the distribution and storage layers", func(ctx SpecContext) {
		Expect(testutil.OpenNode(ctx).Close()).To(Succeed())
	})
})
