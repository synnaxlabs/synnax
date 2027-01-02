// Copyright 2027 Synnax Labs, Inc.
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

// answer returns a response to req with b as its body.
func (b *body) answer(req *http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: http.StatusOK, Body: b, Request: req}, nil
}

var _ = Describe("Send", func() {
	var (
		errBroken = errors.New("broken")
		req       *http.Request
	)
	BeforeEach(func(ctx SpecContext) {
		req = MustSucceed(http.NewRequestWithContext(
			ctx, http.MethodGet, "http://localhost", http.NoBody,
		))
	})

	It("Should return the status, the headers, and the body", func(ctx SpecContext) {
		srv := httptest.NewServer(http.HandlerFunc(
			func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("X-Method", r.Method)
				w.WriteHeader(http.StatusTeapot)
				MustSucceed(io.Copy(w, r.Body))
			},
		))
		DeferCleanup(srv.Close)
		res := MustSucceed(testutil.Send(
			srv.Client().Do,
			MustSucceed(http.NewRequestWithContext(
				ctx, http.MethodPost, srv.URL, strings.NewReader("hello"),
			)),
		))
		Expect(res.StatusCode).To(Equal(http.StatusTeapot))
		Expect(res.Header.Get("X-Method")).To(Equal(http.MethodPost))
		Expect(string(res.Body)).To(Equal("hello"))
	})

	It("Should close the body", func() {
		b := &body{Reader: strings.NewReader("hello")}
		res := MustSucceed(testutil.Send(b.answer, req))
		Expect(string(res.Body)).To(Equal("hello"))
		Expect(b.closed).To(BeTrue())
	})

	It("Should return the error of a request that fails", func() {
		do := func(*http.Request) (*http.Response, error) { return nil, errBroken }
		Expect(testutil.Send(do, req)).Error().To(MatchError(errBroken))
	})

	It("Should close a body that does not read, and return what it read", func() {
		b := &body{Reader: io.MultiReader(
			strings.NewReader("hel"),
			iotest.ErrReader(errBroken),
		)}
		res, err := testutil.Send(b.answer, req)
		Expect(err).To(MatchError(errBroken))
		Expect(res.StatusCode).To(Equal(http.StatusOK))
		Expect(string(res.Body)).To(Equal("hel"))
		Expect(b.closed).To(BeTrue())
	})

	It("Should return the error of a body that does not close", func() {
		b := &body{Reader: strings.NewReader("hello"), closeErr: errBroken}
		res, err := testutil.Send(b.answer, req)
		Expect(err).To(MatchError(errBroken))
		Expect(string(res.Body)).To(Equal("hello"))
	})
})

var _ = Describe("Serve", func() {
	It("Should return the status, the headers, and the body", func(ctx SpecContext) {
		res := testutil.Serve(
			http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				http.SetCookie(w, &http.Cookie{Name: "method", Value: r.Method})
				w.WriteHeader(http.StatusTeapot)
				MustSucceed(io.Copy(w, r.Body))
			}),
			httptest.NewRequestWithContext(
				ctx, http.MethodPost, "/", strings.NewReader("hello"),
			),
		)
		Expect(res.StatusCode).To(Equal(http.StatusTeapot))
		Expect(res.Cookies()).To(HaveLen(1))
		Expect(res.Cookies()[0].Value).To(Equal(http.MethodPost))
		Expect(string(res.Body)).To(Equal("hello"))
	})

	It("Should return the default status and an empty body for a handler that "+
		"writes nothing", func(ctx SpecContext) {
		res := testutil.Serve(
			http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}),
			httptest.NewRequestWithContext(ctx, http.MethodGet, "/", http.NoBody),
		)
		Expect(res.StatusCode).To(Equal(http.StatusOK))
		Expect(res.Body).To(BeEmpty())
	})
})
