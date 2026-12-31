// Copyright 2026 Synnax Labs, Inc.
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

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/x/address"
	. "github.com/synnaxlabs/x/confluence"
	"github.com/synnaxlabs/x/confluence/testutil"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/signal"
)

var _ = Describe("Switch", func() {
	Context("Single Inlet", func() {
		var (
			ctx    signal.Context
			cancel context.CancelFunc
			input  *Stream[int]
			double *Stream[int]
			single *Stream[int]
			sw     *testutil.Switch[int]
		)
		BeforeEach(func() {
			ctx, cancel = signal.Isolated()
			input = NewStream[int](3)
			double = NewStream[int](3)
			single = NewStream[int](3)
			double.SetInletAddress("double")
			single.SetInletAddress("single")
			sw = &testutil.Switch[int]{}
			sw.InFrom(input)
			sw.OutTo(double)
			sw.OutTo(single)
		})
		AfterEach(func() {
			cancel()
		})
		It("Should route values to the correct inlets", func() {
			sw.Switch = func(ctx context.Context, i int) (address.Address, bool, error) {
				if i%2 == 0 {
					return "single", true, nil
				} else {
					return "double", true, nil
				}
			}
			sw.Flow(ctx, CloseOutputInletsOnExit())
			input.Inlet() <- 1
			input.Inlet() <- 2
			input.Inlet() <- 3
			input.Close()
			Expect(ctx.Wait()).To(Succeed())
			Expect(double.Outlet()).To(Receive(Equal(1)))
			Expect(single.Outlet()).To(Receive(Equal(2)))
			Expect(double.Outlet()).To(Receive(Equal(3)))
			Expect(double.Outlet()).To(BeClosed())
		})
		It("Should exit of the switch returns an error", func() {
			sw.Switch = func(ctx context.Context, i int) (address.Address, bool, error) {
				return "", false, errors.New("test error")
			}
			sw.Flow(ctx, CloseOutputInletsOnExit())
			input.Inlet() <- 1
			input.Inlet() <- 2
			input.Inlet() <- 3
			input.Close()
			Expect(ctx.Wait()).To(MatchError("test error"))
		})
		It("Should return an error if the address can't be resolved", func() {
			sw.Switch = func(ctx context.Context, i int) (address.Address, bool, error) {
				return "hello", true, nil
			}
			sw.Flow(ctx, CloseOutputInletsOnExit(), WithAddress("toCoverThis"))
			input.Inlet() <- 1
			Expect(ctx.Wait()).To(MatchError(address.ErrNotFound))
		})
	})
})
