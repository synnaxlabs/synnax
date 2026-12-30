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
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	thttp "github.com/synnaxlabs/synnax/pkg/transport/http"
	"github.com/synnaxlabs/x/errors"
)

var _ = Describe("BackchannelLogout", func() {
	var (
		token  string
		result error
	)
	BeforeEach(func() { token, result = "", nil })
	send := func(method, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(
			method, thttp.BackchannelLogoutPath, strings.NewReader(body),
		)
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		thttp.BackchannelLogout(func(_ context.Context, t string) error {
			token = t
			return result
		}).ServeHTTP(rec, req)
		Expect(rec.Header().Get("Cache-Control")).To(Equal("no-store"))
		return rec
	}
	form := url.Values{"logout_token": {"a.b.c"}}.Encode()

	It("Should answer 200 for a token that the Core accepts", func() {
		Expect(send(http.MethodPost, form).Code).To(Equal(http.StatusOK))
		Expect(token).To(Equal("a.b.c"))
	})
	It("Should answer 400 with no cause for a refused token", func() {
		result = errors.New("the token was used before")
		rec := send(http.MethodPost, form)
		Expect(rec.Code).To(Equal(http.StatusBadRequest))
		Expect(rec.Body.String()).To(MatchJSON(`{"error": "invalid_request"}`))
	})
	It("Should refuse a method other than POST", func() {
		rec := send(http.MethodGet, "")
		Expect(rec.Code).To(Equal(http.StatusMethodNotAllowed))
		Expect(rec.Header().Get("Allow")).To(Equal(http.MethodPost))
	})
	It("Should not read a body that is too large", func() {
		body := "logout_token=" + strings.Repeat("a", 65<<10)
		Expect(send(http.MethodPost, body).Code).To(Equal(http.StatusBadRequest))
		Expect(token).To(BeEmpty())
	})
})
