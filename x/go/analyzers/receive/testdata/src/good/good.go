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
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func drain(ch chan int) int { return <-ch }

var _ = Describe("good", func() {
	ch := make(chan int)
	var v int
	It("receives with Eventually", func() {
		Eventually(ch).Should(Receive(&v))
	})
	It("receives in a goroutine", func() {
		go func() { <-ch }()
		go drain(ch)
	})
	It("receives in a func literal", func() {
		f := func() { <-ch }
		By("draining", func() { <-ch })
		f()
	})
	It("polls a channel or a func literal", func() {
		Eventually(ch).Should(Receive())
		Consistently(ch).Should(Receive())
		Eventually(func() int { return <-ch }).Should(Receive())
		Consistently(func() int { return <-ch }).Should(Receive())
	})
	It("receives in a select", func() {
		select {
		case v = <-ch:
		default:
		}
	})
	It("ranges over a channel", func() {
		for v = range ch {
		}
	})
	It("passes a function value", drainAll(ch))
	BeforeEach(func() {
		v = drain(ch)
	})
	<-ch
})

func drainAll(ch chan int) func() { return func() { <-ch } }

type suite struct{}

func (suite) It(string, func()) {}

func notGinkgo(ch chan int) {
	suite{}.It("has the name of a node", func() {
		<-ch
	})
}
