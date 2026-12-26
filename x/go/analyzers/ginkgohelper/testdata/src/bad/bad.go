// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package bad

import (
	"strconv"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/x/testutil"
)

func expectEqual(a, b int) { // want "expectEqual asserts"
	Expect(a).To(Equal(b))
}

func parse(s string) int { // want "parse asserts"
	return testutil.MustSucceed(strconv.Atoi(s))
}

func helperLate(a int) { // want "helperLate asserts"
	Expect(a).To(Equal(1))
	GinkgoHelper()
}

func unreachable(kind int) { // want "unreachable asserts"
	if kind > 2 {
		Fail("unknown kind")
	}
}

type fixture struct{}

func (fixture) check(a int) { // want "check asserts"
	Ω(a).To(Equal(1))
}

type harness struct{}

func (harness) Close() { // want "Close asserts"
	Expect(1).To(Equal(1))
}

func entryArg(a int) { // want "entryArg asserts"
	Expect(a).To(Equal(1))
}

var global = func() { // want "global asserts"
	Eventually(func() int { return 1 }).Should(Equal(1))
}

var _ = Describe("bad", func() {
	open := func() { // want "open asserts"
		Expect(1).To(Equal(1))
	}
	var walk func(int)
	walk = func(n int) { // want "walk asserts"
		Consistently(n).Should(Equal(n))
		if n > 0 {
			walk(n - 1)
		}
	}
	var recovered = func() { // want "recovered asserts"
		defer GinkgoRecover()
		Expect(1).To(Equal(1))
	}
	var h harness
	DeferCleanup(h.Close)
	DescribeTable("runs", func(f func(int)) { f(1) }, Entry("one", entryArg))
	It("calls the helpers", func() {
		h.Close()
		open()
		walk(1)
		recovered()
	})
})
