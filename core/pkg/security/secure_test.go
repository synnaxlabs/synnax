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

	// serve opens a TLS listener with the provider's config. Each accepted connection
	// runs its handshake and then closes.
	serve := func(required bool) net.Listener {
		GinkgoHelper()
		var core zapcore.Core
		core, logs = observer.New(zapcore.WarnLevel)
		logger := MustSucceed(alamos.NewLogger(alamos.LoggerConfig{
			ZapLogger: zap.New(core),
		}))
		prov := MustSucceed(security.NewProvider(security.ProviderConfig{
			LoaderConfig: cert.LoaderConfig{
				FS:              certFS,
				Instrumentation: alamos.New("security", alamos.WithLogger(logger)),
			},
			Insecure:                  new(false),
			HybridKeyExchangeRequired: new(required),
		}))
		src := MustSucceed(file.NewSource(certFS,
			"/usr/local/synnax/certs/node.crt",
			"/usr/local/synnax/certs/node.key",
		))
		lis := MustSucceed(tls.Listen("tcp", "127.0.0.1:0", prov.TLSConfigFor(src)))
		done := make(chan struct{})
		go func() {
			defer close(done)
			for {
				conn, err := lis.Accept()
				if err != nil {
					return
				}
				tlsConn, ok := conn.(*tls.Conn)
				if ok {
					_ = tlsConn.Handshake()
				}
				_ = conn.Close()
			}
		}()
		DeferCleanup(func() {
			Expect(lis.Close()).To(Succeed())
			Eventually(done).Should(BeClosed())
		})
		return lis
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

	Context("When the option is on", func() {
		It("Should accept a client that offers X25519MLKEM768", func() {
			lis := serve(true)
			Expect(dial(lis, tls.X25519MLKEM768, tls.X25519)).To(Succeed())
			Expect(logs.All()).To(BeEmpty())
		})

		It("Should refuse a client that offers only X25519", func() {
			lis := serve(true)
			Expect(dial(lis, tls.X25519)).
				To(MatchError(ContainSubstring("handshake failure")))
		})

		It("Should log one warning for each refused remote host", func() {
			lis := serve(true)
			Expect(dial(lis, tls.X25519)).ToNot(Succeed())
			Expect(dial(lis, tls.CurveP256)).ToNot(Succeed())
			entries := logs.FilterMessageSnippet("hybrid key exchange").All()
			Expect(entries).To(HaveLen(1))
			Expect(entries[0].ContextMap()).
				To(HaveKeyWithValue("remote_host", "127.0.0.1"))
		})

		It("Should limit the key exchange to X25519MLKEM768", func() {
			lis := serve(true)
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
			Expect(dial(serve(false), tls.X25519MLKEM768)).To(Succeed())
		})

		It("Should accept a client that offers only X25519", func() {
			Expect(dial(serve(false), tls.X25519)).To(Succeed())
			Expect(logs.All()).To(BeEmpty())
		})
	})
})
