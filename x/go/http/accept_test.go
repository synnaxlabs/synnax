// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package http_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/x/http"
)

// values returns the values of a header that a request carries once, or none for
// "absent".
func values(header string) []string {
	if header == "absent" {
		return nil
	}
	return []string{header}
}

var _ = Describe("Negotiate", func() {
	mediaTypes := []string{"application/x-gob", "application/json"}

	DescribeTable(
		"should pick a media type",
		func(header, expected string) {
			Expect(http.Negotiate(values(header), mediaTypes, http.AcceptsMediaType)).
				To(Equal(expected))
		},
		Entry("as the first offer for a missing header", "absent", "application/x-gob"),
		Entry("as none for an empty header", "", ""),
		Entry("as the first offer for */*", "*/*", "application/x-gob"),
		Entry("named exactly", "application/json", "application/json"),
		Entry(
			"named with parameters",
			"application/json; charset=utf-8",
			"application/json",
		),
		Entry(
			"of the entry with the highest weight",
			"application/x-gob;q=0.5, application/json",
			"application/json",
		),
		Entry("in header order between equal weights",
			"application/json, application/x-gob", "application/json"),
		Entry("covered by a subtype wildcard", "application/*", "application/x-gob"),
		Entry("past one that a zero weight refuses",
			"application/x-gob;q=0, */*", "application/json"),
		Entry("as none when no entry covers an offer", "text/html", ""),
		Entry("as none when a zero weight refuses the only match",
			"application/json;q=0", ""),
		Entry(
			"with an unparsable weight read as one",
			"application/json;q=x",
			"application/json",
		),
	)

	It("should pick nothing from no offers", func() {
		Expect(
			http.Negotiate([]string{"*/*"}, nil, http.AcceptsMediaType),
		).To(BeEmpty())
	})

	DescribeTable("should pick a coding",
		func(header, expected string) {
			Expect(
				http.Negotiate(values(header), []string{"gzip"}, http.AcceptsCoding),
			).
				To(Equal(expected))
		},
		Entry("named exactly", "gzip", "gzip"),
		Entry("named in another case", "GZIP", "gzip"),
		Entry("weighed below another coding", "br, gzip;q=0.5", "gzip"),
		Entry("covered by a wildcard", "*", "gzip"),
		Entry("as none when a zero weight refuses it", "gzip;q=0, *", ""),
		Entry("as none when only other codings are named", "br, deflate", ""),
		Entry("as none for an empty entry list", " , ", ""),
		Entry("as the offer for a missing header", "absent", "gzip"),
		Entry("as none for a header with no value", "", ""),
		Entry("as none when a negative weight refuses it", "gzip;q=-1", ""),
		Entry("as none when a NaN weight refuses it", "gzip;q=NaN", ""),
		Entry("as none when a weight above one refuses it", "gzip;q=2", ""),
	)
})
