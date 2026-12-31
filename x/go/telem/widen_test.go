// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package telem_test

import (
	"encoding/json"
	"os"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// widenCase is one pair of the widening vectors that the TypeScript and Python
// implementations share.
type widenCase struct {
	A       telem.DataType `json:"a"`
	B       telem.DataType `json:"b"`
	Widened telem.DataType `json:"widened"`
	Error   bool           `json:"error"`
}

func widenCases() []widenCase {
	GinkgoHelper()
	var vectors struct {
		Cases []widenCase `json:"cases"`
	}
	raw := MustSucceed(os.ReadFile("../../testdata/telem/widen.json"))
	Expect(json.Unmarshal(raw, &vectors)).To(Succeed())
	return vectors.Cases
}

var _ = Describe("Widen", func() {
	cases := widenCases()

	It("Should hold every pair of data types", func() {
		Expect(cases).To(HaveLen(289))
	})

	entries := make([]TableEntry, len(cases))
	for i, c := range cases {
		entries[i] = Entry(string(c.A)+" and "+string(c.B), c)
	}
	DescribeTable("Should widen a pair of data types as the vectors say",
		func(c widenCase) {
			if c.Error {
				Expect(telem.Widen(c.A, c.B)).Error().To(MatchError(
					"cannot widen " + string(c.A) + " and " + string(c.B) +
						" into one data type",
				))
				return
			}
			Expect(telem.Widen(c.A, c.B)).To(Equal(c.Widened))
		},
		entries,
	)
})
