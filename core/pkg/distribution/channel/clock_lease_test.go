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
	"slices"
	"sync"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/node"
	storagetestutil "github.com/synnaxlabs/synnax/pkg/storage/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// span returns the n keys from first up.
func span(first channel.Key, n int) channel.Keys {
	keys := make(channel.Keys, n)
	for i := range keys {
		keys[i] = first + channel.Key(i)
	}
	return keys
}

var _ = Describe("ClockLease", func() {
	var (
		db      faultKV
		handled chan error
	)
	BeforeEach(func(ctx SpecContext) {
		store := DeferClose(storagetestutil.OpenLayer(ctx))
		db = newFaultKV(store.KV)
		handled = make(chan error, 64)
	})
	// open opens the service of host on db, and counts the Sets after its open.
	open := func(ctx context.Context, host node.Key) *channel.Service {
		GinkgoHelper()
		svc := openService(ctx, db, host)
		db.sets.Store(0)
		return svc
	}
	openLease := func(svc *channel.Service) *channel.ClockLease {
		GinkgoHelper()
		l := MustSucceed(channel.NewClockLease(channel.ClockLeaseConfig{
			ErrorHandler: func(err error) { handled <- err },
		}))
		l.Bind(svc)
		return l
	}

	Describe("NewClockLease", func() {
		It("Should require an error handler", func() {
			Expect(
				channel.NewClockLease(channel.ClockLeaseConfig{}),
			).Error().
				To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring("error_handler")),
				))
		})
	})

	Describe("Take", func() {
		It("Should fail before Bind", func(ctx SpecContext) {
			l := MustSucceed(channel.NewClockLease(channel.ClockLeaseConfig{
				ErrorHandler: func(error) {},
			}))
			Expect(l.Take(ctx, 1)).Error().To(MatchError(channel.ErrClockLeaseUnbound))
		})

		DescribeTable("Should give the first key above the lease of the host on a new "+
			"store", func(ctx SpecContext, host node.Key) {
			l := openLease(open(ctx, host))
			Expect(l.Take(ctx, 1)).To(Equal(channel.Keys{channel.NewKey(host+1, 0)}))
		},
			Entry("host 1", node.Key(1)),
			Entry("host 3", node.Key(3)),
		)

		DescribeTable("Should give keys above each key that Reserve raises the clock "+
			"keys to", func(ctx SpecContext, reserved, first channel.Key) {
			svc := open(ctx, 1)
			Expect(svc.Reserve(ctx, channel.Keys{reserved})).To(Succeed())
			Expect(openLease(svc).Take(ctx, 2)).To(Equal(span(first, 2)))
		},
			Entry("a key of another node above the host's lease",
				channel.NewKey(3, 7),
				channel.NewKey(3, 8),
			),
			Entry("a key of the host",
				channel.NewKey(1, 9),
				channel.NewKey(2, 0),
			),
			Entry("a free key",
				channel.NewKey(node.KeyFree, 9),
				channel.NewKey(2, 0),
			),
		)

		It("Should write the counter once for each lease of 256 keys", func(
			ctx SpecContext,
		) {
			l := openLease(open(ctx, 1))
			StartRun(l.Run)
			keys := make(channel.Keys, 0, 300)
			for range 300 {
				keys = append(keys, MustSucceed(l.Take(ctx, 1))...)
			}
			Expect(keys).To(Equal(span(channel.NewKey(2, 0), 300)))
			Expect(db.sets.Load()).To(Equal(int64(2)))
		})

		It("Should take the next lease at half of the current one, with no Take "+
			"waiting for it", func(ctx SpecContext) {
			l := openLease(open(ctx, 1))
			StartRun(l.Run)
			first := MustSucceed(l.Take(ctx, 1))[0]
			release := db.hold()
			DeferCleanup(release)
			Expect(l.Take(ctx, 127)).To(Equal(span(first+1, 127)))
			Eventually(db.held).Should(Receive())
			// A Take that waited for the held lease would end with its context.
			noWait, cancel := context.WithCancel(ctx)
			cancel()
			Expect(l.Take(noWait, 128)).To(Equal(span(first+128, 128)))
			release()
			Expect(l.Take(ctx, 1)).To(Equal(channel.Keys{first + 256}))
			Expect(db.sets.Load()).To(Equal(int64(2)))
		})

		DescribeTable("Should take one lease of max(256, the keys it lacks) when "+
			"fewer keys are left than it needs", func(ctx SpecContext, n, after int) {
			l := openLease(open(ctx, 1))
			first := MustSucceed(l.Take(ctx, 1))[0]
			Expect(l.Take(ctx, n)).To(Equal(span(first+1, n)))
			Expect(db.sets.Load()).To(Equal(int64(2)))
			Expect(l.Take(ctx, after)).To(Equal(span(first+1+channel.Key(n), after)))
			Expect(db.sets.Load()).To(Equal(int64(2)))
			Expect(l.Take(ctx, 1)).To(Equal(channel.Keys{
				first + 1 + channel.Key(n+after),
			}))
			Expect(db.sets.Load()).To(Equal(int64(3)))
		},
			Entry("a lease of 256 for a Take that lacks 45 keys", 300, 211),
			Entry("a lease of 345 for a Take that lacks 345 keys", 600, 0),
		)

		It("Should lose at most 384 keys at a restart", func(ctx SpecContext) {
			l := openLease(open(ctx, 1))
			stop := StartRun(l.Run)
			MustSucceed(l.Take(ctx, 1))
			last := MustSucceed(l.Take(ctx, 127))[126]
			Eventually(db.sets.Load).Should(Equal(int64(2)))
			stop()
			next := MustSucceed(openLease(open(ctx, 1)).Take(ctx, 1))[0]
			Expect(next - last - 1).To(Equal(channel.Key(384)))
		})

		It("Should report half of the keys used once, at the first lease that "+
			"reaches it", func(ctx SpecContext) {
			svc := open(ctx, 1)
			// Half of the keys is key 0x7FF80000.
			Expect(svc.Reserve(ctx, channel.Keys{0x7FF7FE00})).To(Succeed())
			l := openLease(svc)
			Expect(l.Take(ctx, 256)).To(Equal(span(0x7FF7FE01, 256)))
			Expect(handled).To(BeEmpty())
			Expect(l.Take(ctx, 1)).To(Equal(channel.Keys{0x7FF7FF01}))
			Expect(handled).To(Receive(MatchError(
				"half of the channel and clock keys are used",
			)))
			MustSucceed(l.Take(ctx, 256))
			Expect(handled).To(BeEmpty())
		})

		It("Should fail past the last key", func(ctx SpecContext) {
			svc := open(ctx, 1)
			Expect(svc.Reserve(ctx, channel.Keys{0xFFEFFEFF})).To(Succeed())
			l := openLease(svc)
			Expect(l.Take(ctx, 256)).To(Equal(span(0xFFEFFF00, 256)))
			Expect(l.Take(ctx, 1)).Error().To(MatchError(
				ContainSubstring("all channel and clock keys are used"),
			))
		})

		It("Should share its counter with the channels of Allocate, so no channel has "+
			"the key of a clock, and free channels take none of its keys", func(
			ctx SpecContext,
		) {
			svc := open(ctx, 1)
			l := openLease(svc)
			first := channel.NewKey(2, 0)
			Expect(allocate(ctx, svc, stored)).To(Equal(first))
			firstFree := allocate(ctx, svc, free)
			Expect(firstFree.Free()).To(BeTrue())
			Expect(l.Take(ctx, 256)).To(Equal(span(first+1, 256)))
			Expect(allocate(ctx, svc, free)).To(Equal(firstFree + 1))
			Expect(allocate(ctx, svc, stored)).To(Equal(first + 257))
			Expect(l.Take(ctx, 1)).To(Equal(channel.Keys{first + 258}))
		})

		It("Should return the error of the metadata store when its lease fails, and "+
			"lose no key", func(ctx SpecContext) {
			l := openLease(open(ctx, 1))
			db.failing.Store(true)
			Expect(l.Take(ctx, 1)).Error().To(MatchError(errDiskFull))
			db.failing.Store(false)
			Expect(l.Take(ctx, 1)).To(Equal(channel.Keys{channel.NewKey(2, 0)}))
		})

		It("Should return the error of its context when the context ends while it "+
			"waits for a lease", func(ctx SpecContext) {
			l := openLease(open(ctx, 1))
			StartRun(l.Run)
			MustSucceed(l.Take(ctx, 1))
			DeferCleanup(db.hold())
			MustSucceed(l.Take(ctx, 127))
			Eventually(db.held).Should(Receive())
			ended, cancel := context.WithCancel(ctx)
			cancel()
			Expect(l.Take(ended, 129)).Error().To(MatchError(context.Canceled))
		})

		It("Should give distinct keys to concurrent Takes", func(ctx SpecContext) {
			l := openLease(open(ctx, 1))
			StartRun(l.Run)
			var (
				mu    sync.Mutex
				all   channel.Keys
				wg    sync.WaitGroup
				total int
			)
			for g := range 8 {
				for i := range 50 {
					total += 1 + (g+i)%3
				}
				wg.Go(func() {
					defer GinkgoRecover()
					for i := range 50 {
						keys := MustSucceed(l.Take(ctx, 1+(g+i)%3))
						mu.Lock()
						all = append(all, keys...)
						mu.Unlock()
					}
				})
			}
			wg.Wait()
			slices.Sort(all)
			Expect(all).To(Equal(span(channel.NewKey(2, 0), total)))
		})
	})

	Describe("Run", func() {
		It("Should give the error of a failed lease to the error handler, and lease "+
			"again at a later Take", func(ctx SpecContext) {
			l := openLease(open(ctx, 1))
			StartRun(l.Run)
			first := MustSucceed(l.Take(ctx, 1))[0]
			db.failing.Store(true)
			MustSucceed(l.Take(ctx, 127))
			Eventually(handled).Should(Receive(MatchError(errDiskFull)))
			Expect(l.Take(ctx, 128)).To(Equal(span(first+128, 128)))
			Expect(l.Take(ctx, 1)).Error().To(MatchError(errDiskFull))
			db.failing.Store(false)
			Expect(l.Take(ctx, 1)).To(Equal(channel.Keys{first + 256}))
		})

		It("Should return when its context ends during a lease, and report nothing",
			func(ctx SpecContext) {
				l := openLease(open(ctx, 1))
				stop := StartRun(l.Run)
				MustSucceed(l.Take(ctx, 1))
				DeferCleanup(db.hold())
				MustSucceed(l.Take(ctx, 127))
				Eventually(db.held).Should(Receive())
				stop()
				Expect(handled).To(BeEmpty())
			})
	})
})
