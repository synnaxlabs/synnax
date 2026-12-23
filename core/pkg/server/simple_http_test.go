// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package server_test

import (
	"net/http"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/server"
	httptestutil "github.com/synnaxlabs/x/http/testutil"
	xnet "github.com/synnaxlabs/x/net"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("SimpleHTTPBranch", func() {
	Describe("Fault guard", func() {
		var exits *ExitRecorder
		BeforeEach(func() { exits = &ExitRecorder{} })

		// get serves a handler that panics with value and requests it once.
		get := func(ctx SpecContext, os string, value any) {
			GinkgoHelper()
			b := MustSucceed(server.Serve(server.Config{
				Listeners:  []server.Listener{{Address: localhost}},
				Security:   server.SecurityConfig{Insecure: new(true)},
				FaultGuard: exits.Guard(os),
				Branches: []server.Branch{server.NewSimpleHTTPBranch(
					http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
						panic(value)
					}),
					server.RoutingPolicyServeAlwaysPreferInsecure,
				)},
			}))
			DeferCleanup(b.Close)
			tr := &http.Transport{DisableKeepAlives: true}
			DeferCleanup(tr.CloseIdleConnections)
			client := &http.Client{Transport: tr}
			req := MustSucceed(http.NewRequestWithContext(
				ctx,
				http.MethodGet,
				"http://"+xnet.HostPort(b.Addresses()[0], 0),
				nil,
			))
			Expect(httptestutil.Send(client.Do, req)).
				Error().To(MatchError(ContainSubstring("EOF")))
		}

		It("Should exit on a hardware fault on Windows", func(ctx SpecContext) {
			get(ctx, "windows", HardwareFault)
			Expect(exits.Codes()).To(Equal([]int{2}))
		})

		It(
			"Should leave a hardware fault to net/http on other OSes",
			func(ctx SpecContext) {
				get(ctx, "linux", HardwareFault)
				Expect(exits.Codes()).To(BeEmpty())
			},
		)

		DescribeTable("Should leave a software panic to net/http",
			func(ctx SpecContext, os string) {
				get(ctx, os, "boom")
				Expect(exits.Codes()).To(BeEmpty())
			},
			Entry("on Windows", "windows"),
			Entry("on Linux", "linux"),
		)
	})
})
