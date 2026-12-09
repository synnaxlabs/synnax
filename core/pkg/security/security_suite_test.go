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
	"io"
	"log"
	"net"
	"os"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/security"
	"github.com/synnaxlabs/synnax/pkg/security/cert/file"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/testutil"
)

// serverCertsEnv names the certificate folder of a test binary that runs as a cnsa2
// Core in its own process. The cnsa2 Core changes the TLS 1.3 cipher suite lists of
// the process, so a client in the spec process still offers the default lists.
const serverCertsEnv = "SYNNAX_SECURITY_TEST_CNSA2_CERTS"

func TestSecurity(t *testing.T) {
	if dir := os.Getenv(serverCertsEnv); dir != "" {
		if err := serveCNSA2(dir); err != nil {
			t.Fatal(err)
		}
		return
	}
	RegisterFailHandler(Fail)
	msgpack.RegisterUUID()
	RunSpecs(t, "Security Suite", SuiteConfig())
}

// serveCNSA2 starts a cnsa2 listener with the certificates in dir. It writes the
// listener address, or the error of the provider, as one line on stdout. It then
// serves until stdin closes.
func serveCNSA2(dir string) error {
	certFS, err := xfs.Default.Sub(dir)
	if err != nil {
		return err
	}
	prov, err := security.NewProvider(security.ProviderConfig{
		FS:          certFS,
		Insecure:    new(false),
		KeyExchange: security.KeyExchangeCNSA2,
	})
	if err != nil {
		_, wErr := io.WriteString(os.Stdout, "error: "+err.Error()+"\n")
		return wErr
	}
	src, err := file.NewSource(certFS, nodeCertPath, nodeKeyPath)
	if err != nil {
		return err
	}
	lis, err := tls.Listen("tcp", "127.0.0.1:0", prov.TLSConfigFor(src))
	if err != nil {
		return err
	}
	if _, err = io.WriteString(
		os.Stdout,
		"addr: "+lis.Addr().String()+"\n",
	); err != nil {
		return errors.Combine(err, lis.Close())
	}
	go acceptAll(lis)
	_, err = io.Copy(io.Discard, os.Stdin)
	return errors.Combine(err, lis.Close())
}

// acceptAll runs the handshake of each connection on lis, then closes it. The client
// in the spec process checks the result, so this process only logs errors.
func acceptAll(lis net.Listener) {
	for {
		conn, err := lis.Accept()
		if err != nil {
			return
		}
		go func() {
			if err := conn.(*tls.Conn).Handshake(); err != nil {
				log.Print(err)
			}
			if err := conn.Close(); err != nil {
				log.Print(err)
			}
		}()
	}
}

const (
	nodeCertPath = "/usr/local/synnax/certs/node.crt"
	nodeKeyPath  = "/usr/local/synnax/certs/node.key"
)

var _ = ShouldNotLeakGoroutinesPerSpec()

// The check runs after the cleanup of each spec, so no spec can leave the TLS 1.3
// cipher suite lists of the process changed for the next spec.
var _ = BeforeEach(func() {
	DeferCleanup(func() {
		suites, suitesNoAES := security.TLS13Suites()
		wantSuites, wantSuitesNoAES := security.DefaultTLS13Suites()
		Expect(suites).To(Equal(wantSuites), "a spec left the TLS 1.3 suites changed")
		Expect(suitesNoAES).To(Equal(wantSuitesNoAES))
	})
})
