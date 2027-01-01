// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package certificate_test

import (
	"crypto/elliptic"
	"os"
	"path/filepath"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/synnax/pkg/security/cert"
	certfile "github.com/synnaxlabs/synnax/pkg/security/cert/file"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// rsa1024CertPath and rsa1024KeyPath hold a self-signed certificate with a 1024-bit RSA
// key and its key, fixed so that no spec makes a short key.
const (
	rsa1024CertPath = "testdata/rsa1024_cert.pem"
	rsa1024KeyPath  = "testdata/rsa1024_key.pem"
)

var _ = Describe("Refused", func() {
	var dir string
	BeforeEach(func() { dir = GinkgoT().TempDir() })

	// withCA returns an env whose CA file holds caPEM.
	withCA := func(ctx SpecContext, caPEM string) *env {
		GinkgoHelper()
		Expect(
			os.WriteFile(filepath.Join(dir, "ca.crt"), []byte(caPEM), 0o600),
		).To(Succeed())
		return newEnv(ctx, telem.Hour, certificate.ServiceConfig{
			CA: MustSucceed(cert.NewLoader(cert.LoaderConfig{CertsDir: dir})),
		})
	}
	names := func(ctx SpecContext, e *env, fips bool) []string {
		GinkgoHelper()
		refused := MustSucceed(e.svc.Refused(ctx, e.db, fips))
		out := make([]string, len(refused))
		for i, r := range refused {
			out[i] = r.Name + ": " + r.Reason
		}
		return out
	}
	rsa1024PEM := func() string {
		GinkgoHelper()
		return string(MustSucceed(os.ReadFile(rsa1024CertPath)))
	}
	ecCA := func(curve elliptic.Curve) string {
		GinkgoHelper()
		_, caPEM := newCA(newCurveKey(curve))
		return caPEM
	}

	It("Should name a CA with a short RSA key in both modes", func(ctx SpecContext) {
		e := withCA(ctx, rsa1024PEM())
		for _, fips := range []bool{false, true} {
			Expect(names(ctx, e, fips)).To(ConsistOf(And(
				HavePrefix("CA certificate "),
				ContainSubstring("1024 bits, under 2048"),
			)))
		}
	})

	It("Should name a CA on P-224 only in FIPS mode", func(ctx SpecContext) {
		e := withCA(ctx, ecCA(elliptic.P224()))
		Expect(names(ctx, e, false)).To(BeEmpty())
		Expect(names(ctx, e, true)).
			To(ConsistOf(ContainSubstring("ECDSA curve P-224")))
	})

	It("Should not name a CA on P-256", func(ctx SpecContext) {
		e := withCA(ctx, ecCA(elliptic.P256()))
		Expect(names(ctx, e, true)).To(BeEmpty())
	})

	It("Should name a stored certificate with a short RSA key", func(ctx SpecContext) {
		e := newEnv(ctx, telem.Hour)
		e.create(ctx, stored("Plant", rsa1024PEM()), nil)
		e.create(
			ctx,
			stored("Good", newCertificate(newKey(), "good", 24*time.Hour)),
			nil,
		)
		e.create(ctx, file("On a rack", coreRack), nil)
		Expect(names(ctx, e, false)).To(ConsistOf(And(
			HavePrefix("stored certificate Plant"),
			ContainSubstring("1024 bits"),
		)))
	})

	It("Should name a listener certificate with a short RSA key", func(
		ctx SpecContext,
	) {
		src := MustSucceed(
			certfile.NewSource(
				alamos.Instrumentation{},
				xfs.Default,
				rsa1024CertPath,
				rsa1024KeyPath,
			),
		)
		e := newEnv(ctx, telem.Hour, certificate.ServiceConfig{
			Listeners: []certificate.Listener{{Address: "localhost:9090", Source: src}},
		})
		Expect(names(ctx, e, false)).To(ConsistOf(And(
			HavePrefix("certificate of localhost:9090"),
			ContainSubstring("1024 bits"),
		)))
	})
})
