// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package testutil

import (
	"crypto/x509"
	"io"
	"log"
	"net/http"
	"net/http/cgi"
	"net/http/httptest"
	"net/url"

	"github.com/onsi/ginkgo/v2"
	. "github.com/synnaxlabs/x/testutil"
)

const (
	// Username is the user name that ServeHTTPS accepts.
	Username = "rig"
	// Password is the password that ServeHTTPS accepts.
	Password = "correct-horse"
)

// HTTPS is a Git server over HTTPS.
type HTTPS struct{ *httptest.Server }

// ServeHTTPS serves r until the spec ends. wrap can change how the server answers, or
// is nil.
func (r Repository) ServeHTTPS(wrap func(http.Handler) http.Handler) HTTPS {
	ginkgo.GinkgoHelper()
	git := &cgi.Handler{
		Path: gitPath(),
		Args: []string{"http-backend"},
		Env: append(
			gitEnv(),
			"GIT_PROJECT_ROOT="+r.root,
			"GIT_HTTP_EXPORT_ALL=1",
		),
		Stderr: ginkgo.GinkgoWriter,
	}
	var handler http.Handler = http.HandlerFunc(
		func(w http.ResponseWriter, req *http.Request) {
			username, password, _ := req.BasicAuth()
			if username != Username || password != Password {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			git.ServeHTTP(w, req)
		},
	)
	if wrap != nil {
		handler = wrap(handler)
	}
	s := httptest.NewUnstartedServer(handler)
	s.Config.ErrorLog = log.New(ginkgo.GinkgoWriter, "", 0)
	s.StartTLS()
	ginkgo.DeferCleanup(s.Close)
	return HTTPS{Server: s}
}

// Repository returns the address of the repository on the server.
func (s HTTPS) Repository() *url.URL {
	ginkgo.GinkgoHelper()
	return MustSucceed(url.Parse(s.URL + Path))
}

// Roots returns a pool with the certificate of the server only.
func (s HTTPS) Roots() *x509.CertPool {
	pool := x509.NewCertPool()
	pool.AddCert(s.Certificate())
	return pool
}

// Stall reads req and then holds its answer back until the client leaves. The server
// sees that only after it read the whole request.
func Stall(req *http.Request) {
	if _, err := io.Copy(io.Discard, req.Body); err == nil {
		<-req.Context().Done()
	}
}
