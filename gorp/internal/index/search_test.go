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
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp/internal/index"
	"github.com/synnaxlabs/x/search"
	. "github.com/synnaxlabs/x/testutil"
)

// keys returns the keys that s matches for term under scope, closest match first.
func keys(s *index.Search[*scope, int], scope *scope, term string) []int {
	GinkgoHelper()
	return MustSucceed(s.Get(scope, search.Query[int]{Term: term})).Keys
}

var _ = Describe("Search", func() {
	var s *index.Search[*scope, int]
	BeforeEach(func() {
		s = index.NewSearch[*scope, int](index.DefaultRetained)
		insert, finish := s.Populate()
		insert(1, search.Text{Primary: []string{"pressure"}})
		insert(2, search.Text{Primary: []string{"pressure feed"}})
		insert(3, search.Text{Primary: []string{"valve"}})
		finish(nil)
	})

	Describe("Bulk load", func() {
		It("Should serve the loaded text, closest match first", func() {
			Expect(keys(s, nil, "pressure")).To(Equal([]int{1, 2}))
			Expect(keys(s, nil, "valve")).To(Equal([]int{3}))
			Expect(keys(s, nil, "missing")).To(BeEmpty())
		})

		It("Should block reads until the load finishes", func() {
			loading := index.NewSearch[*scope, int](index.DefaultRetained)
			insert, finish := loading.Populate()
			insert(1, search.Text{Primary: []string{"valve"}})
			read := make(chan []int)
			go func() { read <- keys(loading, nil, "valve") }()
			Consistently(read).ShouldNot(Receive())
			finish(nil)
			Eventually(read).Should(Receive(Equal([]int{1})))
		})

		It("Should return ctx.Err from Wait when ctx ends first", func(
			ctx SpecContext,
		) {
			loading := index.NewSearch[*scope, int](index.DefaultRetained)
			_, finish := loading.Populate()
			defer finish(nil)
			canceled, cancel := context.WithCancel(ctx)
			cancel()
			Expect(loading.Wait(canceled)).To(MatchError(context.Canceled))
		})

		It("Should return the load error from every read", func(ctx SpecContext) {
			failed := index.NewSearch[*scope, int](index.DefaultRetained)
			insert, finish := failed.Populate()
			insert(1, search.Text{Primary: []string{"valve"}})
			finish(errLoad)
			Expect(failed.Wait(ctx)).To(MatchError(errLoad))
			Expect(
				failed.Get(nil, search.Query[int]{Term: "valve"}),
			).Error().
				To(MatchError(errLoad))
		})
	})

	Describe("Committed writes", func() {
		It("Should replace the text of a key", func() {
			s.Stage(nil, 3, search.Text{Primary: []string{"pressure valve"}})
			Expect(keys(s, nil, "valve")).To(Equal([]int{3}))
			Expect(keys(s, nil, "pressure")).To(Equal([]int{1, 2, 3}))
		})

		It("Should keep the closest keys up to the limit", func() {
			Expect(
				MustSucceed(
					s.Get(nil, search.Query[int]{Term: "pressure", Limit: 1}),
				).Keys,
			).To(Equal([]int{1}))
		})

		It("Should remove a deleted key", func() {
			s.StageDelete(nil, 1)
			s.StageDelete(nil, 99)
			Expect(keys(s, nil, "pressure")).To(Equal([]int{2}))
		})
	})

	Describe("Secondary text", func() {
		It("Should rank staged secondary text below primary text, and keep it on "+
			"commit", func() {
			txn := &scope{}
			s.Stage(txn, 4, search.Text{
				Primary:   []string{"tank"},
				Secondary: []string{"valve"},
			})
			Expect(keys(s, txn, "valve")).To(Equal([]int{3, 4}))
			txn.end(true)
			Expect(keys(s, nil, "valve")).To(Equal([]int{3, 4}))
		})

		It("Should keep a committed full secondary match beside a staged full name "+
			"match", func() {
			committed := &scope{}
			s.Stage(committed, 4, search.Text{
				Primary:   []string{"tank"},
				Secondary: []string{"feed valve"},
			})
			committed.end(true)
			txn := &scope{}
			s.Stage(txn, 5, search.Text{Primary: []string{"valve feed"}})
			// One index holding both would keep the two entries that match both words.
			Expect(keys(s, txn, "valve feed")).To(Equal([]int{5, 4}))
			Expect(keys(s, nil, "valve feed")).To(Equal([]int{3, 2, 4}))
		})

		It("Should drop the secondary text of a key staged again without it", func() {
			txn := &scope{}
			s.Stage(txn, 4, search.Text{
				Primary:   []string{"tank"},
				Secondary: []string{"valve"},
			})
			s.Stage(txn, 4, search.Text{Primary: []string{"tank"}})
			Expect(keys(s, txn, "valve")).To(Equal([]int{3}))
			txn.end(true)
			Expect(keys(s, nil, "valve")).To(Equal([]int{3}))
		})
	})

	Describe("Staged writes", func() {
		var txn *scope
		BeforeEach(func() { txn = &scope{} })

		It("Should show staged changes only to their scope", func() {
			s.Stage(txn, 4, search.Text{Primary: []string{"pressure"}})
			s.StageDelete(txn, 1)
			Expect(keys(s, txn, "pressure")).To(Equal([]int{4, 2}))
			Expect(keys(s, &scope{}, "pressure")).To(Equal([]int{1, 2}))
			Expect(keys(s, nil, "pressure")).To(Equal([]int{1, 2}))
		})

		It("Should hide the committed text of a key the scope changed", func() {
			s.Stage(txn, 1, search.Text{Primary: []string{"valve"}})
			Expect(keys(s, txn, "pressure")).To(Equal([]int{2}))
			Expect(keys(s, txn, "valve")).To(Equal([]int{3, 1}))
		})

		It("Should match any word when only changed keys matched every word", func() {
			s.Stage(txn, 2, search.Text{Primary: []string{"valve"}})
			Expect(keys(s, nil, "pressure feed")).To(Equal([]int{2}))
			Expect(keys(s, txn, "pressure feed")).To(Equal([]int{1}))
		})

		It("Should rank staged and committed keys together", func() {
			s.Stage(txn, 4, search.Text{Primary: []string{"pressure inlet feed"}})
			s.Stage(txn, 5, search.Text{Primary: []string{"pressures"}})
			Expect(keys(s, txn, "pressure")).To(Equal([]int{1, 2, 4, 5}))
		})

		DescribeTable("Should keep the closest staged and committed keys",
			func(limit int, expected []int) {
				s.Stage(txn, 4, search.Text{Primary: []string{"pressure inlet feed"}})
				s.Stage(txn, 5, search.Text{Primary: []string{"pressures"}})
				Expect(
					MustSucceed(
						s.Get(txn, search.Query[int]{Term: "pressure", Limit: limit}),
					).Keys,
				).
					To(Equal(expected))
			},
			Entry("only committed keys", 2, []int{1, 2}),
			Entry("committed and staged keys", 3, []int{1, 2, 4}),
			Entry("every key", 0, []int{1, 2, 4, 5}),
		)

		It("Should order equal staged matches by when they were first staged", func() {
			expected := []int{3}
			for key := 20; key > 10; key-- {
				s.Stage(txn, key, search.Text{Primary: []string{"valve"}})
				expected = append(expected, key)
			}
			s.Stage(txn, 15, search.Text{Primary: []string{"valve"}})
			for range 5 {
				Expect(keys(s, txn, "valve")).To(Equal(expected))
			}
			txn.end(true)
			Expect(keys(s, nil, "valve")).To(Equal(expected))
		})

		It("Should keep the last staged change of a key", func() {
			s.Stage(txn, 4, search.Text{Primary: []string{"valve"}})
			s.StageDelete(txn, 4)
			Expect(keys(s, txn, "valve")).To(Equal([]int{3}))
			s.Stage(txn, 4, search.Text{Primary: []string{"valve"}})
			Expect(keys(s, txn, "valve")).To(Equal([]int{3, 4}))
		})

		It("Should stage a key with no text as matching nothing", func() {
			s.Stage(txn, 1, search.Text{})
			Expect(keys(s, txn, "pressure")).To(Equal([]int{2}))
			txn.end(true)
			Expect(keys(s, nil, "pressure")).To(Equal([]int{2}))
		})

		It("Should apply staged changes when the scope commits", func() {
			s.Stage(txn, 4, search.Text{Primary: []string{"valve"}})
			s.StageDelete(txn, 3)
			txn.end(true)
			Expect(keys(s, nil, "valve")).To(Equal([]int{4}))
		})

		It("Should drop staged changes when the scope does not commit", func() {
			s.Stage(txn, 4, search.Text{Primary: []string{"valve"}})
			s.StageDelete(txn, 3)
			txn.end(false)
			Expect(keys(s, nil, "valve")).To(Equal([]int{3}))
			Expect(keys(s, txn, "valve")).To(Equal([]int{3}))
		})

		It("Should apply changes against the zero scope at once", func() {
			s.Stage(nil, 4, search.Text{Primary: []string{"valve"}})
			s.StageDelete(nil, 3)
			Expect(keys(s, nil, "valve")).To(Equal([]int{4}))
		})
	})

	Describe("Tiers", func() {
		It("Should hold the full matches and the partial matches apart", func() {
			t := MustSucceed(s.Tiers(nil, "pressure feed"))
			Expect(t.Gate(0, nil)).To(Equal([]int{2}))
			Expect(t.Gate(0, func(k int) (bool, error) { return k != 2, nil })).
				To(Equal([]int{1}))
		})

		It("Should apply the staged changes of the scope", func() {
			txn := &scope{}
			s.Stage(txn, 2, search.Text{Primary: []string{"valve"}})
			s.Stage(txn, 4, search.Text{Primary: []string{"pressure feed line"}})
			t := MustSucceed(s.Tiers(txn, "pressure feed"))
			Expect(t.Gate(0, nil)).To(Equal([]int{4}))
			Expect(t.Gate(0, func(k int) (bool, error) { return k != 4, nil })).
				To(Equal([]int{1}))
			Expect(MustSucceed(s.Tiers(nil, "pressure feed")).Gate(0, nil)).
				To(Equal([]int{2}))
		})

		It("Should hold the staged changes of the scope as Tiers read them", func() {
			txn := &scope{}
			s.Stage(txn, 4, search.Text{Primary: []string{"valve"}})
			t := MustSucceed(s.Tiers(txn, "pressure feed"))
			s.Stage(txn, 1, search.Text{Primary: []string{"pressure feed"}})
			Expect(t.Gate(0, func(k int) (bool, error) { return k != 2, nil })).
				To(Equal([]int{1}))
		})

		It("Should return the load error", func() {
			failed := index.NewSearch[*scope, int](index.DefaultRetained)
			_, finish := failed.Populate()
			finish(errLoad)
			Expect(failed.Tiers(nil, "valve")).Error().To(MatchError(errLoad))
		})
	})
})
