// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v0_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	v0 "github.com/synnaxlabs/x/telem/versions/v0"
)

var _ = Describe("Size", func() {
	Describe("Gigabytes", func() {
		It("Should return the correct number of gigabytes", func() {
			s := v0.Gigabyte + v0.Megabyte + v0.Kilobyte + 42*v0.Byte
			Expect(s.Gigabytes()).To(Equal(1.001001042))
		})
	})

	DescribeTable("String", func(s v0.Size, expected string) {
		Expect(s.String()).To(Equal(expected))
	},
		Entry("nothing", v0.Size(0), "0 B"),
		Entry("bytes", 999*v0.Byte, "999 B"),
		Entry("a whole unit", v0.Kilobyte, "1 KB"),
		Entry("one decimal", 1540*v0.Kilobyte, "1.5 MB"),
		Entry("three digits, with no decimal", 268_400*v0.Megabyte, "268 GB"),
		Entry("a value just below three digits", 99_949*v0.Kilobyte, "99.9 MB"),
		Entry("a value that rounds to three digits", 99_950*v0.Kilobyte, "100 MB"),
		Entry("a value just below the next unit", 999_499*v0.Byte, "999 KB"),
		Entry("a value that rounds to the next unit", 999_500*v0.Byte, "1 MB"),
		Entry("the largest unit", 2500*v0.Terabyte, "2500 TB"),
		Entry("a negative size", -1540*v0.Kilobyte, "-1.5 MB"),
	)
})
