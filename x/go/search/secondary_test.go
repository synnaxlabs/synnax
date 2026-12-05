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
	"cmp"
	"fmt"
	"maps"
	"math/rand/v2"
	"slices"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/x/search"
)

// weightedOracle searches by brute force. Per word, an entry scores its best match over
// the primary tokens (100, 10, 1) and the secondary tokens (10, 1, 0); a fuzzy
// secondary match still counts; ties break on the count of primary tokens. When the
// primary tokens of some entry match every word, it keeps the entries that match every
// word with either text, and otherwise every entry that matches a word.
type weightedOracle map[int][2][]string

func (o weightedOracle) set(key int, primary, secondary string) {
	p := oracleTokens(primary)
	var s []string
	for _, tok := range oracleTokens(secondary) {
		if !slices.Contains(p, tok) {
			s = append(s, tok)
		}
	}
	if len(p)+len(s) == 0 {
		delete(o, key)
		return
	}
	o[key] = [2][]string{p, s}
}

// match returns the score of key for words, how many words key matches, and how many
// its primary tokens match.
func (o weightedOracle) match(key int, words []string) (score, matched, named int) {
	for _, w := range words {
		best, hit, primary := 0, false, false
		for _, tok := range o[key][0] {
			if wt := weight(w, tok); wt > 0 {
				best, hit, primary = max(best, wt), true, true
			}
		}
		for _, tok := range o[key][1] {
			if wt := weight(w, tok); wt > 0 {
				best, hit = max(best, wt/10), true
			}
		}
		if hit {
			score, matched = score+best, matched+1
		}
		if primary {
			named++
		}
	}
	return score, matched, named
}

func (o weightedOracle) search(term string) []int {
	words := oracleWords(term)
	var full, some []int
	gated := false
	for key := range o {
		_, matched, named := o.match(key, words)
		if matched == 0 {
			continue
		}
		some = append(some, key)
		if matched == len(words) {
			full = append(full, key)
		}
		gated = gated || named == len(words)
	}
	if gated {
		return full
	}
	return some
}

// expectRanked asserts that keys are exactly what the oracle keeps for term, in an
// order the oracle accepts.
func (o weightedOracle) expectRanked(keys []int, term string) {
	GinkgoHelper()
	Expect(keys).To(ConsistOf(o.search(term)), "term %q", term)
	words := oracleWords(term)
	for i := 1; i < len(keys); i++ {
		prev, _, _ := o.match(keys[i-1], words)
		next, _, _ := o.match(keys[i], words)
		Expect(cmp.Or(
			cmp.Compare(next, prev),
			cmp.Compare(len(o[keys[i-1]][0]), len(o[keys[i]][0])),
		)).To(
			BeNumerically("<=", 0),
			"term %q ranks %d %v (score %d) before %d %v (score %d)",
			term, keys[i-1], o[keys[i-1]], prev, keys[i], o[keys[i]], next,
		)
	}
}

