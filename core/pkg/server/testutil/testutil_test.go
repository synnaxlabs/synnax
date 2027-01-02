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
	"net/http"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/server"
	"github.com/synnaxlabs/synnax/pkg/server/testutil"
	httptestutil "github.com/synnaxlabs/x/http/testutil"
	xnet "github.com/synnaxlabs/x/net"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Branch", func() {
	It("Should serve each request with its handler", func(ctx SpecContext) {
		b := MustOpenContext(server.Open(ctx, server.Config{
			Listeners: []server.Listener{{
				Address: xnet.Address{Host: "localhost", Port: new(uint16(0))},
			}},
			Security: server.SecurityConfig{Insecure: new(true)},
			Branches: []server.Branch{&testutil.Branch{
				Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					w.WriteHeader(http.StatusTeapot)
				}),
				Policy: server.RoutingPolicyServeAlwaysPreferInsecure,
			}},
		}))
		StartRun(b.Run)
		tr := &http.Transport{DisableKeepAlives: true}
		DeferCleanup(tr.CloseIdleConnections)
		res := MustSucceed(httptestutil.Send(
			tr.RoundTrip,
			MustSucceed(http.NewRequestWithContext(
				ctx,
				http.MethodGet,
				"http://"+xnet.HostPort(b.Addresses()[0], 0),
				http.NoBody,
			)),
		))
		Expect(res.StatusCode).To(Equal(http.StatusTeapot))
	})

	It("Should stop before it serves", func(ctx SpecContext) {
		Expect(func() { (&testutil.Branch{}).Stop(ctx) }).ToNot(Panic())
	})
})
