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
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/x/search"
)

var _ = Describe("Check: secondary text", func() {
	Describe("A name match and a description-only match", func() {
		DescribeTable("Should keep the name match first",
			func(description string) {
				idx := search.New[int]()
				idx.SetText(1, search.Text{Primary: []string{"pump"}})
				idx.SetText(
					2,
					search.Text{
						Primary:   []string{"zz"},
						Secondary: []string{description},
					},
				)
				// 1 matches "pump" by its name. 2 matches no word by its name.
				Expect(idx.Search(search.Query[int]{Term: "pump inlet"}).Keys).
					To(Equal([]int{1, 2}))
			},
			Entry("when the description holds every word", "inlet pump"),
			Entry("when the description holds a word within one edit", "inlat pump"),
		)
	})
})
