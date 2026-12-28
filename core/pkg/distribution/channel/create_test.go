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
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/distribution"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/node"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	storagetestutil "github.com/synnaxlabs/synnax/pkg/storage/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Allocate", Ordered, func() {
	var n testutil.Node
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		n = testutil.NewNode(ctx)
	})

	It("Should assign a key above the lease of the host and create no storage channel",
		func(ctx SpecContext) {
			key := allocate(ctx, n.Channel, stored)
			Expect(key.Free()).To(BeFalse())
			Expect(key.Lease()).To(BeNumerically(">", n.Identity.HostKey))
			Expect(MustSucceed(n.Storage.TS.Keys())).ToNot(
				ContainElement(HaveField("Key", uint32(key))),
			)
		})
	DescribeTable("Should assign the next keys to a batch, in order",
		func(ctx SpecContext, free bool) {
			last := allocate(ctx, n.Channel, free)
			Expect(last.Free()).To(Equal(free))
			Expect(last.LocalKey()).ToNot(BeZero())
			Expect(MustSucceed(n.Channel.Allocate(ctx, 3, free))).
				To(Equal(channel.Keys{last + 1, last + 2, last + 3}))
		},
		Entry("of stored channels", stored),
		Entry("of free channels", free),
	)
	It(
		"Should take no key from the counter when asked for none",
		func(ctx SpecContext) {
			last := allocate(ctx, n.Channel, stored)
			Expect(MustSucceed(n.Channel.Allocate(ctx, 0, stored))).To(BeEmpty())
			Expect(allocate(ctx, n.Channel, stored)).To(Equal(last + 1))
		},
	)
})

var _ = Describe("Release", func() {
	var (
		db  faultKV
		svc *channel.Service
	)
	BeforeEach(func(ctx SpecContext) {
		db = newFaultKV(DeferClose(storagetestutil.OpenLayer(ctx)).KV)
		svc = openService(ctx, db, 1)
	})

	DescribeTable("Should give the released keys to the next channels, lowest first",
		func(ctx SpecContext, free bool) {
			keys := MustSucceed(svc.Allocate(ctx, 4, free))
			svc.Release(channel.Keys{keys[2]})
			svc.Release(channel.Keys{keys[0], keys[1]})
			Expect(MustSucceed(svc.Allocate(ctx, 2, free))).
				To(Equal(channel.Keys{keys[0], keys[1]}))
			Expect(MustSucceed(svc.Allocate(ctx, 3, free))).
				To(Equal(channel.Keys{keys[2], keys[3] + 1, keys[3] + 2}))
		},
		Entry("of stored channels", stored),
		Entry("of free channels", free),
	)

	It("Should take keys of both kinds in one call", func(ctx SpecContext) {
		key, freeKey := allocate(ctx, svc, stored), allocate(ctx, svc, free)
		svc.Release(channel.Keys{freeKey, key})
		Expect(allocate(ctx, svc, stored)).To(Equal(key))
		Expect(allocate(ctx, svc, free)).To(Equal(freeKey))
	})

	It("Should not report a released key as issued until a channel gets it", func(
		ctx SpecContext,
	) {
		kept, key := allocate(ctx, svc, free), allocate(ctx, svc, free)
		svc.Release(channel.Keys{key})
		Expect(svc.Issued(key)).To(BeFalse())
		Expect(svc.Issued(kept)).To(BeTrue())
		Expect(allocate(ctx, svc, free)).To(Equal(key))
		Expect(svc.Issued(key)).To(BeTrue())
	})

	It("Should keep the released keys when an Allocate fails", func(ctx SpecContext) {
		key := allocate(ctx, svc, free)
		svc.Release(channel.Keys{key})
		db.failing.Store(true)
		Expect(svc.Allocate(ctx, 2, free)).Error().To(MatchError(errDiskFull))
		db.failing.Store(false)
		Expect(allocate(ctx, svc, free)).To(Equal(key))
	})

	It("Should give no released key to a clock", func(ctx SpecContext) {
		key := allocate(ctx, svc, stored)
		svc.Release(channel.Keys{key})
		handled := make(chan error, 1)
		l := MustSucceed(channel.NewClockLease(channel.ClockLeaseConfig{
			ErrorHandler: func(err error) { handled <- err },
		}))
		l.Bind(svc)
		Expect(MustSucceed(l.Take(ctx, 1))[0]).To(BeNumerically(">", key))
		Expect(allocate(ctx, svc, stored)).To(Equal(key))
		Expect(handled).ToNot(Receive())
	})
})

var _ = Describe("Free key counter", func() {
	It("Should not reuse a free key after the Core reopens", func(ctx SpecContext) {
		store := DeferClose(storagetestutil.OpenLayer(ctx))
		create := func() channel.Key {
			GinkgoHelper()
			n := testutil.OpenNode(ctx, distribution.LayerConfig{Storage: store.Layer})
			defer func() { Expect(n.Close()).To(Succeed()) }()
			return allocate(ctx, n.Channel, free)
		}
		first := create()
		Expect(create()).To(BeNumerically(">", first))
	})
})

var _ = Describe("Reserve", Ordered, func() {
	var (
		n    testutil.Node
		host node.Key
	)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		n = testutil.NewNode(ctx)
		host = n.Identity.HostKey
	})

	It("Should allocate past the highest reserved key", func(ctx SpecContext) {
		last := allocate(ctx, n.Channel, stored)
		Expect(n.Channel.Reserve(ctx, channel.Keys{last + 5, last + 3})).To(Succeed())
		Expect(allocate(ctx, n.Channel, stored)).To(Equal(last + 6))
	})

	It("Should not lower the counter, and raise nothing for a free key", func(
		ctx SpecContext,
	) {
		last := allocate(ctx, n.Channel, stored)
		lastFree := allocate(ctx, n.Channel, free)
		Expect(n.Channel.Reserve(ctx, channel.Keys{
			channel.NewKey(host, 1),
			lastFree + 50,
		})).To(Succeed())
		Expect(allocate(ctx, n.Channel, stored)).To(Equal(last + 1))
		Expect(allocate(ctx, n.Channel, free)).To(Equal(lastFree + 1))
	})
})
