// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package testutil holds Branches for specs of the server package.
package testutil

import (
	"context"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
	"github.com/soheilhy/cmux"
	"github.com/synnaxlabs/synnax/pkg/server"
)

// Branch is a server.Branch that serves HTTP/1 requests with Handler.
type Branch struct {
	// Handler serves each request.
	Handler http.Handler
	// Policy sets when the server serves the branch.
	Policy  server.RoutingPolicy
	mu      sync.Mutex
	servers []*http.Server
}

var _ server.Branch = (*Branch)(nil)

// Key implements server.Branch.
func (b *Branch) Key() string { return "test_http" }

// Routing implements server.Branch.
func (b *Branch) Routing() server.BranchRouting {
	return server.BranchRouting{
		Policy:   b.Policy,
		Matchers: []cmux.Matcher{cmux.HTTP1Fast()},
	}
}

// Init implements server.Branch.
func (b *Branch) Init(server.BranchContext) {}

// Serve implements server.Branch.
func (b *Branch) Serve(ctx context.Context, bc server.BranchContext) error {
	srv := &http.Server{
		Handler:           b.Handler,
		ReadHeaderTimeout: 5 * time.Second,
		BaseContext:       func(net.Listener) context.Context { return ctx },
	}
	b.mu.Lock()
	b.servers = append(b.servers, srv)
	b.mu.Unlock()
	return srv.Serve(bc.Lis)
}

// Stop implements server.Branch. It closes the open connections at once, and fails the
// spec when one does not close.
func (b *Branch) Stop(context.Context) {
	ginkgo.GinkgoHelper()
	defer ginkgo.GinkgoRecover()
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, srv := range b.servers {
		gomega.Expect(srv.Close()).To(gomega.Succeed())
	}
}
