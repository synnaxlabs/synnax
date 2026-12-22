// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package testutil_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing/iotest"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/http/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

// roundTripper answers each request with the function itself.
type roundTripper func(*http.Request) (*http.Response, error)

func (f roundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

// body is a response body that records its close and returns closeErr from it.
type body struct {
	io.Reader
	closeErr error
	closed   bool
}

func (b *body) Close() error {
	b.closed = true
	return b.closeErr
}

// answer returns a client that gets a response with b for each request.
func answer(b io.ReadCloser) *http.Client {
	return &http.Client{Transport: roundTripper(
		func(req *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       b,
				Request:    req,
			}, nil
		},
	)}
}

var _ = Describe("Response", func() {
	var (
		errBroken = errors.New("broken")
		handler   = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.SetCookie(w, &http.Cookie{Name: "session", Value: "abc"})
			w.Header().Set("X-Method", r.Method)
			w.WriteHeader(http.StatusTeapot)
			MustSucceed(io.Copy(w, r.Body))
		})
		expectEcho = func(res testutil.Response) {
			GinkgoHelper()
			Expect(res.StatusCode).To(Equal(http.StatusTeapot))
			Expect(res.Header.Get("X-Method")).To(Equal(http.MethodPost))
			Expect(res.Cookies()).To(HaveLen(1))
			Expect(res.Cookies()[0].Value).To(Equal("abc"))
			Expect(string(res.Body)).To(Equal("hello"))
		}
	)

	Describe("Do", func() {
		var req *http.Request
		BeforeEach(func(ctx SpecContext) {
			req = MustSucceed(http.NewRequestWithContext(
				ctx, http.MethodGet, "http://localhost", nil,
			))
		})

		It("Should return the status, the headers, and the body",
			func(ctx SpecContext) {
				srv := httptest.NewServer(handler)
				DeferCleanup(srv.Close)
				expectEcho(MustSucceed(testutil.Do(
					srv.Client(),
					MustSucceed(http.NewRequestWithContext(
						ctx, http.MethodPost, srv.URL, strings.NewReader("hello"),
					)),
				)))
			},
		)

		It("Should close the body", func() {
			b := &body{Reader: strings.NewReader("hello")}
			res := MustSucceed(testutil.Do(answer(b), req))
			Expect(string(res.Body)).To(Equal("hello"))
			Expect(b.closed).To(BeTrue())
		})

		It("Should return the error of a request that fails", func() {
			client := &http.Client{Transport: roundTripper(
				func(*http.Request) (*http.Response, error) { return nil, errBroken },
			)}
			Expect(testutil.Do(client, req)).Error().To(MatchError(errBroken))
		})

		It("Should close a body that does not read, and return what it read", func() {
			b := &body{Reader: io.MultiReader(
				strings.NewReader("hel"),
				iotest.ErrReader(errBroken),
			)}
			res, err := testutil.Do(answer(b), req)
			Expect(err).To(MatchError(errBroken))
			Expect(res.StatusCode).To(Equal(http.StatusOK))
			Expect(string(res.Body)).To(Equal("hel"))
			Expect(b.closed).To(BeTrue())
		})

		It("Should return the error of a body that does not close", func() {
			b := &body{Reader: strings.NewReader("hello"), closeErr: errBroken}
			res, err := testutil.Do(answer(b), req)
			Expect(err).To(MatchError(errBroken))
			Expect(string(res.Body)).To(Equal("hello"))
		})
	})

	Describe("Serve", func() {
		It("Should return the status, the headers, and the body", func() {
			expectEcho(testutil.Serve(
				handler,
				httptest.NewRequest(
					http.MethodPost, "/", strings.NewReader("hello"),
				),
			))
		})
	})
})
