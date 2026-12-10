// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package wasm_test

import (
	"context"
	"sync/atomic"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/runtime/node"
	"github.com/synnaxlabs/arc/stl/testutil"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/tetratelabs/wazero/api"
	"github.com/tetratelabs/wazero/experimental"
)

var _ = Describe("Node fault guard", func() {
	var exits *ExitRecorder
	BeforeEach(func() { exits = &ExitRecorder{} })

	// next runs a node whose division of lhs by rhs calls a MarkDone that panics with
	// value, and returns the errors that the node reports.
	next := func(ctx context.Context, os string, rhs int32, value any) []error {
		GinkgoHelper()
		g := binaryOpGraph("div", "lhs", "rhs", types.I32(), types.I32(),
			`{ return lhs / rhs }`)
		h := newHarness(ctx, g, nil)
		DeferCleanup(h.Close)
		h.module.FaultGuard = exits.Guard(os)
		h.SetInput("lhs", 0, telem.NewSeriesV[int32](1), telem.NewSeriesSecondsTSV(1))
		h.SetInput("rhs", 0, telem.NewSeriesV(rhs), telem.NewSeriesSecondsTSV(1))
		var errs []error
		h.CreateNode(ctx, "div").Next(node.Context{
			Context:       ctx,
			ReserveStamps: testutil.ReserveStamps(0),
			MarkChanged:   func(int) {},
			MarkDone:      func() { panic(value) },
			ReportError:   func(err error) { errs = append(errs, err) },
		})
		return errs
	}

	It("Should exit on a hardware fault on Windows", func(ctx SpecContext) {
		Expect(next(ctx, "windows", 1, HardwareFault)).To(ConsistOf(
			MatchError(ContainSubstring("WASM trap in node div")),
		))
		Expect(exits.Codes()).To(Equal([]int{2}))
	})

	It("Should still recover a hardware fault on other OSes", func(ctx SpecContext) {
		Expect(next(ctx, "linux", 1, HardwareFault)).To(ConsistOf(
			MatchError(ContainSubstring("WASM trap in node div")),
		))
		Expect(exits.Codes()).To(BeEmpty())
	})

	DescribeTable("Should still recover a software panic",
		func(ctx SpecContext, os string) {
			Expect(next(ctx, os, 1, "boom")).To(ConsistOf(
				MatchError(ContainSubstring("WASM trap in node div: boom")),
			))
			Expect(exits.Codes()).To(BeEmpty())
		},
		Entry("on Windows", "windows"),
		Entry("on Linux", "linux"),
	)

	It("Should still report a guest trap on Windows", func(ctx SpecContext) {
		Expect(next(ctx, "windows", 0, "boom")).To(ConsistOf(
			MatchError(ContainSubstring("integer divide by zero")),
		))
		Expect(exits.Codes()).To(BeEmpty())
	})

	Describe("Guest call", func() {
		// pow runs lhs ^ rhs through the math host while every function call in the
		// guest panics with value. wazero recovers a panic in a listener as it recovers
		// one in a host function, and returns it as the error of the guest call.
		pow := func(ctx context.Context, os string, lhs telem.Series, value any) []error {
			GinkgoHelper()
			var armed atomic.Bool
			ctx = experimental.WithFunctionListenerFactory(
				ctx,
				experimental.FunctionListenerFactoryFunc(
					func(api.FunctionDefinition) experimental.FunctionListener {
						return experimental.FunctionListenerFunc(func(
							context.Context,
							api.Module,
							api.FunctionDefinition,
							[]uint64,
							experimental.StackIterator,
						) {
							if armed.Load() {
								panic(value)
							}
						})
					},
				),
			)
			g := binaryOpGraph("pow", "lhs", "rhs", types.F64(), types.F64(),
				`{ return lhs ^ rhs }`)
			h := newHarness(ctx, g, nil)
			DeferCleanup(h.Close)
			h.module.FaultGuard = exits.Guard(os)
			h.SetInput("lhs", 0, lhs, stamps(lhs.Len()))
			h.SetInput("rhs", 0, telem.NewSeriesV(2.0), stamps(1))
			n := h.CreateNode(ctx, "pow")
			armed.Store(true)
			h.NextChanged(ctx, n, "pow")
			return h.Errors()
		}

		DescribeTable("Should exit on a hardware fault on Windows",
			func(ctx SpecContext, lhs telem.Series) {
				Expect(pow(ctx, "windows", lhs, HardwareFault)).To(ConsistOf(
					MatchError(ContainSubstring("node pow")),
				))
				Expect(exits.Codes()).To(Equal([]int{2}))
			},
			Entry("per sample", telem.NewSeriesV(3.0)),
			Entry("batched", telem.NewSeriesV(1.0, 2.0, 3.0, 4.0)),
		)

		DescribeTable("Should still report a hardware fault on other OSes",
			func(ctx SpecContext, lhs telem.Series) {
				Expect(pow(ctx, "linux", lhs, HardwareFault)).To(ConsistOf(
					MatchError(ContainSubstring("node pow")),
				))
				Expect(exits.Codes()).To(BeEmpty())
			},
			Entry("per sample", telem.NewSeriesV(3.0)),
			Entry("batched", telem.NewSeriesV(1.0, 2.0, 3.0, 4.0)),
		)

		It("Should still report a software panic on Windows", func(ctx SpecContext) {
			Expect(pow(ctx, "windows", telem.NewSeriesV(1.0, 2.0), "boom")).
				To(ConsistOf(MatchError(ContainSubstring("node pow"))))
			Expect(exits.Codes()).To(BeEmpty())
		})
	})
})
