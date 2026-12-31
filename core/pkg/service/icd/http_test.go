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
	"strings"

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

	Describe("CheckPathValue", func() {
		DescribeTable("Should accept a value that is not a dot segment",
			func(value string) { Expect(icd.CheckPathValue(value)).To(Succeed()) },
			Entry("a name", "pump-1"),
			Entry("three dots", "..."),
			Entry("a dot in a name", "v1.2"),
		)

		DescribeTable("Should refuse a dot segment",
			func(value string) {
				refused(
					icd.CheckPathValue(value),
					"path parameter value \""+value+"\" is a dot segment, which the "+
						"path drops",
				)
			},
			Entry("one dot", "."),
			Entry("two dots", ".."),
		)
	})

	Describe("CheckHTTPNames", func() {
		parameter := func(name string, l icd.HTTPParameterLocation) icd.HTTPParameter {
			return icd.HTTPParameter{Name: name, Location: l}
		}
		header := icd.HTTPParameterLocationHeader
		query := icd.HTTPParameterLocationQuery
		path := icd.HTTPParameterLocationPath

		It("Should find no problem in names that each location holds once", func() {
			Expect(icd.CheckHTTPNames(icd.HTTPRequest{
				Path: "/units/{unit}",
				Parameters: []icd.HTTPParameter{
					parameter("unit", path),
					parameter("unit", query),
					parameter("Unit", header),
					parameter("", header),
					parameter("", header),
				},
			})).To(BeEmpty())
		})

		It("Should find no problem in a repeated query parameter", func() {
			Expect(icd.CheckHTTPNames(icd.HTTPRequest{
				Parameters: []icd.HTTPParameter{
					parameter("webId", query),
					parameter("time", query),
					parameter("webId", query),
				},
			})).To(BeEmpty())
		})

		DescribeTable("Should find each problem of the names at its path",
			func(r icd.HTTPRequest, at, message string) {
				problems := icd.CheckHTTPNames(r)
				Expect(problems).To(HaveLen(1))
				Expect(strings.Join(problems[0].Path, ".")).To(Equal(at))
				refused(problems[0].Err, message)
			},
			Entry(
				"a name that an earlier parameter of its location holds",
				icd.HTTPRequest{Parameters: []icd.HTTPParameter{
					parameter("X-A", header),
					parameter("X-A", header),
				}},
				"parameters.1.name",
				`duplicate header "X-A"`,
			),
			Entry(
				"a path parameter that the path does not hold",
				icd.HTTPRequest{
					Path:       "/units",
					Parameters: []icd.HTTPParameter{parameter("unit", path)},
				},
				"parameters.0.name",
				"the path does not hold {unit}",
			),
			Entry(
				"a path parameter that the path holds twice",
				icd.HTTPRequest{
					Path:       "/{unit}/{unit}",
					Parameters: []icd.HTTPParameter{parameter("unit", path)},
				},
				"parameters.0.name",
				"the path holds {unit} more than once",
			),
			Entry(
				"a name in the path that names no path parameter",
				icd.HTTPRequest{Path: "/units/{unit}/{unit}"},
				"path",
				"{unit} names no path parameter",
			),
		)
	})

	DescribeTable("ParameterNoun should name each location of a parameter",
		func(l icd.HTTPParameterLocation, expected string) {
			Expect(icd.ParameterNoun(l)).To(Equal(expected))
		},
		Entry("a header", icd.HTTPParameterLocationHeader, "header"),
		Entry("a query parameter", icd.HTTPParameterLocationQuery, "query parameter"),
		Entry("a path parameter", icd.HTTPParameterLocationPath, "path parameter"),
	)
})
