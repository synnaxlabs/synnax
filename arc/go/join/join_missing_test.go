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

var _ = Describe("Output.Missing", func() {
	It("Should name an input whose samples all follow the stamp", func() {
		j := newJoin(2, 0, 0)
		Expect(j.Push(1, values(5), stamps(0, 5))).To(Succeed())
		Expect(j.Push(0, values(1), stamps(0, 1))).To(Succeed())
		var out join.Output
		j.Next(telem.TimeStampMax, &out)
		Expect(out.Missing).To(Equal([]int{1}))
	})

	It("Should not name an input that stopped long before the stamp", func() {
		j := newJoin(2, 0, 0)
		Expect(j.Push(1, values(0, 1, 2), stamps(0, 0, 1, 2))).To(Succeed())
		Expect(j.Push(0, values(1), stamps(0, 86_400))).To(Succeed())
		var out join.Output
		j.Next(telem.TimeStampMax, &out)
		Expect(out.Missing).To(BeEmpty())
	})

	It("Should name each input once over many stamps, in the order found", func() {
		j := newJoin(3, 0, 0)
		Expect(j.Push(1, values(2), stamps(0, 2))).To(Succeed())
		Expect(j.Push(2, values(30), stamps(0, 30))).To(Succeed())
		Expect(j.Push(0, values(1, 2, 3), stamps(0, 1, 2, 3))).To(Succeed())
		var out join.Output
		j.Next(telem.TimeStampMax, &out)
		Expect(out.Missing).To(Equal([]int{1, 2}))
	})

	It("Should keep the inputs of earlier calls to Next until Reset", func() {
		j := newJoin(2, 0, 0)
		Expect(j.Push(1, values(5), stamps(0, 5))).To(Succeed())
		Expect(j.Push(0, values(1), stamps(0, 1))).To(Succeed())
		var out join.Output
		j.Next(secs(1), &out)
		Expect(j.Push(0, values(6), stamps(1, 6))).To(Succeed())
		j.Next(secs(6), &out)
		Expect(out.Missing).To(Equal([]int{1}))
		out.Reset()
		Expect(out.Missing).To(BeEmpty())
	})

	It("Should name no input for a primary stamp before From", func() {
		j := newJoin(2, 0, secs(10))
		Expect(j.Push(1, values(5), stamps(0, 5))).To(Succeed())
		Expect(j.Push(0, values(1), stamps(0, 1))).To(Succeed())
		var out join.Output
		j.Next(telem.TimeStampMax, &out)
		Expect(out.Missing).To(BeEmpty())
	})
})
