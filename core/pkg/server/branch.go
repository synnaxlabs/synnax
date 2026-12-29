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
	"crypto/tls"
	"io"
	"net"

	"github.com/soheilhy/cmux"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/x/fault"
)

// BranchContext is the context for operating a Branch.
type BranchContext struct {
	alamos.Instrumentation
	// Lis is the listener that the branch accepts requests on.
	Lis net.Listener
	// Security contains the security configuration for the Server.
	Security SecurityConfig
	// ServerName is the name of the Server this branch is running on.
	ServerName string
	// TLS is the TLS configuration of the Listener the branch serves. It is nil in
	// insecure mode.
	TLS *tls.Config
	// NoHandshake is true when Lis accepts the connections that a Core that serves TLS
	// takes without a handshake: see the PlainLoopback of Listener and the Connections
	// of Config.
	NoHandshake bool
	// Debug is a flag to enable debugging endpoints and utilities.
	Debug bool
	// FaultGuard checks each panic that the branch recovers from a request handler.
	FaultGuard fault.Guard
}

// RoutingPolicy determines how a Branch should be served depending on the security
// configuration of the Server.
type RoutingPolicy int

const (
	// RoutingPolicyServeOnlyIfInsecure serves the Branch only if the server is running
	// in insecure mode.
	RoutingPolicyServeOnlyIfInsecure RoutingPolicy = iota + 1
	// RoutingPolicyServeOnlyIfSecure serves the Branch only if the server is running in
	// secure mode.
	RoutingPolicyServeOnlyIfSecure
	// RoutingPolicyServeOnInsecureIfSecure serves the Branch without TLS if the server
	// is running in secure mode.
	RoutingPolicyServeOnInsecureIfSecure
	// RoutingPolicyServeAlwaysPreferSecure serves the Branch with TLS if the server is
	// running in secure mode and without TLS if the server is running in insecure mode.
	// In secure mode, a Listener with PlainLoopback set also serves it without TLS to a
	// loopback address, and serves it to Connections when ServesConnections is set.
	RoutingPolicyServeAlwaysPreferSecure
	// RoutingPolicyServeAlwaysPreferInsecure serves the Branch without TLS regardless
	// of the server mode.
	RoutingPolicyServeAlwaysPreferInsecure
)

// connKind is the kind of connection that a multiplexer carries.
type connKind int

const (
	// connKindTLS is a connection that used TLS.
	connKindTLS connKind = iota + 1
	// connKindPlain is a connection without TLS.
	connKindPlain
	// connKindNoHandshake is a connection that the server takes without a handshake
	// although it uses TLS.
	connKindNoHandshake
)

// serves returns true if a server that runs in insecure mode or not serves the Branch
// on connections of the given kind.
func (r RoutingPolicy) serves(insecure bool, kind connKind) bool {
	switch {
	case !insecure && kind == connKindTLS:
		return r == RoutingPolicyServeAlwaysPreferSecure ||
			r == RoutingPolicyServeOnlyIfSecure
	case !insecure && kind == connKindPlain:
		return r == RoutingPolicyServeOnInsecureIfSecure ||
			r == RoutingPolicyServeAlwaysPreferInsecure
	case !insecure && kind == connKindNoHandshake:
		return r == RoutingPolicyServeAlwaysPreferSecure ||
			r == RoutingPolicyServeAlwaysPreferInsecure
	case insecure && kind == connKindPlain:
		return r == RoutingPolicyServeAlwaysPreferInsecure ||
			r == RoutingPolicyServeOnlyIfInsecure ||
			r == RoutingPolicyServeAlwaysPreferSecure
	}
	panic("[server]  - invalid routing policy")
}

// SettingsMatcher reports whether a connection belongs to a Branch. It may write to the
// connection. The Server closes a connection for which it returns an error.
type SettingsMatcher func(w io.Writer, r io.Reader) (bool, error)

// BranchRouting is the information provided by a Branch to the Server so that it can
// appropriately route requests to it.
type BranchRouting struct {
	// Matchers returns a list of cmux matchers that will be used to determine
	// which requests should be handled by this branch.
	Matchers []cmux.Matcher
	// SettingsMatchers match a connection by the bytes it sends first. Each one may
	// write to the connection, and the Server closes the connection when one returns
	// an error. Not each one reads HTTP/2: one that reads the first headers of an
	// HTTP/2 connection answers the client SETTINGS frames with SETTINGS of its own,
	// which the client acknowledges. The Server drops those acknowledgements on the
	// connections that it hands to each Branch after this one. A Branch sets Matchers
	// or SettingsMatchers.
	SettingsMatchers []SettingsMatcher
	// ServesConnections is true for a Branch that also serves the Connections of
	// Config. Its handlers must get what ConnContext of freighter/http returns, because
	// a connection can limit who its requests act as.
	ServesConnections bool
	// Policy determines how this branch should be served depending on the current
	// security configuration of the server.
	Policy RoutingPolicy
}

// Branch represents a sub-server of the main server, which process requests that match
// a specific pattern.
type Branch interface {
	// Key is a human-readable key that identifies this branch.
	Key() string
	// Routing returns the BranchRouting for this Branch.
	Routing() BranchRouting
	// Init initializes the branch, creating any underlying servers and binding
	// transports. Open calls Init on each Branch before Serve.
	Init(bc BranchContext)
	// Serve serves the connections that bc.Lis accepts until bc.Lis closes, or until
	// the branch fails. Each request runs on a child of ctx, unless the protocol owns
	// the request context, as gRPC does. The Server calls Serve once for each listener
	// that the Branch serves.
	Serve(ctx context.Context, bc BranchContext) error
	// Stop ends the connections that the Branch still serves after each Serve returns.
	// ctx bounds a graceful end of those connections. The Server stops its Branches at
	// the same time.
	Stop(ctx context.Context)
}
