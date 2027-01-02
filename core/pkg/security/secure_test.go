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
	. "github.com/synnaxlabs/alamos/testutil"
	"github.com/synnaxlabs/synnax/pkg/security"
	"github.com/synnaxlabs/synnax/pkg/security/cert"
	"github.com/synnaxlabs/synnax/pkg/security/cert/file"
	"github.com/synnaxlabs/synnax/pkg/security/testutil"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/testutil"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

var _ = Describe("Key exchange", func() {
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

	// warnings returns the warnings that the provider logged.
	warnings := func() []observer.LoggedEntry {
		return logs.FilterLevelExact(zapcore.WarnLevel).All()
	}

	// tlsConfig returns the TLS config of a provider in mode, which logs to logs.
	tlsConfig := func(mode security.KeyExchange) *tls.Config {
		GinkgoHelper()
		if mode == security.KeyExchangeCNSA2 {
			DeferCleanup(resetTLS13Suites)
		}
		var ins alamos.Instrumentation
		ins, logs = ObservedInstrumentation(zapcore.DebugLevel)
		prov := MustSucceed(security.NewProvider(security.ProviderConfig{
			FS:              certFS,
			Instrumentation: ins,
			Insecure:        new(false),
			KeyExchange:     mode,
		}))
		src := MustSucceed(
			file.NewSource(alamos.Instrumentation{}, certFS, nodeCertPath, nodeKeyPath),
		)
		return prov.TLSConfigFor(src)
	}

	// serve opens a TLS listener with the provider's config. It sends the handshake
	// result of each accepted connection on handshakes.
	serve := func(mode security.KeyExchange) (net.Listener, chan error) {
		GinkgoHelper()
		lis := MustSucceed(tls.Listen("tcp", "127.0.0.1:0", tlsConfig(mode)))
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

	Context("When the mode is any", func() {
		It("Should accept a client that offers only X25519", func() {
			lis, handshakes := serve(security.KeyExchangeAny)
			Expect(dial(lis, tls.X25519)).To(Succeed())
			Eventually(handshakes).Should(Receive(BeNil()))
		})

		It("Should accept a client that offers X25519MLKEM768", func() {
			lis, handshakes := serve(security.KeyExchangeAny)
			Expect(dial(lis, tls.X25519MLKEM768)).To(Succeed())
			Eventually(handshakes).Should(Receive(BeNil()))
		})
	})

	Context("When the mode is hybrid", func() {
		DescribeTable("Should accept a client that offers an ML-KEM group",
			func(group tls.CurveID) {
				lis, handshakes := serve(security.KeyExchangeHybrid)
				Expect(dial(lis, group)).To(Succeed())
				Eventually(handshakes).Should(Receive(BeNil()))
				Expect(warnings()).To(BeEmpty())
			},
			Entry("X25519MLKEM768", tls.X25519MLKEM768),
			Entry("SecP256r1MLKEM768", tls.SecP256r1MLKEM768),
			Entry("SecP384r1MLKEM1024", tls.SecP384r1MLKEM1024),
			Entry("MLKEM1024", tls.MLKEM1024),
		)

		It("Should refuse a client that offers only X25519", func() {
			lis, handshakes := serve(security.KeyExchangeHybrid)
			expectRefused(lis, handshakes, tls.X25519)
			Expect(dial(lis, tls.X25519MLKEM768)).To(Succeed())
			Eventually(handshakes).Should(Receive(BeNil()))
		})

		It("Should use X25519MLKEM768 with the default groups of a client", func() {
			lis, _ := serve(security.KeyExchangeHybrid)
			conn := MustSucceed(tls.Dial("tcp", lis.Addr().String(), &tls.Config{
				RootCAs:    roots,
				ServerName: "localhost",
			}))
			Expect(conn.ConnectionState().CurveID).To(Equal(tls.X25519MLKEM768))
			Expect(conn.Close()).To(Succeed())
		})
	})

	Context("When the mode is cnsa2", func() {
		BeforeEach(func() {
			if !tlsOverlay {
				Skip("cnsa2 needs a build of core/go.sh")
			}
		})

		DescribeTable("Should use MLKEM1024 with a client that offers it",
			func(groups ...tls.CurveID) {
				lis, handshakes := serve(security.KeyExchangeCNSA2)
				conn := MustSucceed(tls.Dial("tcp", lis.Addr().String(), &tls.Config{
					RootCAs:          roots,
					ServerName:       "localhost",
					CurvePreferences: groups,
				}))
				Expect(conn.ConnectionState().CurveID).To(Equal(tls.MLKEM1024))
				Expect(conn.Close()).To(Succeed())
				Eventually(handshakes).Should(Receive(BeNil()))
				Expect(warnings()).To(BeEmpty())
			},
			Entry("alone", tls.MLKEM1024),
			Entry("with SecP384r1MLKEM1024", tls.SecP384r1MLKEM1024, tls.MLKEM1024),
			Entry("with X25519MLKEM768", tls.X25519MLKEM768, tls.MLKEM1024),
		)

		DescribeTable("Should refuse a client that does not offer MLKEM1024",
			func(groups ...tls.CurveID) {
				lis, handshakes := serve(security.KeyExchangeCNSA2)
				expectRefused(lis, handshakes, groups...)
				entries := logs.FilterMessageSnippet("refused a TLS client").All()
				Expect(entries).To(HaveLen(1))
				Expect(entries[0].Message).To(ContainSubstring("(MLKEM1024)"))
			},
			Entry("SecP384r1MLKEM1024", tls.SecP384r1MLKEM1024),
			Entry("X25519MLKEM768", tls.X25519MLKEM768),
		)

		It("Should limit the TLS 1.3 suites of the process to AES-256", func() {
			serve(security.KeyExchangeCNSA2)
			lis, handshakes := serve(security.KeyExchangeHybrid)
			conn := MustSucceed(tls.Dial("tcp", lis.Addr().String(), &tls.Config{
				RootCAs:    roots,
				ServerName: "localhost",
			}))
			Expect(conn.ConnectionState().CipherSuite).
				To(Equal(tls.TLS_AES_256_GCM_SHA384))
			Expect(conn.Close()).To(Succeed())
			Eventually(handshakes).Should(Receive(BeNil()))
		})

		// A Go client in this process offers the TLS 1.3 suites that the cnsa2
		// provider sets, so these specs pass the client hello to the config directly.
		Describe("Cipher suite warning", func() {
			hello := func(suites ...uint16) *tls.ClientHelloInfo {
				return &tls.ClientHelloInfo{
					CipherSuites:    suites,
					SupportedCurves: []tls.CurveID{tls.MLKEM1024},
				}
			}

			It("Should warn once when a client does not offer AES-256", func() {
				cfg := tlsConfig(security.KeyExchangeCNSA2)
				for range 2 {
					MustSucceed(cfg.GetConfigForClient(hello(
						tls.TLS_AES_128_GCM_SHA256,
						tls.TLS_CHACHA20_POLY1305_SHA256,
					)))
				}
				entries := logs.FilterMessageSnippet("refused a TLS client").All()
				Expect(entries).To(HaveLen(1))
				Expect(entries[0].Message).To(And(
					ContainSubstring("TLS_AES_256_GCM_SHA384 cipher suite"),
					ContainSubstring("--key-exchange=cnsa2"),
					ContainSubstring("(any, hybrid, or cnsa2)"),
				))
				Expect(entries[0].ContextMap()).
					To(HaveKeyWithValue("remote_host", "unknown"))
			})

			It("Should not warn when a client offers AES-256", func() {
				cfg := tlsConfig(security.KeyExchangeCNSA2)
				MustSucceed(cfg.GetConfigForClient(hello(
					tls.TLS_AES_128_GCM_SHA256,
					tls.TLS_AES_256_GCM_SHA384,
				)))
				Expect(warnings()).To(BeEmpty())
			})

			It(
				"Should not warn in hybrid when a client does not offer AES-256",
				func() {
					cfg := tlsConfig(security.KeyExchangeHybrid)
					MustSucceed(cfg.GetConfigForClient(hello(
						tls.TLS_AES_128_GCM_SHA256,
					)))
					Expect(warnings()).To(BeEmpty())
				},
			)
		})

		It("Should start a second cnsa2 provider in the same process", func() {
			lis, handshakes := serve(security.KeyExchangeCNSA2)
			second, secondHandshakes := serve(security.KeyExchangeCNSA2)
			Expect(dial(lis, tls.MLKEM1024)).To(Succeed())
			Eventually(handshakes).Should(Receive(BeNil()))
			Expect(dial(second, tls.MLKEM1024)).To(Succeed())
			Eventually(secondHandshakes).Should(Receive(BeNil()))
		})

		It("Should name the mode and the groups it needs in the warning", func() {
			lis, handshakes := serve(security.KeyExchangeCNSA2)
			expectRefused(lis, handshakes, tls.X25519MLKEM768, tls.X25519)
			entries := logs.FilterMessageSnippet("--key-exchange=cnsa2").All()
			Expect(entries).To(HaveLen(1))
			Expect(entries[0].Message).To(And(
				ContainSubstring("(MLKEM1024)"),
				ContainSubstring("(any, hybrid, or cnsa2)"),
			))
		})
	})

	Describe("Next release warning", func() {
		next := func() []observer.LoggedEntry {
			return logs.FilterMessageSnippet("the next release will refuse").All()
		}
		hello := func(
			curves []tls.CurveID,
			suites ...uint16,
		) *tls.ClientHelloInfo {
			return &tls.ClientHelloInfo{SupportedCurves: curves, CipherSuites: suites}
		}
		aes := []uint16{tls.TLS_AES_128_GCM_SHA256, tls.TLS_CHACHA20_POLY1305_SHA256}

		DescribeTable(
			"Should warn once about a client that the next release refuses",
			func(h *tls.ClientHelloInfo, reason string) {
				cfg := tlsConfig(security.KeyExchangeAny)
				for range 2 {
					MustSucceed(cfg.GetConfigForClient(h))
				}
				entries := next()
				Expect(entries).To(HaveLen(1))
				Expect(entries[0].Message).To(ContainSubstring(reason))
				Expect(entries[0].ContextMap()).
					To(HaveKeyWithValue("remote_host", "unknown"))
			},
			Entry(
				"only X25519",
				hello([]tls.CurveID{tls.X25519}, aes...),
				"X25519 as its only key exchange group",
			),
			Entry(
				"only ChaCha20",
				hello(
					[]tls.CurveID{tls.X25519MLKEM768},
					tls.TLS_CHACHA20_POLY1305_SHA256,
				),
				"ChaCha20 as its only TLS 1.3 cipher suite",
			),
		)

		DescribeTable(
			"Should not warn about a client that the next release accepts",
			func(h *tls.ClientHelloInfo) {
				MustSucceed(tlsConfig(security.KeyExchangeAny).GetConfigForClient(h))
				Expect(next()).To(BeEmpty())
			},
			Entry("X25519 and P-256", hello(
				[]tls.CurveID{tls.X25519, tls.CurveP256},
				aes...,
			)),
			Entry("X25519 and X25519MLKEM768", hello(
				[]tls.CurveID{tls.X25519MLKEM768, tls.X25519},
				aes...,
			)),
			Entry("ChaCha20 and AES-256", hello(
				[]tls.CurveID{tls.CurveP256},
				tls.TLS_CHACHA20_POLY1305_SHA256,
				tls.TLS_AES_256_GCM_SHA384,
			)),
		)

		It("Should not warn about a client that the mode refuses now", func() {
			cfg := tlsConfig(security.KeyExchangeHybrid)
			MustSucceed(
				cfg.GetConfigForClient(hello([]tls.CurveID{tls.X25519}, aes...)),
			)
			Expect(next()).To(BeEmpty())
			Expect(logs.FilterMessageSnippet("refused a TLS client").All()).
				To(HaveLen(1))
		})
	})

	It("Should log one warning for each refused remote host", func() {
		lis, handshakes := serve(security.KeyExchangeHybrid)
		expectRefused(lis, handshakes, tls.X25519)
		expectRefused(lis, handshakes, tls.CurveP256)
		entries := logs.FilterMessageSnippet("refused a TLS client").All()
		Expect(entries).To(HaveLen(1))
		Expect(entries[0].ContextMap()).
			To(HaveKeyWithValue("remote_host", "127.0.0.1"))
	})

	Describe("Handshake log", func() {
		// expectConnected dials the Core with curves and waits for the Core to finish
		// the handshake.
		expectConnected := func(
			lis net.Listener,
			handshakes chan error,
			curves ...tls.CurveID,
		) {
			GinkgoHelper()
			Expect(dial(lis, curves...)).To(Succeed())
			Eventually(handshakes).Should(Receive(BeNil()))
		}

		It("Should warn once when a client connects with a classical group", func() {
			lis, handshakes := serve(security.KeyExchangeAny)
			expectConnected(lis, handshakes, tls.CurveP256)
			expectConnected(lis, handshakes, tls.CurveP256)
			entries := warnings()
			Expect(entries).To(HaveLen(1))
			Expect(entries[0].Message).To(And(
				ContainSubstring("classical key exchange group"),
				ContainSubstring("--key-exchange=hybrid"),
			))
			Expect(entries[0].ContextMap()).To(And(
				HaveKeyWithValue("remote_host", "127.0.0.1"),
				HaveKeyWithValue("group", "CurveP256"),
				HaveKeyWithValue("cipher_suite", HavePrefix("TLS_")),
			))
		})

		It(
			"Should warn again when a host connects with another classical group",
			func() {
				lis, handshakes := serve(security.KeyExchangeAny)
				expectConnected(lis, handshakes, tls.CurveP256)
				expectConnected(lis, handshakes, tls.CurveP384)
				Expect(warnings()).To(HaveLen(2))
				Expect(warnings()[1].ContextMap()).
					To(HaveKeyWithValue("group", "CurveP384"))
			},
		)

		DescribeTable("Should log an ML-KEM group at the debug level",
			func(mode security.KeyExchange, group tls.CurveID) {
				lis, handshakes := serve(mode)
				expectConnected(lis, handshakes, group)
				expectConnected(lis, handshakes, group)
				Expect(warnings()).To(BeEmpty())
				entries := logs.FilterMessage("a TLS client connected").All()
				Expect(entries).To(HaveLen(2))
				Expect(entries[0].Level).To(Equal(zapcore.DebugLevel))
				Expect(entries[0].ContextMap()).To(And(
					HaveKeyWithValue("remote_host", "127.0.0.1"),
					HaveKeyWithValue("group", group.String()),
					HaveKeyWithValue("cipher_suite", HavePrefix("TLS_")),
				))
			},
			Entry("any, X25519MLKEM768", security.KeyExchangeAny, tls.X25519MLKEM768),
			Entry("hybrid, MLKEM1024", security.KeyExchangeHybrid, tls.MLKEM1024),
		)
	})

	It("Should reject an unknown mode", func() {
		Expect(security.NewProvider(security.ProviderConfig{
			FS:          certFS,
			Insecure:    new(false),
			KeyExchange: "quantum",
		})).Error().To(MatchError(ContainSubstring(
			`key_exchange: unknown mode "quantum", must be any, hybrid, or cnsa2`,
		)))
	})
})
