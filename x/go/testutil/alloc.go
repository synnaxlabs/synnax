// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package testutil

import (
	"testing"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// ExpectNoAllocs asserts that a call of f allocates no memory. f runs many times, and
// its first call may allocate.
func ExpectNoAllocs(f func()) {
	ginkgo.GinkgoHelper()
	// AllocsPerRun counts the allocations of the whole process, so another goroutine
	// can add to one count. An f that allocates adds to every count.
	gomega.Eventually(testing.AllocsPerRun).
		WithArguments(10, f).
		Should(gomega.BeZero())
}
