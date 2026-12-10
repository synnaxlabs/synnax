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
	"bytes"
	"context"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	. "github.com/synnaxlabs/x/testutil"
)

// blockUntil waits for release to close, whatever ctx does. A dump names it as the
// stuck function.
func blockUntil(_ context.Context, release <-chan struct{}) error {
	<-release
	return nil
}

var _ = Describe("StartRun stop timeout", func() {
	It("Should write the stack of every goroutine to the spec output when the run "+
		"does not return in time", func() {
		var out bytes.Buffer
		GinkgoWriter.TeeTo(&out)
		DeferCleanup(GinkgoWriter.ClearTeeWriters)
		release := make(chan struct{})
		DeferCleanup(func() { close(release) })
		stop := StartRun(func(ctx context.Context) error {
			return blockUntil(ctx, release)
		})
		failures := InterceptGomegaFailures(stop)
		Expect(failures).To(ConsistOf(ContainSubstring(
			"the run did not return within 10s of its stop",
		)))
		dump := out.String()
		Expect(dump).To(ContainSubstring(
			"the run did not return within 10s of its stop. The stack of every goroutine",
		))
		Expect(dump).To(ContainSubstring("testutil_test.blockUntil"))
		Expect(strings.Count(dump, "\ngoroutine ")).To(BeNumerically(">", 1))
	})
})
