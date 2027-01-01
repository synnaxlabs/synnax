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
	"fmt"
	"math/rand/v2"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/x/search"
)

var _ = Describe("Check: weighted search", func() {
	Describe("A term that matches no secondary text", func() {
		text := func(rng *rand.Rand, pieces []string) string {
			words := make([]string, 1+rng.IntN(3))
			for i := range words {
				var w strings.Builder
				for range 1 + rng.IntN(4) {
					w.WriteString(pieces[rng.IntN(len(pieces))])
				}
				words[i] = w.String()
			}
			return strings.Join(words, " ")
		}
		primary := []string{"a", "b", "c", "é"}
		secondary := []string{"x", "y", "z", "Σ"}
		states := make([]TableEntry, 0, 32)
		for state := range 32 {
			states = append(states, Entry(fmt.Sprintf("state %d", state), int64(state)))
		}
		DescribeTable("Should give what an index with no secondary text gives",
			func(state int64) {
				rng := rand.New(rand.NewPCG(uint64(state), 1))
				plain, weighted := search.New[int](), search.New[int]()
				weighted.SetText(-1, search.Text{
					Primary:   []string{"q"},
					Secondary: []string{"zzz"},
				})
				plain.Set(-1, "q")
				for range 300 {
					key := rng.IntN(40)
					if rng.IntN(5) == 0 {
						plain.Delete(key)
						weighted.Delete(key)
						continue
					}
					name := text(rng, primary)
					var description []string
					if rng.IntN(2) == 0 {
						description = []string{text(rng, secondary)}
					}
					plain.Set(key, name)
					weighted.SetText(
						key,
						search.Text{Primary: []string{name}, Secondary: description},
					)
					q := search.Query[int]{Term: text(rng, primary)}
					if rng.IntN(3) == 0 {
						q.Limit = 1 + rng.IntN(5)
					}
					if rng.IntN(3) == 0 {
						odd := rng.IntN(2)
						q.Except = func(k int) bool { return k%2 == odd }
					}
					Expect(weighted.Search(q).Keys).To(
						Equal(plain.Search(q).Keys),
						"term %q",
						q.Term,
					)
				}
			},
			states,
		)
	})
})
