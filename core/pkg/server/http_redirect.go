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
	"crypto/tls"
	"net"
	"net/http"
	"strings"

	"github.com/synnaxlabs/synnax/pkg/security/cert"
)

// NewHTTPRedirectBranch returns a Branch that redirects HTTP requests to HTTPS, keeping
// the path and query.
func NewHTTPRedirectBranch() *SimpleHTTPBranch {
	return &SimpleHTTPBranch{
		handler: redirectToListener,
		policy:  RoutingPolicyServeOnInsecureIfSecure,
	}
}

// redirectToListener redirects to the host and port of the request when the Listener's
// certificate covers the host, or when the Listener has no host that remote clients can
// reach. Otherwise it redirects to the configured host and port of the Listener, so a
// forged Host header cannot send a client to a host the Core does not serve.
func redirectToListener(ctx BranchContext) (http.Handler, error) {
	_, listenerPort, err := net.SplitHostPort(ctx.Lis.Addr().String())
	if err != nil {
		return nil, err
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host, port := ctx.ServerName, listenerPort
		reqHost, reqPort := splitRequestHost(r)
		if !Reachable(ctx.ServerName) || certCovers(ctx.TLS, reqHost) {
			host = reqHost
			if reqPort != "" {
				port = reqPort
			}
		}
		target := "https://" + net.JoinHostPort(host, port) + r.URL.RequestURI()
		// Lets a browser page see the redirect, so a client without TLS can tell
		// that the Core uses TLS when the browser does not trust its certificate.
		w.Header().Set("Access-Control-Allow-Origin", "*")
		setReferrerPolicy(w.Header())
		http.Redirect(w, r, target, http.StatusMovedPermanently)
	}), nil
}

// Reachable returns true when host names one machine that remote clients can reach. A
// loopback or unspecified host does not name the machine to a remote client.
func Reachable(host string) bool {
	if host == "" || host == "localhost" {
		return false
	}
	ip := net.ParseIP(host)
	return ip == nil || (!ip.IsLoopback() && !ip.IsUnspecified())
}

// splitRequestHost returns the host and port of the Host header of r, with no brackets
// around an IPv6 host. The port is empty when the header has none.
func splitRequestHost(r *http.Request) (host, port string) {
	if host, port, err := net.SplitHostPort(r.Host); err == nil {
		return host, port
	}
	return strings.TrimSuffix(strings.TrimPrefix(r.Host, "["), "]"), ""
}

func certCovers(cfg *tls.Config, host string) bool {
	if cfg == nil || cfg.GetCertificate == nil {
		return false
	}
	c, err := cfg.GetCertificate(&tls.ClientHelloInfo{ServerName: host})
	if err != nil {
		return false
	}
	leaf, err := cert.Leaf(c)
	return err == nil && leaf.VerifyHostname(host) == nil
}
