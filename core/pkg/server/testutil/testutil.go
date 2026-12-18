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
	"net/http"
	"time"

	"github.com/soheilhy/cmux"
	"github.com/synnaxlabs/synnax/pkg/server"
	"github.com/synnaxlabs/x/errors"
)

// Branch is a server.Branch that serves HTTP/1 requests with Handler.
type Branch struct {
	// Handler serves each request.
	Handler http.Handler
	// Policy sets when the server serves the branch.
	Policy server.RoutingPolicy
	srv    *http.Server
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
func (b *Branch) Init(server.BranchContext) {
	b.srv = &http.Server{Handler: b.Handler, ReadHeaderTimeout: 5 * time.Second}
}

// Serve implements server.Branch.
func (b *Branch) Serve(ctx server.BranchContext) error {
	if err := b.srv.Serve(ctx.Lis); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// Stop implements server.Branch.
func (b *Branch) Stop() {
	if b.srv != nil {
		_ = b.srv.Close()
	}
}
