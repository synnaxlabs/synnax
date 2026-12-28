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
	"net/http"
	"net/http/httptest"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	fhttp "github.com/synnaxlabs/freighter/http"
)

var _ = Describe("DropCredentials", func() {
	newRequest := func(query string) *http.Request {
		return httptest.NewRequest(http.MethodGet, "/files"+query, http.NoBody)
	}

	DescribeTable("Should remove a header",
		func(name string) {
			r := newRequest("")
			r.Header.Set(name, "value")
			r.Header.Set("Accept", "text/csv")
			fhttp.DropCredentials(r)
			Expect(r.Header).To(Equal(http.Header{"Accept": {"text/csv"}}))
		},
		Entry("with a token", "Authorization"),
		Entry("with a cookie", "Cookie"),
		Entry("with the page that sent it", "Origin"),
		Entry("with the address of the page", "Referer"),
		Entry("with how the page sent it", "Sec-Fetch-Site"),
	)

	DescribeTable("Should remove the token from the subprotocols",
		func(before, after []string) {
			r := newRequest("")
			r.Header["Sec-Websocket-Protocol"] = before
			fhttp.DropCredentials(r)
			Expect(r.Header.Values("Sec-WebSocket-Protocol")).To(Equal(after))
		},
		Entry("beside another one",
			[]string{"synnax.v1, synnax.token.abc"}, []string{"synnax.v1"}),
		Entry("in a second header",
			[]string{"synnax.v1", "synnax.token.abc"}, []string{"synnax.v1"}),
		Entry("alone", []string{"synnax.token.abc"}, nil),
		Entry("when there is none", []string{"synnax.v1"}, []string{"synnax.v1"}),
	)

	DescribeTable(
		"Should remove only the query params that hold a token",
		func(before, after string) {
			r := newRequest("?" + before)
			fhttp.DropCredentials(r)
			Expect(r.URL.RawQuery).To(Equal(after))
		},
		Entry("a token", "freighterctxauthorization=abc&x=1", "x=1"),
		Entry("a token in capitals", "freighterctxAUTHORIZATION=abc&x=1", "x=1"),
		Entry("a cookie", "freighterctxCookie=abc&x=1", "x=1"),
		Entry(
			"another param of freighter",
			"freighterctxtitle=a",
			"freighterctxtitle=a",
		),
		Entry(
			"a param with the name of a header",
			"authorization=a",
			"authorization=a",
		),
	)
})
