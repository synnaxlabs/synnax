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
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/node"
	storagetestutil "github.com/synnaxlabs/synnax/pkg/storage/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("IssuedAtFirstOpen", func() {
	It("Should keep the answer of the first open on a later open", func(
		ctx SpecContext,
	) {
		store := DeferClose(storagetestutil.OpenLayer(ctx))
		host := node.Key(1)
		open := func() *channel.Service {
			GinkgoHelper()
			return MustSucceed(channel.NewService(ctx, channel.ServiceConfig{
				HostKey: host,
				KV:      store.KV,
			}))
		}
		out := MustSucceed(open().Allocate(ctx, []channel.Channel{
			{
				Name:     "pressure",
				DataType: telem.Float32T,
				RawKey:   channel.FreeKey,
				Virtual:  true,
			},
			{
				Name:     "time",
				DataType: telem.TimestampT,
			},
		}))
		reopened := open()
		for _, ch := range out {
			Expect(reopened.Issued(ch.Key())).To(BeTrue())
			Expect(reopened.IssuedAtFirstOpen(ch.Key())).To(BeFalse())
		}
	})

	It("Should count a key of another node up to the first reserve, and keep the "+
		"answer once new channels take the keys after it", func(ctx SpecContext) {
		store := DeferClose(storagetestutil.OpenLayer(ctx))
		open := func() *channel.Service {
			GinkgoHelper()
			return MustSucceed(channel.NewService(ctx, channel.ServiceConfig{
				HostKey: node.Key(1),
				KV:      store.KV,
			}))
		}
		stored := channel.NewKey(2, 7)
		svc := open()
		Expect(svc.Reserve(ctx, channel.Keys{stored})).To(Succeed())
		created := MustSucceed(svc.Allocate(ctx, []channel.Channel{
			{Name: "level", DataType: telem.Float32T},
		}))[0].Key()
		Expect(created).To(Equal(stored + 1))
		for _, s := range []*channel.Service{svc, open()} {
			Expect(s.Reserve(ctx, channel.Keys{stored, created})).To(Succeed())
			Expect(s.IssuedAtFirstOpen(stored)).To(BeTrue())
			Expect(s.IssuedAtFirstOpen(channel.NewKey(2, 3))).To(BeTrue())
			Expect(s.IssuedAtFirstOpen(created)).To(BeFalse())
			Expect(s.Issued(created)).To(BeTrue())
		}
	})

	It("Should count no key with lease 0 as issued", func(ctx SpecContext) {
		store := DeferClose(storagetestutil.OpenLayer(ctx))
		svc := MustSucceed(channel.NewService(ctx, channel.ServiceConfig{
			HostKey: node.Key(1),
			KV:      store.KV,
		}))
		Expect(svc.IssuedAtFirstOpen(channel.NewKey(0, 42))).To(BeFalse())
	})
})
