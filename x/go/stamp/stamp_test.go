// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package stamp_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/x/stamp"
)

var _ = Describe("Set", func() {
	since := func(s *stamp.Set[string], since uint64) []string {
		keys, _ := s.Since(since)
		return keys
	}

	It("Should start above zero, so a since of zero names every change", func() {
		s := stamp.New[string]()
		Expect(s.Now()).ToNot(BeZero())
		s.Move("a")
		Expect(since(s, 0)).To(Equal([]string{"a"}))
	})

	It("Should return only the keys that moved after since", func() {
		s := stamp.New[string]()
		s.Move("a")
		at := s.Now()
		s.Move("b", "c")
		keys, now := s.Since(at)
		Expect(keys).To(ConsistOf("b", "c"))
		Expect(now).To(BeNumerically(">", at))
	})

	It("Should list a key again after it moves again", func() {
		s := stamp.New[string]()
		s.Move("a")
		at := s.Now()
		Expect(since(s, at)).To(BeEmpty())
		s.Move("a")
		Expect(since(s, at)).To(Equal([]string{"a"}))
	})

	It("Should list a key once when one move names it twice", func() {
		s := stamp.New[string]()
		s.Move("a", "a")
		Expect(since(s, 0)).To(Equal([]string{"a"}))
	})

	It("Should list each key once, at its newest stamp, after its older stamps are "+
		"dropped", func() {
		s := stamp.New[string]()
		s.Move("a")
		at := s.Now()
		for range 10 {
			s.Move("b")
		}
		Expect(since(s, 0)).To(ConsistOf("a", "b"))
		Expect(since(s, at)).To(Equal([]string{"b"}))
	})
})
