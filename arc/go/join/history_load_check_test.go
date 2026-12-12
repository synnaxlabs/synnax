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
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Check: Load in a history join", func() {
	DescribeTable(
		"Should refuse a load of an input after its first push, and keep the input as "+
			"it was",
		func(loadedAt float64) {
			j := newJoin(2, 0, 18*telem.SecondTS)
			Expect(j.Push(1, values(19), stamps(0, 19))).To(Succeed())
			Expect(j.Load(1, values(loadedAt), stamps(1, loadedAt))).
				To(MatchError(validate.ErrValidation))
			Expect(j.Push(1, values(19.2), stamps(1, 19.2))).To(Succeed())
		},
		Entry("with stamps after the pushed ones", 19.5),
		Entry("with stamps before the pushed ones", 17.0),
	)

	It("Should refuse a load of the primary after its first push, and give the pushed "+
		"stamps their output", func() {
		j := newJoin(2, 0, 18*telem.SecondTS)
		Expect(j.Push(1, values(17, 18, 19, 20), stamps(0, 17, 18, 19, 20))).
			To(Succeed())
		Expect(j.Push(0, values(0, 1), stamps(0, 18, 19))).To(Succeed())
		Expect(j.Load(0, values(2), stamps(2, 19.5))).
			To(MatchError(validate.ErrValidation))
		var out join.Output
		j.Next(20*telem.SecondTS, &out)
		got, _ := samples(out)
		Expect(got).To(Equal([]sample{
			{18, 0, []float64{0, 18}},
			{19, 1, []float64{1, 19}},
		}))
	})
})
