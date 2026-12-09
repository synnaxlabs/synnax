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
	"net"
	"net/http"
	"testing"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/freighter"
	fhttp "github.com/synnaxlabs/freighter/http"
	"github.com/synnaxlabs/freighter/testutil"
	"github.com/synnaxlabs/x/address"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = ShouldNotLeakGoroutinesPerSpec()

func errorCodec() *errors.Codec {
	return errors.NewCodec(freighter.ErrorProvider(), testutil.ErrorProvider())
}

// serve serves h on a new listener and returns the server and the address it bound to.
// The server shuts down when the enclosing scope ends. Shutdown cancels the context of
// each request in flight, as the Core does.
func serve(h http.Handler, keepAlives bool) (*http.Server, address.Address) {
	GinkgoHelper()
	lis := MustSucceed(net.Listen("tcp", "localhost:0"))
	base, cancel := context.WithCancel(context.Background())
	srv := &http.Server{
		Handler:           h,
		ReadHeaderTimeout: 5 * time.Second,
		BaseContext:       func(net.Listener) context.Context { return base },
	}
	srv.RegisterOnShutdown(cancel)
	srv.SetKeepAlivesEnabled(keepAlives)
	done := make(chan struct{})
	go func() {
		defer GinkgoRecover()
		defer close(done)
		Expect(errors.Skip(srv.Serve(lis), http.ErrServerClosed)).To(Succeed())
	}()
	DeferCleanup(func(ctx SpecContext) {
		Expect(srv.Shutdown(ctx)).To(Succeed())
		Eventually(done).Should(BeClosed())
		cancel()
	})
	return srv, address.Address(lis.Addr().String())
}

// serveRouter serves router and stops its streams after the server shuts down.
func serveRouter(router *fhttp.Router) address.Address {
	GinkgoHelper()
	DeferCleanup(router.Stop)
	_, addr := serve(router, true)
	return addr
}

func TestHTTP(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "HTTP Suite", SuiteConfig())
}
