// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package server

import (
	"context"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/soheilhy/cmux"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/x/fault"
	"go.uber.org/zap"
)

// SimpleHTTPBranch is a single handler Branch that serves HTTP requests.
type SimpleHTTPBranch struct {
	handler func(BranchContext) (http.Handler, error)
	policy  RoutingPolicy
	ins     alamos.Instrumentation
	servers httpServers
}

func NewSimpleHTTPBranch(
	handler http.Handler,
	policy RoutingPolicy,
) *SimpleHTTPBranch {
	return &SimpleHTTPBranch{
		policy:  policy,
		handler: func(BranchContext) (http.Handler, error) { return handler, nil },
	}
}

// Key implements Branch.
func (h *SimpleHTTPBranch) Key() string { return "http_redirect" }

// Routing implements Branch.
func (h *SimpleHTTPBranch) Routing() (i BranchRouting) {
	// Don't serve this branch if we're running in insecure mode.
	return BranchRouting{
		Policy:   h.policy,
		Matchers: []cmux.Matcher{cmux.HTTP1Fast()},
	}
}

// Init implements Branch.
func (h *SimpleHTTPBranch) Init(ctx BranchContext) { h.ins = ctx.Instrumentation }

// Serve implements Branch.
func (h *SimpleHTTPBranch) Serve(ctx context.Context, bc BranchContext) error {
	handler, err := h.handler(bc)
	if err != nil {
		return err
	}
	srv := &http.Server{
		Handler:           guardHandler(bc.FaultGuard, handler),
		ReadHeaderTimeout: 5 * time.Second,
		BaseContext:       func(net.Listener) context.Context { return ctx },
	}
	h.servers.add(srv)
	return srv.Serve(bc.Lis)
}

// Stop implements Branch.
func (h *SimpleHTTPBranch) Stop(ctx context.Context) { h.servers.shutdown(ctx, h.ins) }

// httpServers holds the http.Server that each Serve of a Branch starts.
type httpServers struct {
	mu      sync.Mutex
	servers []*http.Server
}

func (s *httpServers) add(srv *http.Server) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.servers = append(s.servers, srv)
}

// shutdown waits until ctx ends for the requests in flight on each server to finish,
// and then closes the connections left open.
func (s *httpServers) shutdown(ctx context.Context, ins alamos.Instrumentation) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, srv := range s.servers {
		if err := srv.Shutdown(ctx); err != nil {
			ins.L.Warn(
				"closing http connections that did not finish in time",
				zap.Error(err),
			)
			if err := srv.Close(); err != nil {
				ins.L.Error("failed to close http server", zap.Error(err))
			}
		}
	}
}

// guardHandler checks each panic of handler with guard before net/http recovers it.
func guardHandler(guard fault.Guard, handler http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if p := recover(); p != nil {
				guard.Check(p)
				panic(p)
			}
		}()
		handler.ServeHTTP(w, r)
	})
}
