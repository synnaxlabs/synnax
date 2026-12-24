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

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	. "github.com/synnaxlabs/x/confluence"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/signal"
)

var _ = Describe("Switch", func() {
	Describe("BatchSwitch", func() {
		var (
			ctx    signal.Context
			cancel context.CancelFunc
			input  *Stream[[]int]
			first  *Stream[int]
			second *Stream[int]
			sw     *BatchSwitch[[]int, int]
		)
		BeforeEach(func() {
			ctx, cancel = signal.Isolated()
			input = NewStream[[]int](3)
			first = NewStream[int](3)
			first.SetInletAddress("first")
			second = NewStream[int](3)
			second.SetInletAddress("second")
			sw = &BatchSwitch[[]int, int]{}
			sw.InFrom(input)
			sw.OutTo(first)
			sw.OutTo(second)
		})
		It("Should route values to the correct inlets", func() {
			sw.Switch = func(
				ctx context.Context,
				i []int,
				o map[string]int,
			) error {
				// first to first, second to second
				o["first"] = i[0]
				o["second"] = i[1]
				if i[0] == 5 {
					return errors.New("error")
				}
				return nil
			}
			sw.Flow(ctx, CloseOutputInletsOnExit())
			input.Inlet() <- []int{1, 2}
			input.Inlet() <- []int{3, 4}
			input.Inlet() <- []int{5, 6}
			Expect(ctx.Wait()).To(MatchError("error"))
			Expect(first.Outlet()).To(Receive(Equal(1)))
			Expect(second.Outlet()).To(Receive(Equal(2)))
			Expect(first.Outlet()).To(Receive(Equal(3)))
			Expect(second.Outlet()).To(Receive(Equal(4)))
			Expect(first.Outlet()).To(BeClosed())
			Expect(second.Outlet()).To(BeClosed())
		})
		It("Should return an error that names a target without an inlet", func() {
			sw.Switch = func(_ context.Context, _ []int, o map[string]int) error {
				o["third"] = 1
				return nil
			}
			sw.Flow(ctx, CloseOutputInletsOnExit())
			input.Inlet() <- []int{1}
			Expect(ctx.Wait()).
				To(MatchError(ContainSubstring("target third not found")))
		})
		It("Should exit if the context is cancelled", func() {
			sw.Switch = func(
				ctx context.Context,
				i []int,
				o map[string]int,
			) error {
				// first to first, second to second
				o["first"] = i[0]
				o["second"] = i[1]
				return nil
			}
			sw.Flow(ctx, CloseOutputInletsOnExit())
			input.Inlet() <- []int{1, 2}
			input.Inlet() <- []int{3, 4}
			input.Inlet() <- []int{5, 6}
			cancel()
			Expect(ctx.Wait()).To(MatchError(context.Canceled))
		})
	})
})
