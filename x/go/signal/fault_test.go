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
	"runtime"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/x/signal"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Fault guard", func() {
	It("Should still recover a hardware fault on OSes other than Windows", func() {
		if runtime.GOOS == "windows" {
			Skip("the guard ends the process on a hardware fault on Windows")
		}
		ctx, cancel := signal.Isolated()
		defer cancel()
		ctx.Go(func(context.Context) error {
			panic(HardwareFault)
		}, signal.RecoverWithErrOnPanic())
		Expect(ctx.Wait()).To(MatchError(ContainSubstring(HardwareFault.Error())))
	})

	It("Should still recover a software panic", func() {
		ctx, cancel := signal.Isolated()
		defer cancel()
		ctx.Go(func(context.Context) error {
			return immediatelyPanic()
		}, signal.RecoverWithErrOnPanic())
		Expect(ctx.Wait()).To(MatchError(ContainSubstring("routine panicked")))
	})
})
