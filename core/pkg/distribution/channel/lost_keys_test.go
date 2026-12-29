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
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/node"
	storagetestutil "github.com/synnaxlabs/synnax/pkg/storage/testutil"
	"github.com/synnaxlabs/x/kv"
	"github.com/synnaxlabs/x/math"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("SkipLostKeys", func() {
	const host = node.Key(3)
	var db kv.DB
	BeforeEach(func(ctx SpecContext) {
		db = DeferClose(storagetestutil.OpenLayer(ctx)).KV
	})
	open := func(ctx context.Context) *channel.Service {
		GinkgoHelper()
		return openService(ctx, db, host)
	}

	DescribeTable(
		"Should skip the next keys of the host",
		func(ctx SpecContext, free bool, skipped channel.Key) {
			last := allocate(ctx, open(ctx), free)
			Expect(channel.SkipLostKeys(ctx, db, host)).To(Succeed())
			Expect(allocate(ctx, open(ctx), free)).To(Equal(last + skipped + 1))
		},
		Entry("for stored channels", stored, channel.Key(1<<20)),
		Entry("for free channels", free, channel.Key(1<<14)),
	)

	DescribeTable(
		"Should skip keys in a backup with no counter",
		func(ctx SpecContext, free bool, before channel.Key) {
			Expect(channel.SkipLostKeys(ctx, db, host)).To(Succeed())
			Expect(allocate(ctx, open(ctx), free)).To(Equal(before + 1))
		},
		Entry(
			"for stored channels, above each key that v0.62 gave",
			stored,
			channel.NewKey(host, channel.LocalKey(math.MaxUint20))+1<<20,
		),
		Entry("for free channels", free, channel.FreeKey+1<<14),
	)

	It("Should skip half of the free keys that are left", func(ctx SpecContext) {
		svc := open(ctx)
		const left = 100
		MustSucceed(svc.Allocate(ctx, int(math.MaxUint20)-left, free))
		last := allocate(ctx, svc, free)
		Expect(channel.SkipLostKeys(ctx, db, host)).To(Succeed())
		Expect(allocate(ctx, open(ctx), free)).To(Equal(last + (left-1)/2 + 1))
	})

	It("Should leave the keys of v0.62 as they are", func(ctx SpecContext) {
		given := channel.NewKey(host, 7)
		Expect(open(ctx).Reserve(ctx, channel.Keys{given})).To(Succeed())
		Expect(channel.SkipLostKeys(ctx, db, host)).To(Succeed())
		svc := open(ctx)
		Expect(svc.Issued(given)).To(BeTrue())
		Expect(svc.Issued(given + 1)).To(BeFalse())
	})

	It("Should return the error of the store", func(ctx SpecContext) {
		failing := newFaultKV(db)
		failing.failing.Store(true)
		Expect(channel.SkipLostKeys(ctx, failing, host)).To(MatchError(errDiskFull))
	})
})
