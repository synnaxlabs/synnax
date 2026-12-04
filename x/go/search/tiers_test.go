// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package search_test

import (
	"math/rand/v2"
	"slices"
	"strconv"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/search"
	. "github.com/synnaxlabs/x/testutil"
)

// orderedIndex indexes each text under its position, counted from 1, so equal matches
// rank in that order.
func orderedIndex(texts ...string) *search.Index[string] {
	idx := search.New[string]()
	for i, text := range texts {
		idx.Set(strconv.Itoa(i+1), text)
	}
	return idx
}

// refuse returns a kept that refuses the given keys and records each key it checks.
func refuse(checked *[]string, keys ...string) func(string) (bool, error) {
	return func(k string) (bool, error) {
		*checked = append(*checked, k)
		return !slices.Contains(keys, k), nil
	}
}

var _ = Describe("Tiers", func() {
	// For "pump inlet", the full matches rank 1, 5, 6 and the partial matches rank 2,
	// 3, each by their count of words.
	var idx *search.Index[string]
	BeforeEach(func() {
		idx = orderedIndex(
			"pump inlet",
			"pump",
			"inlet valve",
			"tank",
			"pump inlet valve",
			"inlet pump tank gauge",
		)
	})

	Describe("Index.Match", func() {
		It("Should hold the full matches and the partial matches apart", func() {
			var checked []string
			t := idx.Match("pump inlet", nil)
			Expect(t.Gate(0, nil)).To(Equal([]string{"1", "5", "6"}))
			Expect(t.Gate(0, refuse(&checked, "1", "5", "6"))).
				To(Equal([]string{"2", "3"}))
		})

		It("Should leave out the keys that except refuses", func() {
			Expect(idx.Match("pump inlet", func(k string) bool {
				return k == "1" || k == "5" || k == "6"
			}).Gate(0, nil)).To(Equal([]string{"2", "3"}))
		})

		It("Should hold no matches for a term with no words", func() {
			Expect(idx.Match(" _ ", nil).Gate(0, nil)).To(BeEmpty())
		})

		It(
			"Should match the partial tier when Gate needs it after a full match",
			func() {
				var checked []string
				t := idx.Match("pump inlet", nil)
				idx.Set("7", "pump")
				idx.Delete("3")
				Expect(t.Gate(0, refuse(&checked, "1", "5", "6"))).
					To(Equal([]string{"2", "7"}))
			},
		)

		It(
			"Should keep in the partial tier a match that a write after Match makes full",
			func() {
				var checked []string
				t := idx.Match("pump inlet", nil)
				idx.Set("2", "pump inlet")
				Expect(t.Gate(0, refuse(&checked, "1", "5", "6"))).
					To(Equal([]string{"2", "3"}))
			},
		)

		It("Should keep in the partial tier a full match that reuses the id of a full "+
			"match of Match",
			func() {
				var checked []string
				t := idx.Match("pump inlet", nil)
				idx.Delete("1")
				idx.Set("8", "pump inlet")
				Expect(t.Gate(0, refuse(&checked, "1", "5", "6"))).
					To(Equal([]string{"8", "2", "3"}))
			},
		)

		It("Should keep the partial tier of Match when no entry matches every word",
			func() {
				t := idx.Match("pump valve tank", nil)
				idx.Set("7", "tank")
				Expect(t.Gate(0, nil)).To(Equal([]string{"5", "6", "2", "4", "1", "3"}))
			},
		)
	})

	Describe("Tiers.Gate", func() {
		It("Should check the full matches in rank order up to the first it keeps",
			func() {
				var checked []string
				Expect(idx.Match("pump inlet", nil).Gate(0, refuse(&checked, "1"))).
					To(Equal([]string{"5", "6"}))
				Expect(checked).To(Equal([]string{"1", "5"}))
			},
		)

		It("Should not check the partial matches", func() {
			var checked []string
			Expect(
				idx.Match("pump inlet", nil).Gate(0, refuse(&checked, "1", "5", "6")),
			).
				To(Equal([]string{"2", "3"}))
			Expect(checked).To(Equal([]string{"1", "5", "6"}))
		})

		DescribeTable(
			"Should return at most limit keys",
			func(refused []string, limit int, expected []string) {
				var checked []string
				Expect(idx.Match("pump inlet", nil).Gate(
					limit,
					refuse(&checked, refused...),
				)).To(Equal(expected))
			},
			Entry("of the full matches", nil, 2, []string{"1", "5"}),
			Entry(
				"counting unchecked full matches",
				[]string{"1"},
				2,
				[]string{"5", "6"},
			),
			Entry("of the partial matches", []string{"1", "5", "6"}, 1, []string{"2"}),
		)

		It("Should return the partial matches when there is no full match", func() {
			Expect(idx.Match("pump valve tank", nil).Gate(0, nil)).
				To(Equal([]string{"5", "6", "2", "4", "1", "3"}))
		})

		It("Should return the error of kept", func() {
			err := errors.New("kept failed")
			Expect(idx.Match("pump inlet", nil).Gate(0, func(string) (bool, error) {
				return false, err
			})).Error().To(MatchError(err))
		})
	})

	Describe("MergeTiers", func() {
		It("Should return the tiers of one index holding every entry", func() {
			a := newIndex(map[string]string{"a1": "pump", "a2": "pump inlet valve"})
			b := newIndex(map[string]string{"b1": "pump inlet", "b2": "inlet"})
			merged := search.MergeTiers(
				a.Match("pump inlet", nil),
				b.Match("pump inlet", nil),
			)
			var checked []string
			Expect(merged.Gate(0, nil)).To(Equal([]string{"b1", "a2"}))
			Expect(merged.Gate(0, refuse(&checked, "b1", "a2"))).
				To(Equal([]string{"a1", "b2"}))
		})

		It("Should merge a partial tier matched in Gate with one from Match", func() {
			a := newIndex(map[string]string{"a1": "pump", "a2": "pump inlet"})
			c := newIndex(map[string]string{"c1": "inlet"})
			merged := search.MergeTiers(
				a.Match("pump inlet", nil),
				c.Match("pump inlet", nil),
			)
			a.Set("a3", "pump")
			var checked []string
			Expect(merged.Gate(0, refuse(&checked, "a2"))).
				To(Equal([]string{"a1", "a3", "c1"}))
		})

		It("Should keep the order of tiers for equal matches", func() {
			a := newIndex(map[string]string{"a": "pump"})
			b := newIndex(map[string]string{"b": "pump"})
			Expect(MustSucceed(
				search.MergeTiers(b.Match("pump", nil), a.Match("pump", nil)).
					Gate(0, nil),
			)).To(Equal([]string{"b", "a"}))
		})

		It("Should hold no matches for no tiers", func() {
			Expect(search.MergeTiers[string]().Gate(0, nil)).To(BeEmpty())
		})
	})

	DescribeTable("Agreeing with Search and Merge",
		func(sequence uint64) {
			var (
				refuseEvery = func(int) (bool, error) { return false, nil }
				rng         = rand.New(rand.NewPCG(sequence, 0))
				one         = search.New[int]()
				split       = [3]*search.Index[int]{
					search.New[int](),
					search.New[int](),
					search.New[int](),
				}
			)
			for range 300 {
				key := rng.IntN(40)
				if rng.IntN(4) == 0 {
					one.Delete(key)
					split[key%3].Delete(key)
					continue
				}
				text := randomText(rng)
				one.Set(key, text)
				split[key%3].Set(key, text)
				out := rng.IntN(40)
				q := search.Query[int]{
					Term:   randomText(rng),
					Except: func(k int) bool { return k%5 == out%5 },
					Limit:  rng.IntN(4),
				}
				Expect(one.Match(q.Term, q.Except).Gate(q.Limit, nil)).
					To(Equal(one.Search(q).Keys))
				tiers := make([]search.Tiers[int], len(split))
				results := make([]search.Result[int], len(split))
				for i, s := range split {
					tiers[i], results[i] = s.Match(q.Term, q.Except), s.Search(q)
				}
				Expect(search.MergeTiers(tiers...).Gate(q.Limit, nil)).
					To(Equal(search.Merge(q.Limit, results...).Keys))
				Expect(search.MergeTiers(tiers...).Gate(0, refuseEvery)).To(ConsistOf(
					MustSucceed(one.Match(q.Term, q.Except).Gate(0, refuseEvery)),
				))
			}
		},
		Entry("sequence 1", uint64(1)),
		Entry("sequence 2", uint64(2)),
		Entry("sequence 3", uint64(3)),
		Entry("sequence 4", uint64(4)),
	)
})
