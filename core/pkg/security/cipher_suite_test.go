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
	"net"
	"os"
	"os/exec"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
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
		cmd := exec.Command(os.Args[0], "-test.run=^TestSecurity$")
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

	// negotiate dials addr with the default config of a Go client and returns the
	// cipher suite of the connection.
	negotiate := func(addr string) (uint16, error) {
		conn, err := tls.Dial("tcp", addr, &tls.Config{
			RootCAs:    roots,
			ServerName: "localhost",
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
		security.SetTLS13Suites(suites)
		DeferCleanup(security.ResetTLS13Suites)
	}

	It(
		"Should hold every TLS 1.3 suite in the default lists of the Go runtime",
		func() {
			suites, suitesNoAES := security.DefaultTLS13Suites()
			for _, list := range [][]uint16{suites, suitesNoAES} {
				Expect(list).To(ConsistOf(
					tls.TLS_AES_128_GCM_SHA256,
					tls.TLS_AES_256_GCM_SHA384,
					tls.TLS_CHACHA20_POLY1305_SHA256,
				))
			}
		},
	)

	Context("When the mode is cnsa2", func() {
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

		It("Should refuse a client that offers no AES-256 suite", func() {
			offer(tls.TLS_AES_128_GCM_SHA256, tls.TLS_CHACHA20_POLY1305_SHA256)
			_, err := negotiate(cnsa2Addr())
			var opErr *net.OpError
			Expect(err).To(BeAssignableToTypeOf(opErr))
			Expect(err).To(MatchError(ContainSubstring("handshake failure")))
		})

		It("Should refuse to start with GODEBUG fips140 on", func() {
			Expect(startCNSA2("GODEBUG=fips140=on")).To(And(
				HavePrefix("error: "),
				ContainSubstring("cannot run with GODEBUG fips140 on"),
			))
		})
	})

	DescribeTable("Should keep the suites of the Go runtime",
		func(mode security.KeyExchange) {
			prov := MustSucceed(security.NewProvider(security.ProviderConfig{
				FS:          certFS,
				Insecure:    new(false),
				KeyExchange: mode,
			}))
			src := MustSucceed(file.NewSource(certFS, nodeCertPath, nodeKeyPath))
			lis := MustSucceed(tls.Listen("tcp", "127.0.0.1:0", prov.TLSConfigFor(src)))
			done := make(chan struct{})
			go func() {
				defer GinkgoRecover()
				defer close(done)
				conn := MustSucceed(lis.Accept())
				Expect(conn.(*tls.Conn).Handshake()).To(Succeed())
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
