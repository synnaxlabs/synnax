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
	"github.com/synnaxlabs/x/signal"
)

var _ = Describe("Delta", func() {
	var (
		inputOne  *Stream[int]
		outputOne *Stream[int]
		outputTwo *Stream[int]
	)
	BeforeEach(func() {
		inputOne = NewStream[int](1)
		outputOne = NewStream[int](2)
		outputOne.SetInletAddress("outputOne")
		outputTwo = NewStream[int](2)
		outputTwo.SetInletAddress("outputTwo")
	})

	Describe("DeltaMultiplier", func() {
		It("Should multiply input values to outputs", func() {
			delta := &DeltaMultiplier[int]{}
			delta.OutTo(outputOne, outputTwo)
			delta.InFrom(inputOne)
			ctx, cancel := signal.Isolated()
			defer cancel()
			delta.Flow(ctx)
			inputOne.Inlet() <- 1
			Eventually(outputOne.Outlet()).Should(Receive(Equal(1)))
			Eventually(outputTwo.Outlet()).Should(Receive(Equal(1)))
		})
		It("Should hold an inlet given twice once", func() {
			delta := &DeltaMultiplier[int]{}
			delta.OutTo(outputOne, outputTwo)
			delta.OutTo(outputOne)
			Expect(delta.Out).To(HaveExactElements(outputOne, outputTwo))
		})
		It("Should close inlets when the delta is closed", func() {
			delta := &DeltaMultiplier[int]{}
			delta.OutTo(outputOne)
			delta.InFrom(inputOne)
			ctx, cancel := signal.Isolated()
			defer cancel()
			delta.Flow(ctx, CloseOutputInletsOnExit())
			inputOne.Inlet() <- 1
			inputOne.Close()
			Expect(ctx.Wait()).To(Succeed())
			Expect(outputOne.Outlet()).To(Receive(Equal(1)))
			Expect(outputOne.Outlet()).To(BeClosed())
		})
	})

	Describe("DeltaTransformMultiplier", func() {
		It("Should multiply input values to outputs", func() {
			delta := &DeltaTransformMultiplier[int, int]{}
			delta.Transform = func(ctx context.Context, v int) (int, bool, error) {
				return v * 2, true, nil
			}
			delta.OutTo(outputOne, outputTwo)
			delta.InFrom(inputOne)
			ctx, cancel := signal.Isolated()
			defer cancel()
			delta.Flow(ctx)
			inputOne.Inlet() <- 1
			Eventually(outputOne.Outlet()).Should(Receive(Equal(2)))
			Eventually(outputTwo.Outlet()).Should(Receive(Equal(2)))
		})
		It("Should close inlets when the delta is closed", func() {
			delta := &DeltaTransformMultiplier[int, int]{}
			delta.Transform = func(ctx context.Context, v int) (int, bool, error) {
				return v * 2, true, nil
			}
			delta.OutTo(outputOne)
			delta.InFrom(inputOne)
			ctx, cancel := signal.Isolated()
			defer cancel()
			delta.Flow(ctx, CloseOutputInletsOnExit())
			inputOne.Inlet() <- 1
			inputOne.Close()
			Expect(ctx.Wait()).To(Succeed())
			Expect(outputOne.Outlet()).To(Receive(Equal(2)))
			Expect(outputOne.Outlet()).To(BeClosed())
		})
		It("Should not send a value when the transform returns false", func() {
			delta := &DeltaTransformMultiplier[int, int]{}
			delta.Transform = func(ctx context.Context, v int) (int, bool, error) {
				return v * 2, v != 1, nil
			}
			delta.OutTo(outputOne)
			delta.InFrom(inputOne)
			ctx, cancel := signal.Isolated()
			defer cancel()
			delta.Flow(ctx, CloseOutputInletsOnExit())
			inputOne.Inlet() <- 1
			inputOne.Close()
			Expect(ctx.Wait()).To(Succeed())
			Expect(outputOne.Outlet()).To(BeClosed())
		})
	})
})
