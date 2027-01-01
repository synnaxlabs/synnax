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
	"slices"
	"sync"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/node"
	storagetestutil "github.com/synnaxlabs/synnax/pkg/storage/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: clock keys across Takes that race Run, and a restart", func() {
	It("Should give each clock key once, inside the clock keys, to Takes of any "+
		"size that race Run, and none of them after a restart", func(ctx SpecContext) {
		store := DeferClose(storagetestutil.OpenLayer(ctx))
		handled := make(chan error, 16)
		open := func() (*channel.Service, *channel.ClockLease, func()) {
			GinkgoHelper()
			svc := MustSucceed(channel.NewService(ctx, channel.ServiceConfig{
				HostKey: 1,
				KV:      store.KV,
			}))
			l := MustSucceed(channel.NewClockLease(channel.ClockLeaseConfig{
				ErrorHandler: func(err error) { handled <- err },
			}))
			l.Bind(svc)
			return svc, l, StartRun(l.Run)
		}
		_, l, stop := open()
		sizes := []int{1, 7, 129, 300, 513}
		var (
			mu    sync.Mutex
			all   channel.Keys
			total int
			wg    sync.WaitGroup
		)
		for g := range 8 {
			for i := range 30 {
				total += sizes[(g+i)%len(sizes)]
			}
			wg.Go(func() {
				defer GinkgoRecover()
				for i := range 30 {
					keys := MustSucceed(l.Take(ctx, sizes[(g+i)%len(sizes)]))
					mu.Lock()
					all = append(all, keys...)
					mu.Unlock()
				}
			})
		}
		wg.Wait()
		stop()
		Expect(all).To(HaveLen(total))
		slices.Sort(all)
		Expect(slices.Compact(slices.Clone(all))).To(HaveLen(total))
		Expect(all[0]).To(BeNumerically(">=", channel.NewKey(2, 0)))
		Expect(all[len(all)-1]).To(BeNumerically("<", channel.NewKey(node.KeyFree, 0)))
		By("Restarting the service and the lease")
		_, l, stop = open()
		Expect(l.Take(ctx, 1)).To(HaveEach(BeNumerically(">", all[len(all)-1])))
		stop()
		By("Restarting again with a reserved key above the last lease")
		reserved := all[len(all)-1] + 1000
		svc, l, _ := open()
		Expect(svc.Reserve(ctx, channel.Keys{reserved})).To(Succeed())
		Expect(l.Take(ctx, 300)).To(HaveEach(BeNumerically(">", reserved)))
		Expect(handled).To(BeEmpty())
	})
})
