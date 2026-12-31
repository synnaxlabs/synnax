// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package join_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/join"
	"github.com/synnaxlabs/x/telem"
)

var _ = Describe("Check: holds across From", func() {
	It(
		"Should hold the newest sample at each stamp across From, and give none before it",
		func() {
			// Input 1 has samples each second for 17 s before From, then at From and
			// 0.1 s
			// later. The primary has stamps on both sides of From, and one a day later.
			from := 100.0
			seconds := make([]float64, 0, 19)
			vals := make([]float64, 0, 19)
			for k := range 17 {
				seconds = append(seconds, from-17+float64(k))
				vals = append(vals, float64(k-17))
			}
			seconds = append(seconds, from, from+0.1)
			vals = append(vals, 100, 101)
			j := newJoin(2, 0, telem.TimeStamp(from*float64(telem.Second)))
			Expect(j.Push(
				0,
				values(0, 1, 2, 3),
				stamps(0, from-0.5, from+0.05, from+1.1, from+86_400),
			)).To(Succeed())
			Expect(j.Push(1, values(vals...), stamps(0, seconds...))).To(Succeed())
			var out join.Output
			j.Next(telem.TimeStampMax, &out)
			got, _ := samples(out)
			Expect(got).To(Equal([]sample{
				{from + 0.05, 1, []float64{1, 100}},
				{from + 1.1, 2, []float64{2, 101}},
				{from + 86_400, 3, []float64{3, 101}},
			}))
		},
	)
})
