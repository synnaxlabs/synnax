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
	"time"

	"github.com/gofiber/fiber/v3"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/alamos"
	fhttp "github.com/synnaxlabs/freighter/http"
	"github.com/synnaxlabs/freighter/recovery"
	"github.com/synnaxlabs/freighter/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Recovery (wire)", func() {
	It("should contain a handler panic and keep serving", func(ctx context.Context) {
		app := newFiberApp(fiber.Config{})
		app.Get(
			"/health",
			func(c fiber.Ctx) error { return c.SendStatus(fiber.StatusOK) },
		)
		router := MustSucceed(
			fhttp.NewRouter(ctx, fhttp.RouterConfig{Errors: errorCodec()}),
		)
		server := router.NewUnaryServer[testutil.Request, testutil.Response]("/")
		server.Use(recovery.Middleware(alamos.Instrumentation{}))

		panicNext := true
		server.BindHandler(
			func(_ context.Context, req testutil.Request) (testutil.Response, error) {
				if panicNext {
					panic("boom in handler")
				}
				return testutil.Response(req), nil
			},
		)
		router.BindTo(app)
		addr := serveApp(app)
		Eventually(func(g Gomega) {
			g.Expect(pollHealth("http://" + addr.String() + "/health")).To(Succeed())
		}).WithPolling(time.Millisecond).Should(Succeed())

		client := MustSucceed(
			fhttp.NewUnaryClient[testutil.Request, testutil.Response](
				fhttp.UnaryClientConfig{Errors: errorCodec(), Transport: transport},
			),
		)

		By(
			"surfacing the panic to the client as a generic error, not a dropped connection",
		)
		Expect(client.Send(ctx, addr, testutil.Request{ID: 1})).
			Error().To(MatchError(ContainSubstring(recovery.ErrPanic.Error())))

		By("continuing to serve subsequent requests")
		panicNext = false
		Expect(
			MustSucceed(client.Send(ctx, addr, testutil.Request{ID: 2, Message: "ok"})),
		).
			To(Equal(testutil.Response{ID: 2, Message: "ok"}))
	})
})
