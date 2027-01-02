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
	"strconv"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/x/search"
)

func newIndex(texts map[string]string) *search.Index[string] {
	idx := search.New[string]()
	for key, text := range texts {
		idx.Set(key, text)
	}
	return idx
}

// describedTexts holds a name that matches "pump inlet", two names that match one word
// each, and a name with a description that matches both words.
var describedTexts = map[string]search.Text{
	"named": {Primary: []string{"pump inlet"}},
	"pump":  {Primary: []string{"pump"}},
	"inlet": {Primary: []string{"inlet"}},
	"described": {
		Primary:   []string{"zz"},
		Secondary: []string{"inlet pump"},
	},
}

// splitDescribed returns one index that holds every entry of describedTexts, one that
// holds only "named", and one that holds the rest.
func splitDescribed() (one, named, rest *search.Index[string]) {
	one, named, rest = search.New[string](), search.New[string](), search.New[string]()
	for key, text := range describedTexts {
		one.SetText(key, text)
		if key == "named" {
			named.SetText(key, text)
		} else {
			rest.SetText(key, text)
		}
	}
	return one, named, rest
}

var _ = Describe("Result", func() {
	Describe("Merge", func() {
		It("Should rank the keys of every result together", func() {
			a := newIndex(map[string]string{"a1": "pressure", "a2": "pressures"})
			b := newIndex(map[string]string{"b1": "pressure feed", "b2": "pressur"})
			merged := search.Merge(
				0,
				a.Search(search.Query[string]{Term: "pressure"}),
				b.Search(search.Query[string]{Term: "pressure"}),
			)
			Expect(merged.Keys).To(Equal([]string{"a1", "b1", "a2", "b2"}))
		})

		It(
			"Should keep only the keys that match every word when any result has them",
			func() {
				a := newIndex(map[string]string{"a1": "my blob"})
				b := newIndex(map[string]string{"b1": "blob tree"})
				Expect(
					search.Merge(
						0,
						a.Search(search.Query[string]{Term: "blob tree"}),
						b.Search(search.Query[string]{Term: "blob tree"}),
					).Keys,
				).
					To(Equal([]string{"b1"}))
			},
		)

		It(
			"Should keep the keys that match any word when no result matches every word",
			func() {
				a := newIndex(map[string]string{"a1": "my blob"})
				b := newIndex(map[string]string{"b1": "your tree"})
				Expect(
					search.Merge(
						0,
						a.Search(search.Query[string]{Term: "blob tree"}),
						b.Search(search.Query[string]{Term: "blob tree"}),
					).Keys,
				).
					To(ConsistOf("a1", "b1"))
			},
		)

		It("Should keep the order of results for equal matches", func() {
			a := newIndex(map[string]string{"a1": "valve"})
			b := newIndex(map[string]string{"b1": "valve"})
			Expect(
				search.Merge(
					0,
					b.Search(search.Query[string]{Term: "valve"}),
					a.Search(search.Query[string]{Term: "valve"}),
				).Keys,
			).
				To(Equal([]string{"b1", "a1"}))
		})

		It("Should return a result that merges again", func() {
			a := newIndex(map[string]string{"a1": "pressure feed"})
			b := newIndex(map[string]string{"b1": "pressure"})
			c := newIndex(map[string]string{"c1": "pressures"})
			ab := search.Merge(
				0,
				a.Search(search.Query[string]{Term: "pressure"}),
				b.Search(search.Query[string]{Term: "pressure"}),
			)
			Expect(
				search.Merge(
					0,
					c.Search(search.Query[string]{Term: "pressure"}),
					ab,
				).Keys,
			).
				To(Equal([]string{"b1", "a1", "c1"}))
		})

		It("Should return no keys for no results", func() {
			Expect(search.Merge[string](0).Keys).To(BeEmpty())
		})
	})

	DescribeTable("Should keep the closest matches up to the limit",
		func(limit int, expected []string) {
			a := newIndex(map[string]string{"a1": "pressure", "a2": "pressures"})
			b := newIndex(map[string]string{"b1": "pressure feed", "b2": "pressur"})
			Expect(
				search.Merge(
					limit,
					a.Search(search.Query[string]{Term: "pressure"}),
					b.Search(search.Query[string]{Term: "pressure"}),
				).Keys,
			).To(Equal(expected))
		},
		Entry("fewer than every match", 3, []string{"a1", "b1", "a2"}),
		Entry("more than every match", 10, []string{"a1", "b1", "a2", "b2"}),
		Entry("every match", 0, []string{"a1", "b1", "a2", "b2"}),
	)

	DescribeTable("Should keep a full secondary match of a result that has no full "+
		"name match, as one index holding every entry does",
		func(limit int, expected []string) {
			one, named, rest := splitDescribed()
			q := search.Query[string]{Term: "pump inlet", Limit: limit}
			Expect(one.Search(q).Keys).To(Equal(expected))
			Expect(
				search.Merge(limit, named.Search(q), rest.Search(q)).Keys,
			).To(Equal(expected))
			Expect(
				search.Merge(limit, rest.Search(q), named.Search(q)).Keys,
			).To(Equal(expected))
		},
		Entry("every match", 0, []string{"named", "described"}),
		Entry("a limit of 1", 1, []string{"named"}),
		Entry("a limit that two name matches fill", 2, []string{"named", "described"}),
	)

	It("Should keep the full secondary matches of results that merge again", func() {
		one, named, _ := splitDescribed()
		pump, other := search.New[string](), search.New[string]()
		for key, text := range describedTexts {
			if key == "pump" {
				pump.SetText(key, text)
			} else if key != "named" {
				other.SetText(key, text)
			}
		}
		q := search.Query[string]{Term: "pump inlet", Limit: 2}
		Expect(
			search.Merge(
				2,
				named.Search(q),
				search.Merge(2, pump.Search(q), other.Search(q)),
			).Keys,
		).To(Equal(one.Search(q).Keys))
	})

	It("Should keep the rank of each match a limited search kept", func() {
		a := newIndex(map[string]string{
			"a": "pressure", "b": "pressure feed", "c": "pressures",
		})
		other := newIndex(map[string]string{"d": "pressure inlet feed"})
		Expect(
			search.Merge(
				0,
				a.Search(search.Query[string]{Term: "pressure", Limit: 2}),
				other.Search(search.Query[string]{Term: "pressure"}),
			).Keys,
		).
			To(Equal([]string{"a", "b", "d"}))
	})

	Describe("Join", func() {
		names := newIndex(map[string]string{
			"named": "daq ain2", "partial": "daq", "none": "pressure",
		})
		join := func(q search.Query[string], texts map[string]string) []string {
			return names.Search(q).
				Join(q, newIndex(texts).Search(search.Query[string]{Term: q.Term})).
				Keys
		}
		q := search.Query[string]{Term: "daq ain2"}

		It("Should add the full matches of the other text and drop the partial ones",
			func() {
				Expect(join(q, map[string]string{"none": "daq left ain2"})).
					To(Equal([]string{"named", "none"}))
			},
		)

		It("Should hold a key that both match once, at its rank in the first", func() {
			Expect(join(q, map[string]string{
				"named": "daq left slot ain2", "none": "daq left ain2",
			})).To(Equal([]string{"named", "none"}))
		})

		It("Should leave the matches alone when the other text has no full match",
			func() {
				Expect(names.Search(search.Query[string]{Term: "daq port"}).Join(
					search.Query[string]{Term: "daq port"},
					newIndex(map[string]string{"none": "daq left"}).
						Search(search.Query[string]{Term: "daq port"}),
				).Keys).To(ConsistOf("named", "partial"))
			},
		)

		It("Should keep the closest matches within the limit", func() {
			Expect(join(
				search.Query[string]{Term: "daq ain2", Limit: 2},
				map[string]string{"x": "daq left ain2", "y": "daq left slot ain2"},
			)).To(Equal([]string{"named", "x"}))
		})

		It("Should leave out the keys that Except refuses", func() {
			except := func(k string) bool { return k != "partial" }
			Expect(join(
				search.Query[string]{Term: "daq ain2", Except: except},
				map[string]string{"none": "daq left ain2"},
			)).To(Equal([]string{"partial"}))
		})
	})

	Describe("MapKeys", func() {
		It("Should replace each key and keep the rank of each", func() {
			a := search.New[int]()
			a.Set(1, "pressure feed")
			a.Set(2, "pressure")
			b := newIndex(map[string]string{"1.5": "pressures"})
			mapped := search.MapKeys(
				a.Search(search.Query[int]{Term: "pressure"}),
				strconv.Itoa,
			)
			Expect(mapped.Keys).To(Equal([]string{"2", "1"}))
			Expect(
				search.Merge(
					0,
					b.Search(search.Query[string]{Term: "pressure"}),
					mapped,
				).Keys,
			).
				To(Equal([]string{"2", "1", "1.5"}))
		})

		It("Should keep the full secondary matches of a result", func() {
			one, named, rest := splitDescribed()
			q := search.Query[string]{Term: "pump inlet", Limit: 2}
			mark := func(key string) string { return key + "!" }
			Expect(
				search.Merge(
					2,
					search.MapKeys(named.Search(q), mark),
					search.MapKeys(rest.Search(q), mark),
				).Keys,
			).To(Equal(search.MapKeys(one.Search(q), mark).Keys))
		})
	})
})
