// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package index_test

import (
	"cmp"
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp/internal/index"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/testutil"
)

// engine is the method set that Lookup and Sorted share.
type engine interface {
	Populate() (insert func(int, string), finish func(error))
	Wait(ctx context.Context) error
	Stage(s *scope, key int, value string)
	StageDelete(s *scope, key int)
	Get(s *scope, values ...string) ([]int, error)
	Committing(values ...string) []int
}

// populated returns an index loaded with key 1 -> a, 2 -> a, and 3 -> b.
func populated(newEngine func() engine) engine {
	e := newEngine()
	insert, finish := e.Populate()
	insert(1, "a")
	insert(2, "a")
	insert(3, "b")
	finish(nil)
	return e
}

var errLoad = errors.New("load failed")

// singleValue runs a Multi through the engine specs, with one value for each key.
type singleValue struct {
	*index.Multi[*scope, int, string]
}

func (m singleValue) Populate() (func(int, string), func(error)) {
	insert, finish := m.Multi.Populate()
	return func(k int, v string) { insert(k, []string{v}) }, finish
}

func (m singleValue) Stage(s *scope, key int, value string) {
	m.Multi.Stage(s, key, []string{value})
}

// engines returns a constructor for each engine, keyed by engine name.
func engines() map[string]func() engine {
	return map[string]func() engine{
		"Lookup": func() engine {
			return index.NewLookup[*scope, int, string](index.DefaultRetained)
		},
		"Sorted": func() engine {
			return index.NewSorted[*scope, int, string](
				cmp.Compare[int],
				index.DefaultRetained,
			)
		},
		"Multi": func() engine {
			return singleValue{
				index.NewMulti[*scope, int, string](index.DefaultRetained),
			}
		},
	}
}

