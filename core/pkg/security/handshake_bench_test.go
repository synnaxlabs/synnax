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
	"io"
	"net"
	"testing"

	"github.com/onsi/gomega"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/synnax/pkg/security"
	"github.com/synnaxlabs/synnax/pkg/security/cert"
	"github.com/synnaxlabs/synnax/pkg/security/cert/file"
	"github.com/synnaxlabs/synnax/pkg/security/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
)

// benchCerts writes a CA and a node certificate to a new file system. It returns the
// file system, a pool of the CA, and the source of the node certificate.
func benchCerts(b *testing.B) (xfs.FS, *x509.CertPool, cert.Source) {
	b.Helper()
	gomega.RegisterTestingT(b)
	certFS := xfs.NewMem()
	testutil.GenerateCerts(certFS)
	loader, err := cert.NewLoader(cert.LoaderConfig{FS: certFS})
	if err != nil {
		b.Fatal(err)
	}
	cas, err := loader.LoadCAs()
	if err != nil {
		b.Fatal(err)
	}
	roots := x509.NewCertPool()
	for _, ca := range cas {
		roots.AddCert(ca)
	}
	src, err := file.NewSource(
		alamos.Instrumentation{},
		certFS,
		nodeCertPath,
		nodeKeyPath,
	)
	if err != nil {
		b.Fatal(err)
	}
	return certFS, roots, src
}

// BenchmarkHandshake measures a full TLS 1.3 handshake between a Go client and a
// listener config of the provider, over an in-memory pipe. The provider logs at the
// info level, as a Core does by default.
func BenchmarkHandshake(b *testing.B) {
	certFS, roots, src := benchCerts(b)
	logger, err := alamos.NewLogger(alamos.LoggerConfig{
		ZapLogger: zap.New(zapcore.NewCore(
			zapcore.NewJSONEncoder(zap.NewProductionEncoderConfig()),
			zapcore.AddSync(io.Discard),
			zapcore.InfoLevel,
		)),
	})
	if err != nil {
		b.Fatal(err)
	}
	run := func(b *testing.B, mode security.KeyExchange, group tls.CurveID) {
		b.Helper()
		prov, err := security.NewProvider(security.ProviderConfig{
			FS:              certFS,
			Instrumentation: alamos.New("security", alamos.WithLogger(logger)),
			Insecure:        new(false),
			KeyExchange:     mode,
		})
		if err != nil {
			b.Fatal(err)
		}
		serverCfg := prov.TLSConfigFor(src)
		clientCfg := &tls.Config{
			RootCAs:          roots,
			ServerName:       "localhost",
			CurvePreferences: []tls.CurveID{group},
		}
		b.ReportAllocs()
		for b.Loop() {
			clientConn, serverConn := net.Pipe()
			errs := make(chan error, 1)
			go func() {
				errs <- tls.Server(serverConn, serverCfg).HandshakeContext(b.Context())
			}()
			if err := tls.Client(clientConn, clientCfg).
				HandshakeContext(b.Context()); err != nil {
				b.Fatal(err)
			}
			if err := <-errs; err != nil {
				b.Fatal(err)
			}
			if err := clientConn.Close(); err != nil {
				b.Fatal(err)
			}
			if err := serverConn.Close(); err != nil {
				b.Fatal(err)
			}
		}
	}
	b.Run("any/X25519", func(b *testing.B) {
		run(b, security.KeyExchangeAny, tls.X25519)
	})
	b.Run("any/X25519MLKEM768", func(b *testing.B) {
		run(b, security.KeyExchangeAny, tls.X25519MLKEM768)
	})
	b.Run("hybrid/X25519MLKEM768", func(b *testing.B) {
		run(b, security.KeyExchangeHybrid, tls.X25519MLKEM768)
	})
}
