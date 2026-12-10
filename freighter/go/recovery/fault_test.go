// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package recovery_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/freighter/recovery"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Middleware fault guard", func() {
	var exits *ExitRecorder
	BeforeEach(func() { exits = &ExitRecorder{} })

	exec := func(os string, value any) error {
		GinkgoHelper()
		var mc freighter.MiddlewareCollector
		mc.Use(recovery.Middleware(alamos.Instrumentation{}, exits.Guard(os)))
		_, err := mc.Exec(newContext(), freighter.FinalizerFunc(
			func(freighter.Context) (freighter.Context, error) { panic(value) },
		))
		return err
	}

	It("Should exit on a hardware fault on Windows", func() {
		Expect(exec("windows", HardwareFault)).To(MatchError(recovery.ErrPanic))
		Expect(exits.Codes()).To(Equal([]int{2}))
	})

	It("Should still recover a hardware fault on other OSes", func() {
		Expect(exec("linux", HardwareFault)).To(MatchError(recovery.ErrPanic))
		Expect(exits.Codes()).To(BeEmpty())
	})

	DescribeTable("Should still recover a software panic",
		func(os string) {
			Expect(exec(os, "boom")).To(MatchError(recovery.ErrPanic))
			Expect(exits.Codes()).To(BeEmpty())
		},
		Entry("on Windows", "windows"),
		Entry("on Linux", "linux"),
	)
})
