// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package security_test

import (
	"crypto/tls"
	"crypto/x509"
	"net"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/synnax/pkg/security"
	"github.com/synnaxlabs/synnax/pkg/security/cert"
	"github.com/synnaxlabs/synnax/pkg/security/cert/file"
	"github.com/synnaxlabs/synnax/pkg/security/testutil"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/testutil"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

var _ = Describe("Hybrid key exchange", func() {
	var (
		certFS xfs.FS
		roots  *x509.CertPool
		logs   *observer.ObservedLogs
	)
	BeforeEach(func() {
		certFS = xfs.NewMem()
		testutil.GenerateCerts(certFS)
		roots = x509.NewCertPool()
		loader := MustSucceed(cert.NewLoader(cert.LoaderConfig{FS: certFS}))
		for _, ca := range MustSucceed(loader.LoadCAs()) {
			roots.AddCert(ca)
		}
	})

	// serve opens a TLS listener with the provider's config. It sends the handshake
	// result of each accepted connection on handshakes.
	serve := func(required bool) (net.Listener, chan error) {
		GinkgoHelper()
		var core zapcore.Core
		core, logs = observer.New(zapcore.WarnLevel)
		logger := MustSucceed(alamos.NewLogger(alamos.LoggerConfig{
			ZapLogger: zap.New(core),
		}))
		prov := MustSucceed(security.NewProvider(security.ProviderConfig{
			FS: certFS,
			Instrumentation: alamos.New(
				"security",
				alamos.WithLogger(logger),
			),
			Insecure:                  new(false),
			HybridKeyExchangeRequired: new(required),
		}))
		src := MustSucceed(file.NewSource(certFS,
			"/usr/local/synnax/certs/node.crt",
			"/usr/local/synnax/certs/node.key",
		))
		lis := MustSucceed(tls.Listen("tcp", "127.0.0.1:0", prov.TLSConfigFor(src)))
		var (
			handshakes = make(chan error, 4)
			done       = make(chan struct{})
		)
		go func() {
			defer GinkgoRecover()
			defer close(done)
			for {
				conn, err := lis.Accept()
				if err != nil {
					return
				}
				tlsConn, ok := conn.(*tls.Conn)
				Expect(ok).To(BeTrue())
				handshakes <- tlsConn.Handshake()
				Expect(conn.Close()).To(Succeed())
			}
		}()
		DeferCleanup(func() {
			Expect(lis.Close()).To(Succeed())
			Eventually(done).Should(BeClosed())
		})
		return lis, handshakes
	}

	dial := func(lis net.Listener, curves ...tls.CurveID) error {
		GinkgoHelper()
		conn, err := tls.Dial("tcp", lis.Addr().String(), &tls.Config{
			RootCAs:          roots,
			ServerName:       "localhost",
			CurvePreferences: curves,
		})
		if err != nil {
			return err
		}
		return conn.Close()
	}

	// isHandshakeFailure reports whether err is the handshake_failure alert that a TLS
	// server sends when the client and the server share no key exchange.
	isHandshakeFailure := func(err error) bool {
		var opErr *net.OpError
		return errors.As(err, &opErr) &&
			opErr.Op == "remote error" &&
			opErr.Err.Error() == "tls: handshake failure"
	}

	// expectRefused checks that a client that offers only curves fails the handshake
	// because the client and the Core share no key exchange.
	expectRefused := func(
		lis net.Listener,
		handshakes chan error,
		curves ...tls.CurveID,
	) {
		GinkgoHelper()
		Expect(dial(lis, curves...)).To(MatchError(
			isHandshakeFailure,
			"a handshake_failure alert from the Core",
		))
		Eventually(handshakes).Should(Receive(
			MatchError(ContainSubstring("no key exchanges supported")),
		))
	}

	Context("When the option is on", func() {
		It("Should accept a client that offers X25519MLKEM768", func() {
			lis, handshakes := serve(true)
			Expect(dial(lis, tls.X25519MLKEM768, tls.X25519)).To(Succeed())
			Eventually(handshakes).Should(Receive(BeNil()))
			Expect(logs.All()).To(BeEmpty())
		})

		It("Should refuse a client that offers only X25519", func() {
			lis, handshakes := serve(true)
			expectRefused(lis, handshakes, tls.X25519)
			Expect(dial(lis, tls.X25519MLKEM768)).To(Succeed())
			Eventually(handshakes).Should(Receive(BeNil()))
		})

		It("Should log one warning for each refused remote host", func() {
			lis, handshakes := serve(true)
			expectRefused(lis, handshakes, tls.X25519)
			expectRefused(lis, handshakes, tls.CurveP256)
			entries := logs.FilterMessageSnippet("hybrid key exchange").All()
			Expect(entries).To(HaveLen(1))
			Expect(entries[0].ContextMap()).
				To(HaveKeyWithValue("remote_host", "127.0.0.1"))
		})

		It("Should limit the key exchange to X25519MLKEM768", func() {
			lis, _ := serve(true)
			conn := MustSucceed(tls.Dial("tcp", lis.Addr().String(), &tls.Config{
				RootCAs:    roots,
				ServerName: "localhost",
			}))
			Expect(conn.ConnectionState().CurveID).To(Equal(tls.X25519MLKEM768))
			Expect(conn.Close()).To(Succeed())
		})
	})

	Context("When the option is off", func() {
		It("Should accept a client that offers X25519MLKEM768", func() {
			lis, _ := serve(false)
			Expect(dial(lis, tls.X25519MLKEM768)).To(Succeed())
		})

		It("Should accept a client that offers only X25519", func() {
			lis, handshakes := serve(false)
			Expect(dial(lis, tls.X25519)).To(Succeed())
			Eventually(handshakes).Should(Receive(BeNil()))
			Expect(logs.All()).To(BeEmpty())
		})
	})
})
