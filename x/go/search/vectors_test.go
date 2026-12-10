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
	"encoding/json/v2"
	"os"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/x/search"
	. "github.com/synnaxlabs/x/testutil"
)

// The vectors are shared with the rule that marks matched words in Lyra, so a result
// shows the words that made it match.
const vectorsPath = "../../testdata/search/vectors.json"

type vector struct {
	Name  string  `json:"name"`
	Text  string  `json:"text"`
	Term  string  `json:"term"`
	Match *string `json:"match"`
}

var _ = Describe("Match vectors", func() {
	var file struct {
		Cases []vector `json:"cases"`
	}
	Expect(json.Unmarshal(MustSucceed(os.ReadFile(vectorsPath)), &file)).To(Succeed())
	for _, v := range file.Cases {
		It("Should match "+v.Name, func() {
			idx := search.New[int]()
			idx.Set(1, v.Text)
			keys := idx.Search(search.Query[int]{Term: v.Term}).Keys
			if v.Match == nil {
				Expect(keys).To(BeEmpty())
			} else {
				Expect(keys).To(Equal([]int{1}))
			}
		})
	}
})
