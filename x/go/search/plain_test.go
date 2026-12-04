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
	"strconv"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/x/search"
)

var _ = Describe("Plain index", func() {
	DescribeTable("Should allocate as much for a search whatever the count of entries",
		func(text func(i int) search.Text) {
			allocs := func(n int) float64 {
				idx := search.New[int]()
				for i := range n {
					idx.SetText(i, text(i))
				}
				q := search.Query[int]{Term: "node 1", Limit: 3}
				return testing.AllocsPerRun(20, func() { idx.Search(q) })
			}
			Expect(allocs(3_000)).To(Equal(allocs(30)))
		},
		Entry("with no secondary text", func(i int) search.Text {
			return search.Text{Primary: []string{"node " + strconv.Itoa(i)}}
		}),
		Entry("with secondary text", func(i int) search.Text {
			return search.Text{
				Primary:   []string{"node " + strconv.Itoa(i)},
				Secondary: []string{"pump " + strconv.Itoa(i)},
			}
		}),
	)
})
