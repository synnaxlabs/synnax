// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package stride_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer"
	"github.com/synnaxlabs/synnax/pkg/service/framer/internal/stride"
	"github.com/synnaxlabs/x/telem"
)

var _ = Describe("Check: the count over a lead that comes back", func() {
	// The lead a gives three outputs, then b three, then a goes on in the stretch that
	// it had, as after a stop.
	It("Should keep each second output, values and time, in one frame or in many",
		func() {
			parts := []stretch{
				{at: telem.NewAlignment(5, 0), values: []int64{0, 1, 2}},
				{at: telem.NewAlignment(9, 0), values: []int64{3, 4, 5}},
				{at: telem.NewAlignment(5, 3), values: []int64{6, 7, 8}},
			}
			together := add(add(framer.Frame{}, k, own, parts), own, 0, parts)
			together = stride.New(2).Sample(together)
			Expect(kept(together, k)).To(Equal(every(0, 8)))
			Expect(kept(together, own)).To(Equal(every(0, 8)))

			s := stride.New(2)
			values, times := make([]int64, 0, 9), make([]int64, 0, 9)
			for _, p := range parts {
				one := []stretch{p}
				fr := s.Sample(add(add(framer.Frame{}, k, own, one), own, 0, one))
				values = append(values, kept(fr, k)...)
				times = append(times, kept(fr, own)...)
			}
			Expect(values).To(Equal(every(0, 8)))
			Expect(times).To(Equal(every(0, 8)))
		})
})
