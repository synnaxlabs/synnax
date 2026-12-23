// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package index_test

import (
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp/internal/index"
	"github.com/synnaxlabs/x/set"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Multi", func() {
	var (
		m   *index.Multi[*scope, int, string]
		txn *scope
	)
	BeforeEach(func() {
		m = index.NewMulti[*scope, int, string](index.DefaultRetained)
		insert, finish := m.Populate()
		insert(1, []string{"a", "b"})
		insert(2, []string{"b"})
		finish(nil)
		txn = &scope{}
	})

	It("Should map each value to every key that holds it", func() {
		Expect(m.Get(nil, "a")).To(ConsistOf(1))
		Expect(m.Get(nil, "b")).To(ConsistOf(1, 2))
		Expect(m.Get(nil, "a", "b")).To(ConsistOf(1, 2))
		Expect(m.Get(nil)).To(BeEmpty())
	})

	It("Should return a key that holds two of the values once, at the first", func() {
		Expect(m.Get(nil, "b", "a")).To(Equal([]int{1, 2}))
		m.Stage(txn, 3, []string{"c", "a"})
		Expect(m.Get(txn, "a", "c", "b")).To(Equal([]int{1, 3, 2}))
	})

	It("Should replace all values of a key on Set", func() {
		m.Stage(nil, 1, []string{"c"})
		Expect(m.Get(nil, "a")).To(BeEmpty())
		Expect(m.Get(nil, "b")).To(ConsistOf(2))
		Expect(m.Get(nil, "c")).To(ConsistOf(1))
	})

	It("Should ignore a write of the current values", func() {
		m.Stage(nil, 1, []string{"a", "b"})
		Expect(m.Get(nil, "a")).To(ConsistOf(1))
		Expect(m.Get(nil, "b")).To(ConsistOf(1, 2))
	})

	It("Should show staged changes only to their scope", func() {
		m.Stage(txn, 1, []string{"b"})
		m.Stage(txn, 3, []string{"a"})
		m.StageDelete(txn, 2)
		Expect(m.Get(txn, "a")).To(ConsistOf(3))
		Expect(m.Get(txn, "b")).To(ConsistOf(1))
		Expect(m.Get(nil, "a")).To(ConsistOf(1))
	})

	It("Should apply staged changes when the scope commits", func() {
		m.Stage(txn, 1, nil)
		txn.end(true)
		Expect(m.Get(nil, "a")).To(BeEmpty())
		Expect(m.Get(nil, "b")).To(ConsistOf(2))
	})

	It("Should track many holders of one value", func() {
		for k := 10; k < 110; k++ {
			m.Stage(nil, k, []string{"c"})
		}
		Expect(m.Get(nil, "c")).To(HaveLen(100))
		for k := 10; k < 109; k++ {
			m.StageDelete(nil, k)
		}
		Expect(m.Get(nil, "c")).To(ConsistOf(109))
	})

	It("Should drop a staged delete when the scope does not commit", func() {
		m.StageDelete(txn, 1)
		Expect(m.Get(txn, "a")).To(BeEmpty())
		txn.end(false)
		Expect(m.Get(nil, "a")).To(ConsistOf(1))
		Expect(m.Get(txn, "a")).To(ConsistOf(1))
	})

	Describe("GetEach", func() {
		It("Should return the keys that hold each value at its position", func() {
			Expect(m.GetEach(nil, []string{"a", "b", "z"})).To(Equal([][]int{
				{1},
				{1, 2},
				nil,
			}))
		})

		It("Should return nil when no key holds any value", func() {
			Expect(m.GetEach(nil, []string{"y", "z"})).To(BeNil())
		})

		It("Should show staged changes only to their scope", func() {
			m.Stage(txn, 3, []string{"a"})
			m.StageDelete(txn, 1)
			each := MustSucceed(m.GetEach(txn, []string{"a", "b"}))
			Expect(each[0]).To(ConsistOf(3))
			Expect(each[1]).To(ConsistOf(2))
			Expect(m.GetEach(nil, []string{"a"})).To(Equal([][]int{{1}}))
		})

		It("Should return the load error", func() {
			failed := index.NewMulti[*scope, int, string](index.DefaultRetained)
			_, finish := failed.Populate()
			finish(errLoad)
			Expect(failed.GetEach(nil, []string{"a"})).Error().To(MatchError(errLoad))
		})
	})

	Describe("CommittingEach", func() {
		It(
			"Should return the keys that a scope in its commit maps to each value",
			func() {
				m.Stage(txn, 3, []string{"a"})
				Expect(m.CommittingEach([]string{"a", "b"})).To(BeNil())
				txn.committing = true
				Expect(
					m.CommittingEach([]string{"a", "b"}),
				).To(Equal([][]int{{3}, nil}))
			},
		)
	})

	Describe("Holding", func() {
		BeforeEach(func() { m.Stage(nil, 3, nil) })

		It("Should return the keys that hold values or none", func() {
			Expect(m.Holding(nil, true)).To(ConsistOf(1, 2))
			Expect(m.Holding(nil, false)).To(ConsistOf(3))
		})

		It("Should move a key between the two sets on a committed write", func() {
			m.Stage(nil, 1, nil)
			m.Stage(nil, 3, []string{"c"})
			Expect(m.Holding(nil, true)).To(ConsistOf(2, 3))
			Expect(m.Holding(nil, false)).To(ConsistOf(1))
		})

		It("Should drop a deleted key from both sets", func() {
			m.StageDelete(nil, 3)
			m.StageDelete(nil, 2)
			Expect(m.Holding(nil, true)).To(ConsistOf(1))
			Expect(m.Holding(nil, false)).To(BeEmpty())
		})

		It("Should show staged changes only to their scope", func() {
			m.Stage(txn, 1, nil)
			m.Stage(txn, 4, []string{"d"})
			m.StageDelete(txn, 3)
			Expect(m.Holding(txn, true)).To(ConsistOf(2, 4))
			Expect(m.Holding(txn, false)).To(ConsistOf(1))
			Expect(m.Holding(nil, false)).To(ConsistOf(3))
		})

		It("Should return the keys of a scope in its commit", func() {
			m.Stage(txn, 1, nil)
			m.Stage(txn, 4, []string{"d"})
			Expect(m.CommittingHolding(false)).To(BeEmpty())
			txn.committing = true
			Expect(m.CommittingHolding(false)).To(ConsistOf(1))
			Expect(m.CommittingHolding(true)).To(ConsistOf(4))
		})

		It("Should return the load error", func() {
			failed := index.NewMulti[*scope, int, string](index.DefaultRetained)
			_, finish := failed.Populate()
			finish(errLoad)
			Expect(failed.Holding(nil, false)).Error().To(MatchError(errLoad))
		})
	})

	Describe("A key that a scope stages with no value and that held nothing", func() {
		It("Should hold none only in its scope until the scope commits", func() {
			m.Stage(txn, 5, nil)
			Expect(m.Holding(txn, false)).To(ConsistOf(5))
			Expect(m.Holding(nil, false)).To(BeEmpty())
			Expect(m.Current(txn, 5, nil)).To(BeTrue())
			txn.end(true)
			Expect(m.Holding(nil, false)).To(ConsistOf(5))
		})

		It("Should be dropped when the scope does not commit", func() {
			m.Stage(txn, 5, nil)
			txn.end(false)
			Expect(m.Holding(nil, false)).To(BeEmpty())
			Expect(m.Holding(nil, true)).To(ConsistOf(1, 2))
		})

		It("Should hold the values that the scope stages for it later", func() {
			m.Stage(txn, 5, nil)
			m.Stage(txn, 5, []string{"e"})
			Expect(m.Holding(txn, false)).To(BeEmpty())
			txn.committing = true
			Expect(m.CommittingHolding(false)).To(BeEmpty())
			txn.end(true)
			Expect(m.Holding(nil, false)).To(BeEmpty())
			Expect(m.Get(nil, "e")).To(ConsistOf(5))
		})

		It("Should be gone when the scope deletes it later", func() {
			m.Stage(txn, 5, nil)
			m.StageDelete(txn, 5)
			Expect(m.Holding(txn, false)).To(BeEmpty())
			txn.committing = true
			Expect(m.CommittingHolding(false)).To(BeEmpty())
			txn.end(true)
			Expect(m.Holding(nil, false)).To(BeEmpty())
			Expect(m.Holding(nil, true)).To(ConsistOf(1, 2))
		})

		It("Should hold none when the scope staged values for it first", func() {
			m.Stage(txn, 5, []string{"e"})
			m.Stage(txn, 5, nil)
			txn.end(true)
			Expect(m.Holding(nil, false)).To(ConsistOf(5))
			Expect(m.Get(nil, "e")).To(BeEmpty())
		})

		It("Should be among the keys of a scope in its commit", func() {
			m.Stage(txn, 5, nil)
			Expect(m.CommittingHolding(false)).To(BeEmpty())
			txn.committing = true
			Expect(m.CommittingHolding(false)).To(ConsistOf(5))
		})

		It("Should be staged with no allocation", func() {
			txn.cleanups = make([]func(bool), 0, 1)
			key := 100
			stage := func() {
				key++
				m.Stage(txn, key, nil)
				for _, fn := range txn.cleanups {
					fn(false)
				}
				txn.cleanups = txn.cleanups[:0]
			}
			stage()
			Expect(testing.AllocsPerRun(100, stage)).To(BeZero())
		})
	})

	Describe("A key in none that a scope deletes", func() {
		BeforeEach(func() { m.Stage(nil, 7, nil) })

		It("Should hold none only outside its scope until the scope commits", func() {
			m.StageDelete(txn, 7)
			Expect(m.Holding(txn, false)).To(BeEmpty())
			Expect(m.Holding(nil, false)).To(ConsistOf(7))
			Expect(m.Current(txn, 7, nil)).To(BeFalse())
			txn.end(true)
			Expect(m.Holding(nil, false)).To(BeEmpty())
		})

		It("Should stay in none when the scope does not commit", func() {
			m.StageDelete(txn, 7)
			txn.end(false)
			Expect(m.Holding(nil, false)).To(ConsistOf(7))
		})

		It("Should hold none when the scope stages it with no value later", func() {
			m.StageDelete(txn, 7)
			m.Stage(txn, 7, nil)
			Expect(m.Holding(txn, false)).To(ConsistOf(7))
			txn.end(true)
			Expect(m.Holding(nil, false)).To(ConsistOf(7))
		})

		It("Should hold the values that the scope stages for it later", func() {
			m.StageDelete(txn, 7)
			m.Stage(txn, 7, []string{"g"})
			txn.end(true)
			Expect(m.Holding(nil, false)).To(BeEmpty())
			Expect(m.Get(nil, "g")).To(ConsistOf(7))
		})

		It("Should be deleted with no allocation", func() {
			Expect(allocsPerScope(txn, func() { m.StageDelete(txn, 7) })).To(BeZero())
		})
	})

	Describe("Empty", func() {
		var empty *index.Multi[*scope, int, string]
		BeforeEach(func() {
			empty = index.NewMulti[*scope, int, string](index.DefaultRetained)
			insert, finish := empty.Populate()
			insert(1, nil)
			finish(nil)
		})

		It("Should be true when no key holds a value", func() {
			Expect(empty.Empty(txn)).To(BeTrue())
			Expect(m.Empty(txn)).To(BeFalse())
		})

		It("Should be false for a scope that staged a value", func() {
			empty.Stage(txn, 2, []string{"a"})
			Expect(empty.Empty(txn)).To(BeFalse())
			Expect(empty.Empty(&scope{})).To(BeTrue())
		})

		It("Should be false for every scope while a staged value commits", func() {
			empty.Stage(txn, 2, []string{"a"})
			txn.committing = true
			Expect(empty.Empty(&scope{})).To(BeFalse())
		})

		It("Should be false once a staged value commits", func() {
			empty.Stage(txn, 2, []string{"a"})
			txn.end(true)
			Expect(empty.Empty(&scope{})).To(BeFalse())
		})

		It("Should see a holder that a scope in its commit staged, before and "+
			"after the commit", func() {
			m := index.NewMulti[*scope, int, string](index.DefaultRetained)
			_, finish := m.Populate()
			finish(nil)
			s := &scope{}
			m.Stage(s, 1, []string{"a"})
			s.committing = true
			Expect(m.Empty(nil)).To(BeFalse())
			s.end(true)
			Expect(m.Empty(nil)).To(BeFalse())
			Expect(m.Get(nil, "a")).To(ConsistOf(1))
		})

		It("Should be false before the bulk load finishes", func() {
			Expect(
				index.NewMulti[*scope, int, string](index.DefaultRetained).Empty(txn),
			).To(BeFalse())
		})
	})

	Describe("Changes of a scope", func() {
		It("Should allocate nothing for a scope that stages nothing", func() {
			values := []string{"a", "b"}
			var current bool
			Expect(allocsPerScope(txn, func() {
				current = m.Current(txn, 1, values)
			})).To(BeZero())
			Expect(current).To(BeTrue())
		})

		It("Should reuse its changes, allocating nothing to stage a delete", func() {
			Expect(allocsPerScope(txn, func() { m.StageDelete(txn, 2) })).To(BeZero())
		})

		It("Should allocate nothing to stage a new key with no value", func() {
			key := 100
			Expect(allocsPerScope(txn, func() {
				key++
				m.Stage(txn, key, nil)
			})).To(BeZero())
		})
	})

	Describe("HeldValues", func() {
		all := func(int) bool { return true }

		It("Should return the values that some key holds", func() {
			Expect(m.HeldValues(nil, []string{"a", "b", "c"}, all)).
				To(Equal(set.New("a", "b")))
		})

		It("Should show staged changes only to their scope", func() {
			m.Stage(txn, 1, []string{"c"})
			Expect(m.HeldValues(txn, []string{"a", "b", "c"}, all)).
				To(Equal(set.New("b", "c")))
			m.StageDelete(txn, 2)
			Expect(m.HeldValues(txn, []string{"a", "b", "c"}, all)).
				To(Equal(set.New("c")))
			Expect(m.HeldValues(nil, []string{"a", "b", "c"}, all)).
				To(Equal(set.New("a", "b")))
		})

		It("Should count only the keys that in accepts", func() {
			two := func(k int) bool { return k == 2 }
			Expect(m.HeldValues(nil, []string{"a", "b"}, two)).
				To(Equal(set.New("b")))
			m.Stage(txn, 2, []string{"c"})
			m.Stage(txn, 3, []string{"a"})
			Expect(m.HeldValues(txn, []string{"a", "b", "c"}, two)).
				To(Equal(set.New("c")))
		})

		It("Should return the load error", func() {
			failed := index.NewMulti[*scope, int, string](index.DefaultRetained)
			_, finish := failed.Populate()
			finish(errLoad)
			Expect(
				failed.HeldValues(nil, []string{"a"}, all),
			).Error().
				To(MatchError(errLoad))
		})
	})

	Describe("Values", func() {
		It("Should return every value that some key holds", func() {
			Expect(m.Values(nil)).To(Equal(set.New("a", "b")))
		})

		It("Should drop a value once no key holds it", func() {
			m.Stage(nil, 1, []string{"b"})
			Expect(m.Values(nil)).To(Equal(set.New("b")))
			m.StageDelete(nil, 2)
			Expect(m.Values(nil)).To(Equal(set.New("b")))
			m.StageDelete(nil, 1)
			Expect(m.Values(nil)).To(BeEmpty())
		})

		It("Should show staged changes only to their scope", func() {
			m.Stage(txn, 1, []string{"c"})
			Expect(m.Values(txn)).To(Equal(set.New("b", "c")))
			m.StageDelete(txn, 2)
			Expect(m.Values(txn)).To(Equal(set.New("c")))
			Expect(m.Values(nil)).To(Equal(set.New("a", "b")))
		})

		It("Should return the load error", func() {
			failed := index.NewMulti[*scope, int, string](index.DefaultRetained)
			_, finish := failed.Populate()
			finish(errLoad)
			Expect(failed.Values(nil)).Error().To(MatchError(errLoad))
		})
	})

	Describe("CommittingValue", func() {
		It("Should count only values in the committing scope", func() {
			m.Stage(txn, 3, []string{"c"})
			Expect(m.CommittingValue("c")).To(BeFalse())
			txn.committing = true
			Expect(m.CommittingValue("c")).To(BeTrue())
			Expect(m.CommittingValue("b")).To(BeFalse())
		})
	})

	Describe("CommittingValues", func() {
		It("Should return the values that a scope in its commit maps to a key", func() {
			m.Stage(txn, 3, []string{"c", "a"})
			Expect(m.CommittingValues()).To(BeNil())
			txn.committing = true
			Expect(m.CommittingValues()).To(ConsistOf("c", "a"))
		})
	})

	Describe("Held", func() {
		held := func(s *scope, key int) []string {
			GinkgoHelper()
			values, known := m.Held(s, key)
			Expect(known).To(BeTrue())
			return values
		}

		It("Should return the values a key holds", func() {
			Expect(held(nil, 1)).To(Equal([]string{"a", "b"}))
			Expect(held(nil, 9)).To(BeEmpty())
		})

		It("Should return the values that a scope staged", func() {
			m.Stage(txn, 1, []string{"c"})
			Expect(held(txn, 1)).To(Equal([]string{"c"}))
			Expect(held(nil, 1)).To(Equal([]string{"a", "b"}))
		})

		It("Should not know the values before the load finishes", func() {
			loading := index.NewMulti[*scope, int, string](index.DefaultRetained)
			_, finish := loading.Populate()
			_, known := loading.Held(nil, 1)
			Expect(known).To(BeFalse())
			finish(errLoad)
			_, known = loading.Held(nil, 1)
			Expect(known).To(BeFalse())
		})
	})

	Describe("Current", func() {
		It("Should report the values a key holds as current", func() {
			Expect(m.Current(nil, 1, []string{"a", "b"})).To(BeTrue())
			Expect(m.Current(nil, 1, []string{"a"})).To(BeFalse())
			Expect(m.Current(nil, 1, []string{"b", "a"})).To(BeFalse())
		})

		It("Should tell a key that holds none from a key it does not hold", func() {
			m.Stage(nil, 3, nil)
			Expect(m.Current(nil, 3, nil)).To(BeTrue())
			Expect(m.Current(nil, 9, nil)).To(BeFalse())
		})

		It("Should apply the changes that a scope staged", func() {
			m.Stage(txn, 1, []string{"c"})
			m.StageDelete(txn, 2)
			Expect(m.Current(txn, 1, []string{"c"})).To(BeTrue())
			Expect(m.Current(nil, 1, []string{"a", "b"})).To(BeTrue())
			Expect(m.Current(txn, 2, nil)).To(BeFalse())
		})

		It("Should report staged values over committed ones", func() {
			m.Stage(txn, 1, []string{"c"})
			Expect(m.Current(txn, 1, []string{"a", "b"})).To(BeFalse())
		})

		It("Should report nothing as current before the load finishes", func() {
			loading := index.NewMulti[*scope, int, string](index.DefaultRetained)
			_, finish := loading.Populate()
			Expect(loading.Current(nil, 1, nil)).To(BeFalse())
			finish(errLoad)
			Expect(loading.Current(nil, 1, nil)).To(BeFalse())
		})
	})
})