var _ = Describe("Secondary text", func() {
	var idx *search.Index[int]
	BeforeEach(func() { idx = search.New[int]() })
	find := func(term string) []int {
		return idx.Search(search.Query[int]{Term: term}).Keys
	}

	It("Should rank a name prefix match above a description-only prefix match",
		func() {
			idx.SetText(
				1,
				search.Text{
					Primary:   []string{"pt"},
					Secondary: []string{"pressure at the inlet"},
				},
			)
			idx.SetText(
				2,
				search.Text{
					Primary:   []string{"pressurizer"},
					Secondary: []string{"pressure loop heater"},
				},
			)
			// 2 matches "press" by a prefix of its name, 1 only by its description.
			Expect(find("press")).To(Equal([]int{2, 1}))
		})

	It("Should keep the name matches when an entry matches every word only with its "+
		"secondary text", func() {
		idx.SetText(1, search.Text{Primary: []string{"pump"}})
		idx.SetText(
			2,
			search.Text{Primary: []string{"zz"}, Secondary: []string{"inlet pump"}},
		)
		// No name matches both words, so the entries that match one word stay.
		Expect(find("pump inlet")).To(Equal([]int{1, 2}))
		Expect(find("pump inlat")).To(Equal([]int{1, 2}))
	})

	It("Should count a word as a name match when the secondary text matches it "+
		"closer than the name does", func() {
		idx.SetText(
			1,
			search.Text{
				Primary:   []string{"pumping inlet"},
				Secondary: []string{"pump"},
			},
		)
		idx.SetText(2, search.Text{Primary: []string{"pump"}})
		// The name of 1 matches "pump" by a prefix, so it matches both words.
		Expect(find("pump inlet")).To(Equal([]int{1}))
	})

	It("Should score a primary prefix match as a primary prefix when a secondary "+
		"token is also a prefix of the word", func() {
		idx.SetText(1, search.Text{Primary: []string{"temperature"}})
		idx.SetText(
			2,
			search.Text{
				Primary:   []string{"tempest"},
				Secondary: []string{"temperature"},
			},
		)
		idx.SetText(3, search.Text{Primary: []string{"tempest"}})
		// All three match "temp" by a primary prefix and hold one primary token.
		Expect(find("temp")).To(Equal([]int{1, 2, 3}))
	})

	It("Should score a primary fuzzy match as a primary fuzzy match when a "+
		"secondary token is also within one edit of the word", func() {
		idx.SetText(1, search.Text{Primary: []string{"tans"}})
		idx.SetText(
			2,
			search.Text{Primary: []string{"tanx"}, Secondary: []string{"tans"}},
		)
		idx.SetText(3, search.Text{Primary: []string{"tanx"}})
		// All three match "tank" within one edit of a primary token.
		Expect(find("tank")).To(Equal([]int{1, 2, 3}))
	})

	states := make([]TableEntry, 0, 32)
	for state := range 32 {
		states = append(states, Entry(fmt.Sprintf("state %d", state), int64(state)))
	}
	DescribeTable("Agreeing with a brute-force weighted search",
		func(state int64) {
			var (
				rng   = rand.New(rand.NewPCG(uint64(state), 0))
				o     = weightedOracle{}
				split = [2]*search.Index[int]{search.New[int](), search.New[int]()}
			)
			for range 400 {
				key := rng.IntN(40)
				if rng.IntN(4) == 0 {
					idx.Delete(key)
					split[key%2].Delete(key)
					delete(o, key)
					continue
				}
				primary, secondary := randomText(rng), ""
				if rng.IntN(2) == 0 {
					secondary = randomText(rng)
				}
				text := search.Text{
					Primary:   []string{primary},
					Secondary: []string{secondary},
				}
				idx.SetText(key, text)
				split[key%2].SetText(key, text)
				o.set(key, primary, secondary)
				term := randomText(rng)
				unlimited := find(term)
				o.expectRanked(unlimited, term)
				n := 1 + rng.IntN(4)
				Expect(
					idx.Search(search.Query[int]{Term: term, Limit: n}).Keys,
				).To(Equal(unlimited[:min(n, len(unlimited))]))
				merged := search.Merge(
					0,
					split[0].Search(search.Query[int]{Term: term}),
					split[1].Search(search.Query[int]{Term: term}),
				)
				o.expectRanked(merged.Keys, term)
				Expect(
					search.Merge(
						n,
						split[0].Search(search.Query[int]{Term: term, Limit: n}),
						split[1].Search(search.Query[int]{Term: term, Limit: n}),
					).Keys,
				).To(Equal(merged.Keys[:min(n, len(merged.Keys))]))
				except := rng.IntN(40)
				without := maps.Clone(o)
				delete(without, except)
				without.expectRanked(
					idx.Search(search.Query[int]{
						Term:   term,
						Except: func(k int) bool { return k == except },
					}).Keys,
					term,
				)
			}
		},
		states,
	)
})
