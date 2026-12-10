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
	"encoding/json/v2"
	"os"
	"slices"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/join"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// The hold vectors are shared with Pluto, which holds an XY plot's x by the same rule.
const holdVectorsPath = "../../../x/testdata/hold/vectors.json"

type holdSamples struct {
	Values  []float64 `json:"values"`
	Seconds []float64 `json:"seconds"`
}

type holdVector struct {
	Name string      `json:"name"`
	X    holdSamples `json:"x"`
	// Back holds the samples of x before its first sample, which only fill its hold
	// limit and held sample.
	Back holdSamples `json:"back"`
	Y    []float64   `json:"y"`
	// Held is the value that each stamp of y holds, or nil for no output.
	Held []*float64 `json:"held"`
}

var _ = Describe("Hold vectors", func() {
	var file struct {
		Cases []holdVector `json:"cases"`
	}
	Expect(json.Unmarshal(MustSucceed(os.ReadFile(holdVectorsPath)), &file)).
		To(Succeed())
	for _, v := range file.Cases {
		It("Should "+v.Name, func() {
			// With a look-back, output starts at y's first stamp, so the look-back
			// comes before From, as the samples before a calculation's start do.
			from := telem.TimeStamp(0)
			if len(v.Back.Seconds) > 0 {
				from = telem.TimeStamp(v.Y[0] * float64(telem.Second))
			}
			j := newJoin(2, 0, from)
			index := make([]float64, len(v.Y))
			for k := range index {
				index[k] = float64(k)
			}
			x := slices.Concat(v.Back.Values, v.X.Values)
			xSeconds := slices.Concat(v.Back.Seconds, v.X.Seconds)
			Expect(j.Push(0, values(index...), stamps(0, v.Y...))).To(Succeed())
			Expect(j.Push(1, values(x...), stamps(0, xSeconds...))).To(Succeed())
			var out join.Output
			j.Next(telem.TimeStampMax, &out)
			got, _ := samples(out)
			held := make([]*float64, len(v.Y))
			for _, s := range got {
				held[s.alignment] = &s.values[1]
			}
			Expect(held).To(Equal(v.Held))
		})
	}
})
