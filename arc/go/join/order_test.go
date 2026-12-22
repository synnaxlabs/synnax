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
	"fmt"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/join"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = DescribeTable("Order of the first frames", func(order []int) {
	j := MustSucceed(join.New(join.Config{Inputs: floatInputs(2), Live: true}))
	offset, sent, newest := []int{0, 7}, []int{0, 0}, telem.TimeStamp(0)
	for _, i := range order {
		at := telem.TimeStamp(20*sent[i]+offset[i]) * ms
		sent[i]++
		Expect(j.Push(i, values(float64(sent[i])),
			rawStamps(telem.Alignment(sent[i]), at))).To(Succeed())
		if i == 0 {
			newest = at
		}
		var out join.Output
		j.Next(newest, &out)
		got, _ := samples(out)
		fmt.Printf("ORDER input %d at %d ms: outputs %v missing %v\n",
			i, at/ms, got, out.Missing)
	}
},
	Entry("A", []int{0, 0, 0, 1, 1, 1, 0}),
	Entry("B", []int{0, 1, 0, 0, 1, 1, 0}),
)
