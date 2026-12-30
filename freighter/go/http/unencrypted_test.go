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
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/freighter"
	fhttp "github.com/synnaxlabs/freighter/http"
	"github.com/synnaxlabs/freighter/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("MarkUnencrypted", func() {
	// newRequest returns a request that came over TLS when the scheme is https.
	newRequest := func(scheme string) *http.Request {
		r := httptest.NewRequest(
			http.MethodPost, scheme+"://core/", strings.NewReader("{}"),
		)
		r.Header.Set("Content-Type", "application/json")
		return r
	}

	It("Should make a request over TLS count as one without", func() {
		r := newRequest("https")
		Expect(fhttp.UsesTLS(r)).To(BeTrue())
		fhttp.MarkUnencrypted(r)
		Expect(fhttp.UsesTLS(r)).To(BeFalse())
	})

	It("Should change nothing on a request without TLS", func() {
		r := newRequest("http")
		fhttp.MarkUnencrypted(r)
		Expect(fhttp.UsesTLS(r)).To(BeFalse())
	})

	It("Should hide the TLS of the connection from a handler", func() {
		router := MustSucceed(fhttp.NewRouter(fhttp.RouterConfig{Errors: errorCodec()}))
		server := router.NewUnaryServer[testutil.Request, testutil.Response]("/")
		var got []freighter.SecurityInfo
		server.BindHandler(func(
			ctx context.Context, req testutil.Request,
		) (testutil.Response, error) {
			got = append(got, freighter.MDFromContext(ctx).Sec)
			return testutil.Response(req), nil
		})
		marked := newRequest("https")
		fhttp.MarkUnencrypted(marked)
		for _, r := range []*http.Request{newRequest("https"), marked} {
			w := httptest.NewRecorder()
			router.ServeHTTP(w, r)
			Expect(w.Code).To(Equal(http.StatusOK))
		}
		Expect(got).To(HaveLen(2))
		Expect(got[0].TLS.Used).To(BeTrue())
		Expect(got[1]).To(BeZero())
	})
})
