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
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Allocate", Ordered, func() {
	var n testutil.Node
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		n = testutil.NewNode(ctx)
	})

	It(
		"Should assign a key above the lease of the host and create no storage channel",
		func(ctx SpecContext) {
			out := MustSucceed(n.Channel.Allocate(ctx, []channel.Channel{
				{Name: "host", DataType: telem.TimestampT},
			}))
			Expect(out[0].Key().Free()).To(BeFalse())
			Expect(out[0].Key().Lease()).To(BeNumerically(">", n.Identity.HostKey))
			Expect(MustSucceed(n.Storage.TS.Keys())).ToNot(
				ContainElement(HaveField("Key", uint32(out[0].Key()))),
			)
		},
	)
	It("Should assign sequential keys across a batch", func(ctx SpecContext) {
		out := MustSucceed(n.Channel.Allocate(ctx, []channel.Channel{
			{Name: "batch-a", DataType: telem.TimestampT},
			{Name: "batch-b", DataType: telem.TimestampT},
			{Name: "batch-c", DataType: telem.TimestampT},
		}))
		Expect(out[1].Key()).To(Equal(out[0].Key() + 1))
		Expect(out[2].Key()).To(Equal(out[1].Key() + 1))
	})
	It("Should assign a free key to a channel with FreeKey", func(ctx SpecContext) {
		out := MustSucceed(n.Channel.Allocate(ctx, []channel.Channel{{
			RawKey:   channel.FreeKey,
			Name:     "free",
			DataType: telem.Float32T,
			Virtual:  true,
		}}))
		Expect(out[0].Key().LocalKey()).ToNot(BeZero())
		Expect(out[0].Key().Free()).To(BeTrue())
	})
	It("Should keep the order of a batch with free channels, and each key that a "+
		"channel has", func(ctx SpecContext) {
		in := []channel.Channel{
			{RawKey: channel.FreeKey, Name: "free", Virtual: true},
			{Name: "stored"},
			{RawKey: 42, Name: "assigned"},
			{RawKey: channel.FreeKey, Name: "free too", Virtual: true},
		}
		out := MustSucceed(n.Channel.Allocate(ctx, in))
		Expect(out).To(HaveExactElements(
			HaveField("Name", "free"),
			HaveField("Name", "stored"),
			Equal(in[2]),
			HaveField("Name", "free too"),
		))
		Expect(out[0].Key().Free()).To(BeTrue())
		Expect(out[1].Key().Free()).To(BeFalse())
		Expect(out[3].Key()).To(Equal(out[0].Key() + 1))
		Expect(in[1].Key()).To(BeZero())
	})
})

var _ = Describe("Issued", Ordered, func() {
	var (
		n    testutil.Node
		free channel.Channel
		last channel.Key
	)
	// old is the last key that a Core of v0.62 gave to a channel of the host.
	old := channel.NewKey(1, 7)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		n = testutil.NewNode(ctx)
		Expect(n.Channel.Reserve(ctx, channel.Keys{old})).To(Succeed())
		out := MustSucceed(n.Channel.Allocate(ctx, []channel.Channel{
			{Name: "stored", DataType: telem.TimestampT},
			{
				RawKey:   channel.FreeKey,
				Name:     "free",
				DataType: telem.Float32T,
				Virtual:  true,
			},
		}))
		last, free = out[0].Key(), out[1]
	})

	DescribeTable(
		"Should report whether a key was issued",
		func(key func() channel.Key, issued bool) {
			Expect(n.Channel.Issued(key())).To(Equal(issued))
		},
		Entry("an allocated key", func() channel.Key { return last }, true),
		Entry("an allocated free key", func() channel.Key { return free.Key() }, true),
		Entry("a host key of v0.62", func() channel.Key { return old }, true),
		Entry(
			"a host key that v0.62 never gave",
			func() channel.Key { return old + 1 },
			false,
		),
		Entry("a key above the counter", func() channel.Key { return last + 1 }, false),
		Entry(
			"a free key above the counter",
			func() channel.Key { return free.Key() + 1 },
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

var _ = Describe("Free key counter", func() {
	It("Should not reuse a free key after the Core reopens", func(ctx SpecContext) {
		store := DeferClose(storagetestutil.OpenLayer(ctx))
		create := func() channel.Key {
			GinkgoHelper()
			n := testutil.OpenNode(ctx, distribution.LayerConfig{Storage: store.Layer})
			defer func() { Expect(n.Close()).To(Succeed()) }()
			out := MustSucceed(n.Channel.Allocate(ctx, []channel.Channel{{
				RawKey:   channel.FreeKey,
				Name:     "free",
				DataType: telem.Float32T,
				Virtual:  true,
			}}))
			return out[0].Key()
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
	allocate := func(ctx SpecContext, ch channel.Channel) channel.Key {
		GinkgoHelper()
		return MustSucceed(n.Channel.Allocate(ctx, []channel.Channel{ch}))[0].Key()
	}
	stored := channel.Channel{Name: "stored", DataType: telem.TimestampT}
	free := channel.Channel{
		RawKey:   channel.FreeKey,
		Name:     "free",
		DataType: telem.Float32T,
		Virtual:  true,
	}

	It("Should allocate past the highest reserved key", func(ctx SpecContext) {
		last := allocate(ctx, stored)
		Expect(n.Channel.Reserve(ctx, channel.Keys{last + 5, last + 3})).To(Succeed())
		Expect(allocate(ctx, stored)).To(Equal(last + 6))
	})

	It("Should not lower the counter, and raise nothing for a free key", func(
		ctx SpecContext,
	) {
		last, lastFree := allocate(ctx, stored), allocate(ctx, free)
		Expect(n.Channel.Reserve(ctx, channel.Keys{
			channel.NewKey(host, 1),
			lastFree + 50,
		})).To(Succeed())
		Expect(allocate(ctx, stored)).To(Equal(last + 1))
		Expect(allocate(ctx, free)).To(Equal(lastFree + 1))
	})
})
