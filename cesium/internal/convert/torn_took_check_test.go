// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package convert_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Check: a torn start after more unused samples than one taken stamp",
	func() {
		DescribeTable(
			"Should not move the start of a torn last record past one stamp when the "+
				"unused samples before it took more stamps than one",
			func(tear int, text bool) {
				r := tornRoot{
					index: []record{{10, 81, 0, 8}},
					// Two unused samples lie between the records, so by the order of
					// the
					// writes the first sample of the second record takes stamp 50, not
					// the 40 that one taken sample gives.
					data:   []record{{10, 21, 0, 2}, {30, 71, 4, 4}},
					stamps: every(10, 80),
					values: every(10, 80),
					text:   text,
				}
				moved, n := r.torn(2, 1, tear)
				Expect(moved.convert()).To(Equal(upTo(0, n+2)))
			},
			Entry("torn after 10 bytes, fixed", 10, false),
			Entry("torn after 12 bytes, fixed", 12, false),
			Entry("torn after 14 bytes, fixed", 14, false),
			Entry("torn after 16 bytes, fixed", 16, false),
			Entry("torn after 18 bytes, fixed", 18, false),
			Entry("torn after 20 bytes, fixed", 20, false),
			Entry("torn after 10 bytes, text", 10, true),
			Entry("torn after 14 bytes, text", 14, true),
			Entry("torn after 20 bytes, text", 20, true),
		)
	})
