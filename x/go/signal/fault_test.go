// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package signal_test

import (
	"context"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/x/signal"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Fault guard", func() {
	var exits *ExitRecorder
	BeforeEach(func() { exits = &ExitRecorder{} })

	run := func(os string, value any, opts ...signal.RoutineOption) {
		GinkgoHelper()
		ctx, cancel := signal.Isolated(signal.WithFaultGuard(exits.Guard(os)))
		defer cancel()
		ctx.Go(func(context.Context) error { panic(value) }, opts...)
		Expect(
			ctx.Wait(),
		).To(Or(Succeed(), MatchError(ContainSubstring("runtime error"))))
	}

	DescribeTable("Should exit on a hardware fault on Windows",
		func(opts ...signal.RoutineOption) {
			run("windows", HardwareFault, opts...)
			Expect(exits.Codes()).To(ContainElement(2))
		},
		Entry("with an error on panic", signal.RecoverWithErrOnPanic()),
		Entry("without an error on panic", signal.RecoverWithoutErrOnPanic()),
		Entry(
			"with a retry on panic",
			signal.WithRetryOnPanic(1),
			signal.WithBaseRetryInterval(time.Millisecond),
			signal.RecoverWithoutErrOnPanic(),
		),
	)

	It("Should still recover a hardware fault on other OSes", func() {
		run("linux", HardwareFault, signal.RecoverWithErrOnPanic())
		Expect(exits.Codes()).To(BeEmpty())
	})

	DescribeTable("Should still recover a software panic",
		func(os string) {
			ctx, cancel := signal.Isolated(signal.WithFaultGuard(exits.Guard(os)))
			defer cancel()
			ctx.Go(func(context.Context) error {
				return immediatelyPanic()
			}, signal.RecoverWithErrOnPanic())
			Expect(ctx.Wait()).To(MatchError(ContainSubstring("routine panicked")))
			Expect(exits.Codes()).To(BeEmpty())
		},
		Entry("on Windows", "windows"),
		Entry("on Linux", "linux"),
	)
})
