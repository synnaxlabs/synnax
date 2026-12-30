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
	"context"
	"crypto/tls"
	"net/http"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/security"
	"github.com/synnaxlabs/synnax/pkg/security/cert"
	"github.com/synnaxlabs/synnax/pkg/security/cert/file"
	"github.com/synnaxlabs/synnax/pkg/security/testutil"
	"github.com/synnaxlabs/synnax/pkg/server"
	httptestutil "github.com/synnaxlabs/x/http/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	xnet "github.com/synnaxlabs/x/net"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Security headers", func() {
	// get returns the headers that a Core which serves TLS, and programs on this
	// computer without it, sends for a request with scheme.
	get := func(
		ctx context.Context,
		scheme string,
		plainLoopback bool,
		maxAge time.Duration,
	) http.Header {
		GinkgoHelper()
		fs := xfs.NewMem()
		testutil.GenerateCerts(fs)
		prov := MustSucceed(security.NewProvider(security.ProviderConfig{
			FS:       fs,
			Insecure: new(false),
		}))
		src := MustSucceed(file.NewSource(
			fs,
			cert.DefaultLoaderConfig.AbsoluteNodeCertPath(),
			cert.DefaultLoaderConfig.AbsoluteNodeKeyPath(),
		))
		s := run(server.Config{
			Listeners: []server.Listener{{
				Address:       loopbackAddress,
				TLS:           prov.TLSConfigFor(src),
				Loopback:      true,
				PlainLoopback: plainLoopback,
			}},
			Security: server.SecurityConfig{Insecure: new(false)},
			Branches: []server.Branch{
				&server.SecureHTTPBranch{HSTSMaxAge: maxAge},
				server.NewHTTPRedirectBranch(),
			},
		})
		anchors := MustSucceed(MustSucceed(
			cert.NewLoader(cert.LoaderConfig{FS: fs}),
		).TrustAnchorsPEM())
		tr := &http.Transport{TLSClientConfig: &tls.Config{
			RootCAs:    certPool(anchors),
			ServerName: "localhost",
		}}
		DeferCleanup(tr.CloseIdleConnections)
		return MustSucceed(httptestutil.Send(
			tr.RoundTrip,
			MustSucceed(http.NewRequestWithContext(
				ctx,
				http.MethodGet,
				scheme+"://"+xnet.HostPort(s.Addresses()[0], 0)+"/",
				nil,
			)),
		)).Header
	}

	DescribeTable("Should send Strict-Transport-Security only over TLS and with an age",
		func(
			ctx SpecContext,
			scheme string,
			plainLoopback bool,
			maxAge time.Duration,
			hsts string,
		) {
			h := get(ctx, scheme, plainLoopback, maxAge)
			Expect(h.Get("Strict-Transport-Security")).To(Equal(hsts))
			Expect(h.Get("Referrer-Policy")).To(Equal("same-origin"))
		},
		Entry("over TLS by default", "https", false, time.Duration(0), ""),
		Entry("over TLS with an age", "https", false, 24*time.Hour, "max-age=86400"),
		Entry("from this computer without TLS", "http", true, 24*time.Hour, ""),
		Entry("in the redirect to TLS", "http", false, 24*time.Hour, ""),
	)
})
