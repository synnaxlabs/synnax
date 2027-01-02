// Copyright 2027 Synnax Labs, Inc.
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
	"github.com/synnaxlabs/x/set"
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

		DescribeTable(
			"Should match the partial tier when Gate needs it after a full match",
			func(write func(), expected []string) {
				var checked []string
				t := idx.Match("pump inlet", nil)
				write()
				Expect(t.Gate(0, refuse(&checked, "1", "5", "6"))).To(Equal(expected))
			},
			Entry("a new partial match and a deleted one", func() {
				idx.Set("7", "pump")
				idx.Delete("3")
			}, []string{"2", "7"}),
			Entry("a partial match that a write makes full", func() {
				idx.Set("2", "pump inlet")
			}, []string{"2", "3"}),
			Entry("a new full match in the id of a deleted full match", func() {
				idx.Delete("1")
				idx.Set("8", "pump inlet")
			}, []string{"8", "2", "3"}),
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

	Describe("Join", func() {
		const term = "daq ain2"
		more := func(texts map[string]string) search.Result[string] {
			return newIndex(texts).Search(search.Query[string]{Term: term})
		}

		It("Should gate the full matches of both texts together", func() {
			tiers := newIndex(map[string]string{"named": "daq ain2", "partial": "daq"}).
				Match(term, nil).
				Join(more(map[string]string{"used": "daq left ain2"}))
			Expect(tiers.Gate(0, nil)).To(Equal([]string{"named", "used"}))
		})

		It("Should return the partial matches when kept refuses every full match",
			func() {
				var checked []string
				Expect(
					newIndex(map[string]string{"named": "daq ain2", "partial": "daq"}).
						Match(term, nil).
						Join(more(map[string]string{"used": "daq left ain2"})).
						Gate(0, refuse(&checked, "named", "used")),
				).
					To(Equal([]string{"partial"}))
				Expect(checked).To(Equal([]string{"named", "used"}))
			},
		)

		It(
			"Should count a full match of secondary text as primary when the other text "+
				"matches it in full",
			func() {
				idx := search.New[string]()
				idx.SetText("described", search.Text{
					Primary: []string{"valve"}, Secondary: []string{"daq ain2"},
				})
				idx.SetText("partial", search.Text{Primary: []string{"daq"}})
				tiers := idx.Match(term, nil)
				Expect(tiers.Gate(0, nil)).To(Equal([]string{"partial", "described"}))
				Expect(tiers.
					Join(more(map[string]string{"described": "daq left ain2"})).
					Gate(0, nil)).To(Equal([]string{"described"}))
			},
		)

		It(
			"Should return the same tiers when the other text has no full match",
			func() {
				Expect(newIndex(map[string]string{"partial": "daq"}).
					Match(term, nil).
					Join(more(map[string]string{"used": "ain2"})).
					Gate(0, nil)).To(Equal([]string{"partial"}))
			},
		)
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

	Describe("An index with secondary text", func() {
		// For "pump inlet", the full matches rank a, b, c, d: a and b match through
		// their secondary text alone, c and d through their primary text within one
		// edit of each word. "pump" and "valve" match only "pump".
		var weighted *search.Index[string]
		BeforeEach(func() {
			weighted = search.New[string]()
			weighted.SetText("a", search.Text{
				Primary:   []string{"aa"},
				Secondary: []string{"pump inlet"},
			})
			weighted.SetText("b", search.Text{
				Primary:   []string{"bb cc"},
				Secondary: []string{"pump inlet"},
			})
			weighted.SetText("c", search.Text{Primary: []string{"pumq inlat"}})
			weighted.SetText("d", search.Text{Primary: []string{"pumq inlat ee"}})
			weighted.SetText("pump", search.Text{Primary: []string{"pump"}})
			weighted.SetText("valve", search.Text{
				Primary:   []string{"valve"},
				Secondary: []string{"pump"},
			})
		})

		It("Should keep an accepted full match that ranks above the first accepted "+
			"full match of primary text", func() {
			var checked []string
			Expect(weighted.Match("pump inlet", nil).Gate(0, refuse(&checked, "b"))).
				To(Equal([]string{"a", "c", "d"}))
			Expect(checked).To(Equal([]string{"a", "b", "c"}))
		})

		It("Should return what Search returns without the full matches of primary "+
			"text that kept refuses", func() {
			var checked []string
			expected := weighted.Search(search.Query[string]{
				Term:   "pump inlet",
				Except: func(k string) bool { return k == "c" || k == "d" },
			}).Keys
			Expect(expected).To(Equal([]string{"pump", "a", "b", "valve"}))
			Expect(
				weighted.Match("pump inlet", nil).Gate(0, refuse(&checked, "c", "d")),
			).
				To(Equal(expected))
			Expect(checked).To(Equal([]string{"a", "b", "c", "d"}))
		})

		It("Should read the other matches at Match when no full match of primary "+
			"text exists", func() {
			t := weighted.Match("pump inlet", func(k string) bool {
				return k == "c" || k == "d"
			})
			weighted.SetText("pumps", search.Text{Primary: []string{"pump"}})
			Expect(t.Gate(0, nil)).To(Equal([]string{"pump", "a", "b", "valve"}))
		})

		It("Should leave out a refused full match when no full match of primary "+
			"text exists", func() {
			var checked []string
			t := weighted.Match("pump inlet", func(k string) bool {
				return k == "c" || k == "d"
			})
			Expect(t.Gate(0, refuse(&checked, "a"))).
				To(Equal([]string{"pump", "b", "valve"}))
			Expect(checked).To(Equal([]string{"a", "b"}))
		})

		It("Should merge with the tiers of an index with no secondary text as Merge "+
			"does", func() {
			plain := newIndex(map[string]string{"named": "pump inlet"})
			q := search.Query[string]{Term: "pump inlet", Except: func(k string) bool {
				return k == "c" || k == "d"
			}}
			expected := search.Merge(0, plain.Search(q), weighted.Search(q)).Keys
			Expect(expected).To(Equal([]string{"named", "a", "b"}))
			Expect(search.MergeTiers(
				plain.Match(q.Term, q.Except),
				weighted.Match(q.Term, q.Except),
			).Gate(0, nil)).To(Equal(expected))
		})
	})

	DescribeTable("Agreeing with Search and Merge with secondary text",
		func(sequence uint64) {
			var (
				rng   = rand.New(rand.NewPCG(sequence, 1))
				one   = search.New[int]()
				split = [3]*search.Index[int]{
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
				// The first index holds no secondary text, so it merges with indexes
				// that do.
				text := search.Text{Primary: []string{randomText(rng)}}
				if key%3 != 0 && rng.IntN(2) == 0 {
					text.Secondary = []string{randomText(rng)}
				}
				one.SetText(key, text)
				split[key%3].SetText(key, text)
				out, refused := rng.IntN(5), rng.IntN(3)
				except := func(k int) bool { return k%5 == out }
				q := search.Query[int]{Term: randomText(rng), Except: except}
				q.Limit = rng.IntN(4)
				// kept refuses a third of the keys, and records the ones it checked and
				// refused. The full matches after the stop stay unchecked, so only
				// those leave the result.
				checkedOut := set.New[int]()
				kept := func(k int) (bool, error) {
					if k%3 != refused {
						return true, nil
					}
					checkedOut.Add(k)
					return false, nil
				}
				without := search.Query[int]{
					Term:   q.Term,
					Limit:  q.Limit,
					Except: func(k int) bool { return except(k) || checkedOut.Contains(k) },
				}
				Expect(one.Match(q.Term, q.Except).Gate(q.Limit, nil)).
					To(Equal(one.Search(q).Keys))
				Expect(one.Match(q.Term, q.Except).Gate(q.Limit, kept)).
					To(Equal(one.Search(without).Keys))
				tiers := make([]search.Tiers[int], len(split))
				results := make([]search.Result[int], len(split))
				for i, s := range split {
					tiers[i], results[i] = s.Match(q.Term, q.Except), s.Search(q)
				}
				Expect(search.MergeTiers(tiers...).Gate(q.Limit, nil)).
					To(Equal(search.Merge(q.Limit, results...).Keys))
				clear(checkedOut)
				gated := MustSucceed(search.MergeTiers(tiers...).Gate(q.Limit, kept))
				for i, s := range split {
					results[i] = s.Search(without)
				}
				Expect(gated).To(Equal(search.Merge(q.Limit, results...).Keys))
			}
		},
		Entry("sequence 1", uint64(1)),
		Entry("sequence 2", uint64(2)),
		Entry("sequence 3", uint64(3)),
		Entry("sequence 4", uint64(4)),
	)
})
