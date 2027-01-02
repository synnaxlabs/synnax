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

// ExpectNoAllocs asserts that a call of f allocates no memory. It counts the
// allocations of ten calls at most three times, and one count of zero passes.
func ExpectNoAllocs(f func()) {
	ginkgo.GinkgoHelper()
	// AllocsPerRun counts the allocations of the whole process, so another goroutine
	// can add to one count. An f that allocates adds to every count.
	allocs := testing.AllocsPerRun(10, f)
	for range 2 {
		if allocs == 0 {
			break
		}
		allocs = testing.AllocsPerRun(10, f)
	}
	gomega.Expect(allocs).To(gomega.BeZero())
}
