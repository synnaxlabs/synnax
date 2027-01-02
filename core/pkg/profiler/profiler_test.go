// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package profiler_test

import (
	"context"
	"fmt"
	"net"
	"net/http"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	. "github.com/synnaxlabs/alamos/testutil"
	"github.com/synnaxlabs/synnax/pkg/profiler"
	httptestutil "github.com/synnaxlabs/x/http/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

var _ = Describe("Server", func() {
	// open returns an open Server and the URL that it serves.
	open := func(
		ctx context.Context,
		cfgs ...profiler.Config,
	) (*profiler.Server, string) {
		GinkgoHelper()
		port := FreePort()
		cfgs = append(cfgs, profiler.Config{Port: &port})
		s := MustSucceed(profiler.Open(ctx, cfgs...))
		DeferCleanup(func(ctx context.Context) { Expect(s.Close(ctx)).To(Succeed()) })
		return s, fmt.Sprintf("http://127.0.0.1:%d", port)
	}
	// run runs s until the spec ends or the caller calls stop, which waits for Run.
	run := func(ctx context.Context, s *profiler.Server) (stop func()) {
		runCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
		done := make(chan error, 1)
		go func() { done <- s.Run(runCtx) }()
		stopped := false
		stop = func() {
			GinkgoHelper()
			if stopped {
				return
			}
			stopped = true
			cancel()
			Eventually(done).Should(Receive(BeNil()))
		}
		DeferCleanup(stop)
		return stop
	}
	get := func(ctx context.Context, url string) int {
		GinkgoHelper()
		req := MustSucceed(
			http.NewRequestWithContext(ctx, http.MethodGet, url, http.NoBody),
		)
		tr := &http.Transport{DisableKeepAlives: true}
		return MustSucceed(httptestutil.Send(tr.RoundTrip, req)).StatusCode
	}

	DescribeTable("Should serve the profiles but not the arguments of the process",
		func(ctx SpecContext, path string, status int) {
			s, url := open(ctx)
			run(ctx, s)
			Expect(get(ctx, url+path)).To(Equal(status))
		},
		Entry("the index", "/debug/pprof/", http.StatusOK),
		Entry("a named profile", "/debug/pprof/goroutine", http.StatusOK),
		Entry("the symbols", "/debug/pprof/symbol", http.StatusOK),
		Entry("the arguments", "/debug/pprof/cmdline", http.StatusNotFound),
		Entry("another path", "/", http.StatusNotFound),
	)

	It("Should bind only the loopback interface", func(ctx SpecContext) {
		ins, logs := ObservedInstrumentation(zapcore.InfoLevel)
		s, url := open(ctx, profiler.Config{Instrumentation: ins})
		run(ctx, s)
		// The log has the address that the listener bound.
		Eventually(logs.All).Should(ConsistOf(WithTransform(
			observer.LoggedEntry.ContextMap,
			HaveKeyWithValue("url", url+"/debug/pprof/"),
		)))
	})

	It("Should not open without a port", func(ctx SpecContext) {
		Expect(profiler.Open(ctx)).Error().To(MatchError(validate.ErrValidation))
	})

	It("Should not open on a port that another program holds", func(ctx SpecContext) {
		held := MustSucceed(net.Listen("tcp", "127.0.0.1:0"))
		DeferCleanup(held.Close)
		addr, ok := held.Addr().(*net.TCPAddr)
		port := uint16(MustBeOK(addr, ok).Port)
		Expect(profiler.Open(
			ctx,
			profiler.Config{Port: &port},
		)).Error().To(MatchError(ContainSubstring("the port of the profiler")))
	})

	It("Should run once, and not close while it runs", func(ctx SpecContext) {
		s, url := open(ctx)
		stop := run(ctx, s)
		Expect(get(ctx, url+"/debug/pprof/")).To(Equal(http.StatusOK))
		Expect(s.Close(ctx)).To(MatchError(ContainSubstring("while Run runs")))
		stop()
		Expect(s.Run(ctx)).To(MatchError(ContainSubstring("run called twice")))
	})
})
