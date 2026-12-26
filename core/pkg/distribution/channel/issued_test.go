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
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	storagetestutil "github.com/synnaxlabs/synnax/pkg/storage/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Issued", Ordered, func() {
	var (
		n              testutil.Node
		last, lastFree channel.Key
	)
	// old is the last key that a Core of v0.62 gave to a channel of the host.
	old := channel.NewKey(1, 7)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		n = testutil.NewNode(ctx)
		Expect(n.Channel.Reserve(ctx, channel.Keys{old})).To(Succeed())
		last = allocate(ctx, n.Channel, stored)
		lastFree = allocate(ctx, n.Channel, free)
	})

	DescribeTable(
		"Should report whether a key was issued",
		func(key func() channel.Key, issued bool) {
			Expect(n.Channel.Issued(key())).To(Equal(issued))
		},
		Entry("an allocated key", func() channel.Key { return last }, true),
		Entry("an allocated free key", func() channel.Key { return lastFree }, true),
		Entry("a host key of v0.62", func() channel.Key { return old }, true),
		Entry(
			"a host key that v0.62 never gave",
			func() channel.Key { return old + 1 },
			false,
		),
		Entry("a key above the counter", func() channel.Key { return last + 1 }, false),
		Entry(
			"a free key above the counter",
			func() channel.Key { return lastFree + 1 },
			false,
		),
		Entry(
			"a zero local key",
			func() channel.Key { return channel.NewKey(1, 0) },
			false,
		),
		Entry("FreeKey", func() channel.Key { return channel.FreeKey }, false),
		Entry(
			"a key with lease 0",
			func() channel.Key { return channel.NewKey(0, 42) },
			false,
		),
	)
})

var _ = Describe("Issued after a counter write", func() {
	var (
		db  faultKV
		svc *channel.Service
	)
	BeforeEach(func(ctx SpecContext) {
		db = newFaultKV(DeferClose(storagetestutil.OpenLayer(ctx)).KV)
		svc = openService(ctx, db, 1)
	})

	It("Should not report a key that a failed Allocate never issued", func(
		ctx SpecContext,
	) {
		next := allocate(ctx, svc, free) + 1
		db.failing.Store(true)
		Expect(svc.Allocate(ctx, []channel.Channel{free})).Error().
			To(MatchError(errDiskFull))
		db.failing.Store(false)
		issued := svc.Issued(next)
		// After a restart, the counter gives next to a new channel, so a weak link
		// that a write accepted while Issued(next) was true binds to it.
		Expect(allocate(ctx, openService(ctx, db, 1), free)).To(Equal(next))
		Expect(issued).To(BeFalse())
	})

	It("Should not report a key that storage does not hold after two concurrent "+
		"Allocates", func(ctx SpecContext) {
		allocate(ctx, svc, free)
		pass, release := db.hold()
		DeferCleanup(release)
		start := func() <-chan channel.Key {
			done := make(chan channel.Key, 1)
			go func() {
				defer GinkgoRecover()
				done <- allocate(ctx, svc, free)
			}()
			return done
		}
		firstDone := start()
		Eventually(db.held).Should(Receive())
		pass()
		secondDone := start()
		// A second Allocate that does not wait for the first writes its counter first.
		var first, last channel.Key
		select {
		case last = <-secondDone:
		case <-time.After(200 * time.Millisecond):
		}
		release()
		Eventually(firstDone).Should(Receive(&first))
		if last == 0 {
			Eventually(secondDone).Should(Receive(&last))
		}
		Expect(last).To(Equal(first + 1))
		issued := svc.Issued(last)
		again := allocate(ctx, openService(ctx, db, 1), free)
		Expect(issued).To(BeTrue())
		Expect(again).To(BeNumerically(">", last))
	})
})

var _ = Describe("IssuedAtFirstOpen", func() {
	var open func(ctx SpecContext) *channel.Service
	BeforeEach(func(ctx SpecContext) {
		store := DeferClose(storagetestutil.OpenLayer(ctx))
		open = func(ctx SpecContext) *channel.Service {
			GinkgoHelper()
			return openService(ctx, store.KV, 1)
		}
	})

	It("Should keep the answer of the first open on a later open", func(
		ctx SpecContext,
	) {
		out := MustSucceed(open(ctx).Allocate(ctx, []channel.Channel{free, stored}))
		reopened := open(ctx)
		for _, ch := range out {
			Expect(reopened.Issued(ch.Key())).To(BeTrue())
			Expect(reopened.IssuedAtFirstOpen(ch.Key())).To(BeFalse())
		}
	})

	It("Should count a key of another node up to the first reserve, and keep the "+
		"answer once new channels take the keys after it", func(ctx SpecContext) {
		reserved := channel.NewKey(2, 7)
		svc := open(ctx)
		Expect(svc.Reserve(ctx, channel.Keys{reserved})).To(Succeed())
		created := allocate(ctx, svc, channel.Channel{
			Name:     "level",
			DataType: telem.Float32T,
		})
		Expect(created).To(Equal(reserved + 1))
		for _, s := range []*channel.Service{svc, open(ctx)} {
			Expect(s.Reserve(ctx, channel.Keys{reserved, created})).To(Succeed())
			Expect(s.IssuedAtFirstOpen(reserved)).To(BeTrue())
			Expect(s.IssuedAtFirstOpen(channel.NewKey(2, 3))).To(BeTrue())
			Expect(s.IssuedAtFirstOpen(created)).To(BeFalse())
			Expect(s.Issued(created)).To(BeTrue())
		}
	})

	It("Should count no key with lease 0 as issued", func(ctx SpecContext) {
		Expect(open(ctx).IssuedAtFirstOpen(channel.NewKey(0, 42))).To(BeFalse())
	})
})