var _ = Describe("Index", func() {
	for name, newEngine := range engines() {
		Describe(name, func() {
			Describe("Bulk load", func() {
				It("Should serve the loaded mappings", func() {
					e := populated(newEngine)
					Expect(e.Get(nil, "a")).To(ConsistOf(1, 2))
					Expect(e.Get(nil, "a", "b")).To(ConsistOf(1, 2, 3))
					Expect(e.Get(nil, "missing")).To(BeEmpty())
				})

				It("Should block reads until the load finishes", func() {
					e := newEngine()
					insert, finish := e.Populate()
					insert(1, "a")
					read := make(chan []int)
					go func() { read <- MustSucceed(e.Get(nil, "a")) }()
					Consistently(read).ShouldNot(Receive())
					finish(nil)
					Eventually(read).Should(Receive(ConsistOf(1)))
				})

				It("Should return ctx.Err from Wait when ctx ends first", func(
					ctx SpecContext,
				) {
					e := newEngine()
					_, finish := e.Populate()
					defer finish(nil)
					canceled, cancel := context.WithCancel(ctx)
					cancel()
					Expect(e.Wait(canceled)).To(MatchError(context.Canceled))
				})

				It("Should return the load result from Wait after ctx ends", func(
					ctx SpecContext,
				) {
					e := newEngine()
					_, finish := e.Populate()
					finish(errLoad)
					canceled, cancel := context.WithCancel(ctx)
					cancel()
					for range 20 {
						Expect(e.Wait(canceled)).To(MatchError(errLoad))
					}
				})

				It(
					"Should return the load error from every read",
					func(ctx SpecContext) {
						e := newEngine()
						insert, finish := e.Populate()
						insert(1, "a")
						finish(errLoad)
						Expect(e.Wait(ctx)).To(MatchError(errLoad))
						Expect(e.Get(nil, "a")).Error().To(MatchError(errLoad))
					},
				)

				It("Should return an empty slice for no values", func() {
					e := newEngine()
					keys := MustSucceed(e.Get(nil))
					Expect(keys).To(BeEmpty())
					Expect(keys).ToNot(BeNil())
				})

				It("Should return the keys in the order of the values", func() {
					e := newEngine()
					insert, finish := e.Populate()
					for i, v := range []string{"a", "b", "c", "d", "e", "f"} {
						insert(i+1, v)
					}
					finish(nil)
					for range 20 {
						Expect(e.Get(nil, "f", "b", "d", "a", "b", "e", "c")).
							To(Equal([]int{6, 2, 4, 1, 5, 3}))
					}
				})

				It("Should delete a key that was set before the load", func() {
					e := newEngine()
					e.Stage(nil, 1, "a")
					insert, finish := e.Populate()
					insert(2, "b")
					finish(nil)
					Expect(e.Get(nil, "a")).To(ConsistOf(1))
					e.StageDelete(nil, 1)
					Expect(e.Get(nil, "a")).To(BeEmpty())
				})

				It("Should move a key that a scope committed before the load", func() {
					e := newEngine()
					s := &scope{}
					e.Stage(s, 1, "a")
					s.end(true)
					insert, finish := e.Populate()
					insert(2, "b")
					finish(nil)
					e.Stage(nil, 1, "c")
					Expect(e.Get(nil, "a")).To(BeEmpty())
					Expect(e.Get(nil, "c")).To(ConsistOf(1))
				})
			})

			Describe("Committed writes", func() {
				It("Should move a key to its new value", func() {
					e := populated(newEngine)
					e.Stage(nil, 1, "b")
					Expect(e.Get(nil, "a")).To(ConsistOf(2))
					Expect(e.Get(nil, "b")).To(ConsistOf(1, 3))
				})

				It("Should ignore a write of the current value", func() {
					e := populated(newEngine)
					e.Stage(nil, 1, "a")
					Expect(e.Get(nil, "a")).To(ConsistOf(1, 2))
				})

				It("Should remove a deleted key", func() {
					e := populated(newEngine)
					e.StageDelete(nil, 3)
					e.StageDelete(nil, 99)
					Expect(e.Get(nil, "b")).To(BeEmpty())
				})
			})

			Describe("Staged writes", func() {
				var (
					e   engine
					txn *scope
				)
				BeforeEach(func() {
					e = populated(newEngine)
					txn = &scope{}
				})

				It("Should show staged changes only to their scope", func() {
					e.Stage(txn, 4, "a")
					e.StageDelete(txn, 1)
					Expect(e.Get(txn, "a")).To(ConsistOf(2, 4))
					Expect(e.Get(&scope{}, "a")).To(ConsistOf(1, 2))
					Expect(e.Get(nil, "a")).To(ConsistOf(1, 2))
				})

				It("Should move a key to its staged value within the scope", func() {
					e.Stage(txn, 1, "b")
					Expect(e.Get(txn, "a")).To(ConsistOf(2))
					Expect(e.Get(txn, "b")).To(ConsistOf(1, 3))
				})

				It("Should keep the order of the values with staged changes", func() {
					e.Stage(txn, 4, "c")
					e.Stage(txn, 1, "b")
					e.StageDelete(txn, 2)
					e.Stage(txn, 5, "d")
					Expect(e.Get(txn, "d", "b", "a", "c")).To(Equal([]int{5, 3, 1, 4}))
				})

				It("Should keep the last staged change of a key", func() {
					e.Stage(txn, 4, "a")
					e.StageDelete(txn, 4)
					Expect(e.Get(txn, "a")).To(ConsistOf(1, 2))
					e.Stage(txn, 4, "b")
					Expect(e.Get(txn, "b")).To(ConsistOf(3, 4))
				})

				It("Should apply staged changes when the scope commits", func() {
					e.Stage(txn, 4, "a")
					e.StageDelete(txn, 3)
					txn.end(true)
					Expect(e.Get(nil, "a")).To(ConsistOf(1, 2, 4))
					Expect(e.Get(nil, "b")).To(BeEmpty())
				})

				It("Should drop staged changes when the scope does not commit", func() {
					e.Stage(txn, 4, "a")
					e.StageDelete(txn, 3)
					txn.end(false)
					Expect(e.Get(nil, "a")).To(ConsistOf(1, 2))
					Expect(e.Get(nil, "b")).To(ConsistOf(3))
					Expect(e.Get(txn, "a")).To(ConsistOf(1, 2))
				})

				It("Should apply changes against the zero scope at once", func() {
					e.Stage(nil, 4, "a")
					e.StageDelete(nil, 3)
					Expect(e.Get(nil, "a")).To(ConsistOf(1, 2, 4))
					Expect(e.Get(nil, "b")).To(BeEmpty())
				})

				It("Should return staged keys only while the scope commits", func() {
					e.Stage(txn, 4, "a")
					Expect(e.Committing("a")).To(BeEmpty())
					txn.committing = true
					Expect(e.Committing("a")).To(ConsistOf(4))
					Expect(e.Committing("b")).To(BeEmpty())
					Expect(e.Get(nil, "a")).To(ConsistOf(1, 2))
					txn.end(true)
					Expect(e.Committing("a")).To(BeEmpty())
					Expect(e.Get(nil, "a")).To(ConsistOf(1, 2, 4))
				})

				It("Should drop committing keys when the commit fails", func() {
					e.Stage(txn, 4, "a")
					txn.committing = true
					txn.end(false)
					Expect(e.Committing("a")).To(BeEmpty())
					Expect(e.Get(nil, "a")).To(ConsistOf(1, 2))
				})
			})
		})
	}

	Describe("Sorted walk", func() {
		var s *index.Sorted[*scope, int, int]
		type entry = index.Entry[int, int]
		keys := func(entries []entry) []int {
			out := make([]int, len(entries))
			for i, e := range entries {
				out[i] = e.Key
			}
			return out
		}
		BeforeEach(func() {
			s = index.NewSorted[*scope, int, int](
				cmp.Compare[int],
				index.DefaultRetained,
			)
			insert, finish := s.Populate()
			for _, k := range []int{5, 3, 1, 4, 2} {
				insert(k, k*10)
			}
			finish(nil)
		})

		It("Should walk in ascending value order", func() {
			Expect(keys(s.Walk(false, nil, 0, nil))).To(Equal([]int{1, 2, 3, 4, 5}))
		})

		It("Should walk in descending value order", func() {
			Expect(keys(s.Walk(true, nil, 0, nil))).To(Equal([]int{5, 4, 3, 2, 1}))
		})

		It("Should return the value of each entry", func() {
			Expect(s.Walk(false, nil, 2, nil)).To(Equal([]entry{
				{Key: 1, Value: 10},
				{Key: 2, Value: 20},
			}))
		})

		It("Should stop at the limit", func() {
			Expect(keys(s.Walk(false, nil, 2, nil))).To(Equal([]int{1, 2}))
			Expect(keys(s.Walk(true, nil, 2, nil))).To(Equal([]int{5, 4}))
		})

		It("Should return nil for a negative limit", func() {
			Expect(s.Walk(false, nil, -1, nil)).To(BeNil())
		})

		It("Should resume strictly past the cursor", func() {
			after := entry{Key: 2, Value: 20}
			Expect(keys(s.Walk(false, &after, 2, nil))).To(Equal([]int{3, 4}))
			Expect(keys(s.Walk(true, &after, 0, nil))).To(Equal([]int{1}))
		})

		It("Should resume past a cursor that names no entry", func() {
			after := entry{Key: 9, Value: 25}
			Expect(keys(s.Walk(false, &after, 0, nil))).To(Equal([]int{3, 4, 5}))
			Expect(keys(s.Walk(true, &after, 0, nil))).To(Equal([]int{2, 1}))
		})

		It("Should order entries with equal values by key", func() {
			s.Stage(nil, 7, 30)
			s.Stage(nil, 0, 30)
			Expect(
				keys(s.Walk(false, nil, 0, nil)),
			).To(Equal([]int{1, 2, 0, 3, 7, 4, 5}))
			Expect(
				keys(s.Walk(true, nil, 0, nil)),
			).To(Equal([]int{5, 4, 7, 3, 0, 2, 1}))
		})

		It("Should resume between entries with equal values", func() {
			s.Stage(nil, 7, 30)
			s.Stage(nil, 0, 30)
			after := entry{Key: 3, Value: 30}
			Expect(keys(s.Walk(false, &after, 0, nil))).To(Equal([]int{7, 4, 5}))
			Expect(keys(s.Walk(true, &after, 0, nil))).To(Equal([]int{0, 2, 1}))
		})

		It("Should keep value order through committed writes", func() {
			s.Stage(nil, 1, 35)
			s.Stage(nil, 6, 0)
			s.StageDelete(nil, 4)
			Expect(keys(s.Walk(false, nil, 0, nil))).To(Equal([]int{6, 2, 3, 1, 5}))
		})

		It("Should remove the moved entry among equal values", func() {
			s.Stage(nil, 7, 30)
			s.Stage(nil, 0, 30)
			s.Stage(nil, 3, 45)
			s.StageDelete(nil, 7)
			Expect(keys(s.Walk(false, nil, 0, nil))).To(Equal([]int{1, 2, 0, 4, 3, 5}))
		})

		It("Should not see staged changes", func() {
			txn := &scope{}
			s.Stage(txn, 6, 0)
			s.StageDelete(txn, 1)
			Expect(keys(s.Walk(false, nil, 0, nil))).To(Equal([]int{1, 2, 3, 4, 5}))
			txn.end(true)
			Expect(keys(s.Walk(false, nil, 0, nil))).To(Equal([]int{6, 2, 3, 4, 5}))
		})

		It("Should return nil when the load failed", func() {
			failed := index.NewSorted[*scope, int, int](
				cmp.Compare[int],
				index.DefaultRetained,
			)
			insert, finish := failed.Populate()
			insert(2, 20)
			insert(1, 10)
			finish(errLoad)
			Expect(failed.Walk(false, nil, 0, nil)).To(BeNil())
			Expect(failed.Order([]int{1, 2}, false, nil)).To(BeNil())
		})

		It("Should return nil for an empty index", func() {
			empty := index.NewSorted[*scope, int, int](
				cmp.Compare[int],
				index.DefaultRetained,
			)
			_, finish := empty.Populate()
			finish(nil)
			Expect(empty.Walk(false, nil, 0, nil)).To(BeNil())
		})

		It("Should skip the keys that in rejects", func() {
			odd := func(k int) bool { return k%2 == 1 }
			Expect(keys(s.Walk(false, nil, 2, odd))).To(Equal([]int{1, 3}))
			Expect(keys(s.Walk(true, nil, 0, odd))).To(Equal([]int{5, 3, 1}))
		})

		Describe("Range", func() {
			inclusive := func(v int) *index.Bound[int] { return &index.Bound[int]{Value: v} }
			exclusive := func(v int) *index.Bound[int] {
				return &index.Bound[int]{Value: v, Exclusive: true}
			}

			DescribeTable(
				"Should return the keys between the bounds",
				func(lower, upper *index.Bound[int], expected []int) {
					Expect(s.Range(nil, lower, upper)).To(ConsistOf(expected))
					Expect(s.Count(lower, upper)).To(Equal(len(expected)))
					Expect(s.Keep(nil, []int{6, 5, 4, 3, 2, 1}, lower, upper)).
						To(ConsistOf(expected))
				},
				Entry("an inclusive range", inclusive(20), inclusive(40),
					[]int{2, 3, 4}),
				Entry("an exclusive range", exclusive(20), exclusive(40), []int{3}),
				Entry("an open lower end", nil, inclusive(20), []int{1, 2}),
				Entry("an open upper end", exclusive(40), nil, []int{5}),
				Entry("an empty range", inclusive(40), inclusive(20), []int{}),
			)

			DescribeTable(
				"InRange should report whether a value lies between the bounds",
				func(value int, lower, upper *index.Bound[int], expected bool) {
					Expect(index.InRange(value, lower, upper)).To(Equal(expected))
				},
				Entry("an inclusive lower end", 20, inclusive(20), nil, true),
				Entry("an exclusive lower end", 20, exclusive(20), nil, false),
				Entry("an inclusive upper end", 40, nil, inclusive(40), true),
				Entry("an exclusive upper end", 40, nil, exclusive(40), false),
				Entry("a value below the range", 10, inclusive(20), inclusive(40),
					false),
				Entry("a value above the range", 50, inclusive(20), inclusive(40),
					false),
				Entry("no bounds", 7, nil, nil, true),
			)

			It("Should apply the changes of its scope", func() {
				txn := &scope{}
				s.Stage(txn, 1, 35)
				s.Stage(txn, 6, 60)
				s.StageDelete(txn, 3)
				Expect(s.Range(txn, inclusive(20), nil)).To(ConsistOf(1, 2, 4, 5, 6))
				Expect(s.Range(nil, inclusive(20), nil)).To(ConsistOf(2, 3, 4, 5))
				Expect(s.Keep(txn, []int{1, 2, 3, 6, 7}, inclusive(20), nil)).
					To(ConsistOf(1, 2, 6))
			})

			It("Should return the keys of a scope in its commit", func() {
				txn := &scope{}
				s.Stage(txn, 1, 35)
				s.Stage(txn, 6, 60)
				Expect(s.CommittingRange(inclusive(30), inclusive(40))).
					To(BeEmpty())
				txn.committing = true
				Expect(s.CommittingRange(inclusive(30), inclusive(40))).
					To(ConsistOf(1))
				Expect(s.Keep(nil, []int{1, 2, 3}, inclusive(30), inclusive(40))).
					To(ConsistOf(1, 3))
			})

			It("Should return the load error", func() {
				failed := index.NewSorted[*scope, int, int](
					cmp.Compare[int],
					index.DefaultRetained,
				)
				_, finish := failed.Populate()
				finish(errLoad)
				Expect(failed.Range(nil, nil, nil)).Error().To(MatchError(errLoad))
			})
		})

		It("Should count the committed entries", func() {
			txn := &scope{}
			s.Stage(txn, 6, 60)
			s.StageDelete(nil, 1)
			Expect(s.Len()).To(Equal(4))
		})

		Describe("Order", func() {
			It("Should order the given keys as a walk does", func() {
				s.Stage(nil, 0, 30)
				Expect(keys(s.Order([]int{5, 0, 1, 3}, false, nil))).
					To(Equal([]int{1, 0, 3, 5}))
				Expect(keys(s.Order([]int{5, 0, 1, 3}, true, nil))).
					To(Equal([]int{5, 3, 0, 1}))
			})

			It("Should drop keys that the index does not hold", func() {
				Expect(keys(s.Order([]int{9, 2, 8}, false, nil))).To(Equal([]int{2}))
			})

			It("Should start strictly past the cursor", func() {
				s.Stage(nil, 0, 30)
				after := entry{Key: 0, Value: 30}
				Expect(keys(s.Order([]int{5, 0, 1, 3}, false, &after))).
					To(Equal([]int{3, 5}))
				Expect(keys(s.Order([]int{5, 0, 1, 3}, true, &after))).
					To(Equal([]int{1}))
			})
		})
	})

	DescribeTable(
		"AnyOf",
		func(count, value int, expected bool) {
			values := make([]int, count)
			for i := range values {
				values[i] = i
			}
			Expect(index.AnyOf(values)(value)).To(Equal(expected))
		},
		Entry("a few values holding the value", 3, 2, true),
		Entry("a few values missing the value", 3, 3, false),
		Entry("many values holding the value", 100, 99, true),
		Entry("many values missing the value", 100, 100, false),
		Entry("no values", 0, 0, false),
	)
})
