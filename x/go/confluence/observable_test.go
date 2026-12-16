// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package confluence_test

import (
	"context"
	"sync/atomic"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	. "github.com/synnaxlabs/x/confluence"
	"github.com/synnaxlabs/x/signal"
)

var _ = Describe("Observable", func() {
	Describe("ObservableSubscriber", func() {
		It("Should notify observers when values are sent to the sink", func() {
			sub := NewObservableSubscriber[int]()
			inlet := NewStream[int](10)
			sub.InFrom(inlet)

			var received atomic.Int64
			sub.OnChange(func(_ context.Context, v int) {
				received.Store(int64(v))
			})

			ctx, cancel := signal.Isolated()
			defer cancel()
			sub.Flow(ctx)

			inlet.Inlet() <- 7
			Eventually(received.Load).Should(Equal(int64(7)))

			inlet.Inlet() <- 99
			Eventually(received.Load).Should(Equal(int64(99)))

			cancel()
			Expect(ctx.Wait()).To(MatchError(context.Canceled))
		})

		It("Should notify multiple observers", func() {
			sub := NewObservableSubscriber[int]()
			inlet := NewStream[int](10)
			sub.InFrom(inlet)

			var count atomic.Int64
			sub.OnChange(func(_ context.Context, _ int) { count.Add(1) })
			sub.OnChange(func(_ context.Context, _ int) { count.Add(1) })

			ctx, cancel := signal.Isolated()
			defer cancel()
			sub.Flow(ctx)

			inlet.Inlet() <- 1
			Eventually(count.Load).Should(Equal(int64(2)))

			cancel()
			Expect(ctx.Wait()).To(MatchError(context.Canceled))
		})
	})
})
