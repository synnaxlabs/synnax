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
	"io"
	"net/http"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/freighter"
	fhttp "github.com/synnaxlabs/freighter/http"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

type (
	greetRequest struct {
		Name string `json:"name"`
	}
	greetResponse struct {
		Text  string `json:"text"`
		Token string `json:"token"`
	}
)

var _ = Describe("Client", func() {
	var transport *http.Transport
	BeforeEach(func() {
		transport = &http.Transport{}
		DeferCleanup(transport.CloseIdleConnections)
	})
	open := func(url string) *fhttp.Client {
		GinkgoHelper()
		return MustSucceed(fhttp.NewClient(fhttp.ClientConfig{
			Transport: transport, Errors: errorCodec(), URL: url,
		}))
	}

	Describe("NewClient", func() {
		DescribeTable("Should refuse a configuration without a required field",
			func(field string, unset func(*fhttp.ClientConfig)) {
				cfg := fhttp.ClientConfig{
					Transport: transport, Errors: errorCodec(), URL: "http://core",
				}
				unset(&cfg)
				Expect(fhttp.NewClient(cfg)).Error().To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(field)),
				))
			},
			Entry("no transport", "transport",
				func(c *fhttp.ClientConfig) { c.Transport = nil }),
			Entry("no errors", "errors",
				func(c *fhttp.ClientConfig) { c.Errors = nil }),
			Entry("no URL", "url", func(c *fhttp.ClientConfig) { c.URL = "" }),
		)
	})

	Describe("Send", func() {
		serveGreet := func(
			handle func(context.Context, greetRequest) (greetResponse, error),
		) *fhttp.Client {
			GinkgoHelper()
			router := MustSucceed(fhttp.NewRouter(
				fhttp.RouterConfig{Errors: errorCodec()},
			))
			router.NewUnaryServer[greetRequest, greetResponse]("/greet").
				BindHandler(handle)
			return open("http://" + string(serveRouter(router)))
		}

		It("Should call a unary route with a token", func(ctx SpecContext) {
			client := serveGreet(func(
				ctx context.Context, req greetRequest,
			) (greetResponse, error) {
				token, _ := freighter.MDFromContext(ctx).Get("Authorization")
				text, _ := token.(string)
				return greetResponse{Text: "Hello " + req.Name, Token: text}, nil
			})
			Expect(client.Send[greetRequest, greetResponse](
				ctx, "/greet", "a-token", greetRequest{Name: "Core"},
			)).To(Equal(greetResponse{Text: "Hello Core", Token: "Bearer a-token"}))
		})

		It("Should return the error of the server", func(ctx SpecContext) {
			client := serveGreet(func(
				context.Context, greetRequest,
			) (greetResponse, error) {
				return greetResponse{}, freighter.ErrStreamClosed
			})
			Expect(client.Send[greetRequest, greetResponse](
				ctx, "/greet", "", greetRequest{},
			)).Error().To(MatchError(freighter.ErrStreamClosed))
		})

		DescribeTable("Should name an answer that is not of a unary route",
			func(ctx SpecContext, code int, body, text string) {
				_, addr := serve(http.HandlerFunc(func(
					w http.ResponseWriter, _ *http.Request,
				) {
					defer GinkgoRecover()
					w.WriteHeader(code)
					MustSucceed(io.WriteString(w, body))
				}), true)
				Expect(open("http://" + string(addr)).Send[greetRequest, greetResponse](
					ctx, "/greet", "", greetRequest{},
				)).Error().To(MatchError(ContainSubstring(text)))
			},
			Entry("no such route", http.StatusNotFound, "", "404 Not Found"),
			Entry("a refusal without an error", http.StatusBadRequest, "no",
				"400 Bad Request"),
		)
	})
})
