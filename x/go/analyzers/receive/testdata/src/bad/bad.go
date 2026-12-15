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
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("bad", func() {
	ch := make(chan int)
	var v int
	It("receives as a statement", func() {
		<-ch // want "not a bare receive"
	})
	Specify("receives into a new variable", func() {
		v := <-ch // want "not a bare receive"
		_ = v
	})
	BeforeEach(func() {
		v = <-ch // want "not a bare receive"
	})
	AfterEach(func() {
		v, ok := <-ch // want "not a bare receive"
		_, _ = v, ok
	})
	JustBeforeEach(func() {
		var w = (<-ch) // want "not a bare receive"
		_ = w
	})
	JustAfterEach(func() {
		if v > 0 {
			<-ch // want "not a bare receive"
		}
	})
	BeforeAll(func() {
		for range 2 {
			<-ch // want "not a bare receive"
		}
	})
	AfterAll(func() {
		DeferCleanup(func() {
			<-ch // want "not a bare receive"
		})
	})
	SynchronizedBeforeSuite(func() {
		<-ch // want "not a bare receive"
	}, func() {
		<-ch // want "not a bare receive"
	})
	DescribeTable("receives in a table body", func(int) {
		<-ch // want "not a bare receive"
	}, Entry("one", 1), Entry("two", func() {
		<-ch // want "not a bare receive"
	}))
	It("receives before a poll", func() {
		Eventually(<-ch).Should(Receive())   // want "not a bare receive"
		Consistently(<-ch).Should(Receive()) // want "not a bare receive"
	})
	It("receives in an expression", func() {
		Expect(<-ch).To(Receive()) // want "not a bare receive"
		if <-ch == 1 {             // want "not a bare receive"
			v = <-ch + 1 // want "not a bare receive"
		}
		ch <- <-ch // want "not a bare receive"
	})
})
