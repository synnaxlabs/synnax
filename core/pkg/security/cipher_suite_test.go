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
	"bufio"
	"crypto/tls"
	"crypto/x509"
	"os"
	"os/exec"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/synnax/pkg/security"
	"github.com/synnaxlabs/synnax/pkg/security/cert"
	"github.com/synnaxlabs/synnax/pkg/security/cert/file"
	"github.com/synnaxlabs/synnax/pkg/security/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Cipher suite", func() {
	var (
		certFS xfs.FS
		dir    string
		roots  *x509.CertPool
	)
	BeforeEach(func() {
		dir = GinkgoT().TempDir()
		certFS = MustSucceed(xfs.Default.Sub(dir))
		testutil.GenerateCerts(certFS)
		roots = x509.NewCertPool()
		loader := MustSucceed(cert.NewLoader(cert.LoaderConfig{FS: certFS}))
		for _, ca := range MustSucceed(loader.LoadCAs()) {
			roots.AddCert(ca)
		}
	})

	// startCNSA2 starts a cnsa2 Core in a child process with the extra environment
	// variables env. It returns the first line that the child writes.
	startCNSA2 := func(env ...string) string {
		GinkgoHelper()
		cmd := exec.Command(MustSucceed(os.Executable()), "-test.run=^TestSecurity$")
		cmd.Env = append(os.Environ(), serverCertsEnv+"="+dir)
		cmd.Env = append(cmd.Env, env...)
		stdin := MustSucceed(cmd.StdinPipe())
		stdout := MustSucceed(cmd.StdoutPipe())
		Expect(cmd.Start()).To(Succeed())
		line := MustSucceed(bufio.NewReader(stdout).ReadString('\n'))
		DeferCleanup(func() {
			Expect(stdin.Close()).To(Succeed())
			Expect(cmd.Wait()).To(Succeed())
		})
		return strings.TrimSpace(line)
	}

	// negotiate dials addr with a Go client that offers a group for each mode, and
	// returns the cipher suite of the connection.
	negotiate := func(addr string) (uint16, error) {
		conn, err := tls.Dial("tcp", addr, &tls.Config{
			RootCAs:          roots,
			ServerName:       "localhost",
			CurvePreferences: []tls.CurveID{tls.X25519MLKEM768, tls.MLKEM1024},
		})
		if err != nil {
			return 0, err
		}
		suite := conn.ConnectionState().CipherSuite
		return suite, conn.Close()
	}

	// cnsa2Addr starts a cnsa2 Core in a child process and returns its address.
	cnsa2Addr := func() string {
		GinkgoHelper()
		line := startCNSA2()
		Expect(line).To(HavePrefix("addr: "))
		return strings.TrimPrefix(line, "addr: ")
	}

	// offer makes the Go clients of this process offer only suites, in that order.
	offer := func(suites ...uint16) {
		setTLS13Suites(suites)
		DeferCleanup(resetTLS13Suites)
	}

	It("Should refuse cnsa2 in a build without the overlay of core/go.sh", func() {
		if tlsOverlay {
			Skip("core/go.sh built these specs")
		}
		Expect(security.NewProvider(security.ProviderConfig{
			FS:          certFS,
			Insecure:    new(false),
			KeyExchange: security.KeyExchangeCNSA2,
		})).Error().To(MatchError(And(
			ContainSubstring("--key-exchange=cnsa2 needs a release build of the Core"),
			ContainSubstring("TLS_AES_256_GCM_SHA384"),
			ContainSubstring("(any, hybrid, or cnsa2)"),
		)))
	})

	Context("When the mode is cnsa2", func() {
		BeforeEach(func() {
			if !tlsOverlay {
				Skip("cnsa2 needs a build of core/go.sh")
			}
		})

		It("Should negotiate AES-256 with a Go client that offers every suite", func() {
			Expect(negotiate(cnsa2Addr())).To(Equal(tls.TLS_AES_256_GCM_SHA384))
		})

		It("Should negotiate AES-256 with a client that lists AES-256 first", func() {
			offer(
				tls.TLS_AES_256_GCM_SHA384,
				tls.TLS_AES_128_GCM_SHA256,
				tls.TLS_CHACHA20_POLY1305_SHA256,
			)
			Expect(negotiate(cnsa2Addr())).To(Equal(tls.TLS_AES_256_GCM_SHA384))
		})

		// A server reads its list for clients without AES hardware when the client
		// lists ChaCha20 first.
		It("Should negotiate AES-256 with a client that lists ChaCha20 first", func() {
			offer(
				tls.TLS_CHACHA20_POLY1305_SHA256,
				tls.TLS_AES_128_GCM_SHA256,
				tls.TLS_AES_256_GCM_SHA384,
			)
			Expect(negotiate(cnsa2Addr())).To(Equal(tls.TLS_AES_256_GCM_SHA384))
		})

		It("Should refuse a client that offers no AES-256 suite", func() {
			offer(tls.TLS_AES_128_GCM_SHA256, tls.TLS_CHACHA20_POLY1305_SHA256)
			Expect(negotiate(cnsa2Addr())).Error().
				To(MatchError("remote error: tls: handshake failure"))
		})

		It("Should negotiate AES-256 with GODEBUG fips140 on", func() {
			line := startCNSA2("GODEBUG=fips140=on")
			Expect(line).To(HavePrefix("addr: "))
			Expect(negotiate(strings.TrimPrefix(line, "addr: "))).
				To(Equal(tls.TLS_AES_256_GCM_SHA384))
		})
	})

	DescribeTable("Should keep the suites of the Go runtime",
		func(mode security.KeyExchange) {
			prov := MustSucceed(security.NewProvider(security.ProviderConfig{
				FS:          certFS,
				Insecure:    new(false),
				KeyExchange: mode,
			}))
			src := MustSucceed(
				file.NewSource(
					alamos.Instrumentation{},
					certFS,
					nodeCertPath,
					nodeKeyPath,
				),
			)
			lis := MustSucceed(tls.Listen("tcp", "127.0.0.1:0", prov.TLSConfigFor(src)))
			done := make(chan struct{})
			go func() {
				defer GinkgoRecover()
				defer close(done)
				conn := MustSucceed(lis.Accept())
				tlsConn, ok := conn.(*tls.Conn)
				Expect(ok).To(BeTrue())
				Expect(tlsConn.Handshake()).To(Succeed())
				Expect(conn.Close()).To(Succeed())
			}()
			Expect(negotiate(lis.Addr().String())).
				ToNot(Equal(tls.TLS_AES_256_GCM_SHA384))
			Eventually(done).Should(BeClosed())
			Expect(lis.Close()).To(Succeed())
		},
		Entry("any", security.KeyExchangeAny),
		Entry("hybrid", security.KeyExchangeHybrid),
	)
})
