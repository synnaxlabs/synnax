// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package good

import (
	"io"
	"strconv"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	. "github.com/synnaxlabs/x/testutil"
)

func expectEqual(a, b int) {
	GinkgoHelper()
	Expect(a).To(Equal(b))
}

func parse(s string) int {
	GinkgoHelper()
	return MustSucceed(strconv.Atoi(s))
}

func noAssertion(a int) int { return a + 1 }

func empty() {}

func withOffset(a int) {
	ExpectWithOffset(1, a).To(Equal(1))
	MustSucceedWithOffset[int](1)(strconv.Atoi("1"))
}

func poll(g Gomega, a int) {
	g.Expect(a).To(Equal(1))
}

func registers() {
	It("asserts in its own node", func() {
		Expect(1).To(Equal(1))
	})
}

func tableBody(a int) {
	Expect(a).To(Equal(1))
}

type fixture struct{}

func (fixture) entry(a int) {
	Expect(a).To(Equal(1))
}

var _ = Describe("good", func() {
	open := func() {
		GinkgoHelper()
		Expect(1).To(Equal(1))
	}
	nested := func() {
		DeferCleanup(func() {
			Expect(1).To(Equal(1))
		})
	}
	check := func(a int) {
		Expect(a).To(Equal(1))
	}
	_ = func() {
		Expect(1).To(Equal(1))
	}
	It("calls the helpers", func() {
		open()
		nested()
	})
	It("runs a named body", check)
	DescribeTable("checks", tableBody, Entry("one", 1))
	DescribeTable("checks a method", fixture{}.entry, Entry("one", 1))
	Eventually(func(g Gomega) {
		g.Expect(1).To(Equal(1))
	}).Should(Succeed())
})

func BenchmarkOpen(b *testing.B) {
	Expect(1).To(Equal(1))
	closeAll := func() {
		Expect(1).To(Equal(1))
	}
	closeAll()
}

var runBench = func(b *testing.B) {
	Expect(1).To(Equal(1))
}

func deferClose(c io.Closer) io.Closer {
	return DeferClose(c)
}

func openBench(tb testing.TB) int {
	tb.Helper()
	return MustSucceed(strconv.Atoi("1"))
}
