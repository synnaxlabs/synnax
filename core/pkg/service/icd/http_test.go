// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package icd_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("HTTP checks", func() {
	refused := func(err error, message string) {
		GinkgoHelper()
		Expect(err).To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring(message)),
		))
	}

	Describe("CheckHTTPPath", func() {
		DescribeTable("Should accept a path with no query, fragment, or whitespace",
			func(path string) { Expect(icd.CheckHTTPPath(path)).To(Succeed()) },
			Entry("an empty path", ""),
			Entry("a path", "/api/v1/data"),
			Entry("a path with a path parameter", "/units/{unit}/status"),
			Entry("an encoded space", "/a%20b"),
		)

		DescribeTable("Should refuse a path with a query, a fragment, or whitespace",
			func(path string) {
				refused(
					icd.CheckHTTPPath(path),
					"path must not hold a query, a fragment, or whitespace",
				)
			},
			Entry("a query", "/data?units=si"),
			Entry("a fragment", "/data#top"),
			Entry("a space", "/a b"),
			Entry("a line break", "/a\nb"),
		)
	})

	Describe("CheckHeaderName", func() {
		DescribeTable("Should accept a token",
			func(name string) { Expect(icd.CheckHeaderName(name)).To(Succeed()) },
			Entry("a name", "Accept"),
			Entry("a name with marks", "X-Api_Key.v1"),
		)

		DescribeTable("Should refuse a name that is not a token",
			func(name string) {
				refused(
					icd.CheckHeaderName(name),
					`must be a token, with no spaces or separators`,
				)
			},
			Entry("an empty name", ""),
			Entry("a space", "X Key"),
			Entry("a separator", "X:Key"),
		)
	})

	Describe("CheckHeaderValue", func() {
		DescribeTable("Should accept a value with no control character but a space "+
			"or a tab",
			func(value string) { Expect(icd.CheckHeaderValue(value)).To(Succeed()) },
			Entry("an empty value", ""),
			Entry("a space and a tab", "a b\tc"),
		)

		DescribeTable("Should refuse a value with a control character",
			func(value string) {
				refused(
					icd.CheckHeaderValue(value),
					"header value must not hold a control character other than a "+
						"space or a tab",
				)
			},
			Entry("a line break", "a\r\nb"),
			Entry("a null", "a\x00b"),
		)
	})
})
