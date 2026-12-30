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
	"encoding/pem"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"testing/fstest"
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
)

var _ = Describe("Reveal", func() {
	var (
		e       *env
		key     []byte
		pemText string
		logs    *observer.ObservedLogs
	)
	BeforeEach(func(ctx SpecContext) {
		k := newKey()
		key = encodeKey(k)
		pemText = newCertificate(k, "plc", time.Hour)
		e = newStore(ctx, secret.ServiceConfig{
			Folder: fstest.MapFS{"client.pem": {Data: key}},
		})
		core, observed := observer.New(zap.WarnLevel)
		logs = observed
		e.open(ctx, telem.Hour, certificate.ServiceConfig{
			Instrumentation: alamos.New("test", alamos.WithLogger(MustSucceed(
				alamos.NewLogger(alamos.LoggerConfig{ZapLogger: zap.New(core)}),
			))),
		})
	})
	keyOf := func(c certificate.Certificate) certificate.Key { return c.Base().Key }
	// atPath returns a file certificate on rack r whose chain is at path.
	atPath := func(r rack.Key, path string) certificate.Certificate {
		GinkgoHelper()
		c := file("Plant", r)
		variant := fileOf(c)
		variant.Path = path
		c.Variant = variant
		return c
	}
	// holding returns a file certificate on the Core's rack whose file holds data.
	holding := func(data []byte) certificate.Certificate {
		GinkgoHelper()
		path := filepath.Join(GinkgoT().TempDir(), "cert.pem")
		Expect(os.WriteFile(path, data, 0o600)).To(Succeed())
		return atPath(coreRack, path)
	}
	// onDisk returns a file certificate on rack r whose chain is in a file.
	onDisk := func(r rack.Key) certificate.Certificate {
		GinkgoHelper()
		c := holding([]byte(pemText))
		return atPath(r, fileOf(c).Path)
	}
	// chainOf returns the chain that Reveal returns for c.
	chainOf := func(ctx SpecContext, c certificate.Certificate) []byte {
		GinkgoHelper()
		c = e.create(ctx, c, nil)
		return MustSucceed(e.svc.Reveal(ctx, e.db, keyOf(c)))[keyOf(c)].Chain
	}

	It("Should return the chain and private key of a stored certificate", func(
		ctx SpecContext,
	) {
		c := e.create(ctx, stored("PLC", pemText), key)
		Expect(e.svc.Reveal(ctx, e.db, keyOf(c))).To(Equal(
			map[certificate.Key]certificate.PEM{
				keyOf(c): {Chain: []byte(pemText), PrivateKey: key},
			},
		))
	})
	It("Should return no private key for a stored certificate without one", func(
		ctx SpecContext,
	) {
		c := e.create(ctx, stored("CA", pemText), nil)
		Expect(e.svc.Reveal(ctx, e.db, keyOf(c))).To(Equal(
			map[certificate.Key]certificate.PEM{keyOf(c): {Chain: []byte(pemText)}},
		))
	})
	It("Should read a file certificate of the Core's rack and its private key", func(
		ctx SpecContext,
	) {
		c := onDisk(coreRack)
		variant := fileOf(c)
		variant.PrivateKeyFile = new("client.pem")
		c.Variant = variant
		c = e.create(ctx, c, nil)
		Expect(e.svc.Reveal(ctx, e.db, keyOf(c))).To(Equal(
			map[certificate.Key]certificate.PEM{
				keyOf(c): {Chain: []byte(pemText), PrivateKey: key},
			},
		))
	})
	It("Should return a DER certificate file as PEM", func(ctx SpecContext) {
		block, _ := pem.Decode([]byte(pemText))
		Expect(chainOf(ctx, holding(block.Bytes))).To(Equal([]byte(pemText)))
	})
	It("Should keep only the certificates of a PEM file", func(ctx SpecContext) {
		data := "comment\n" + string(key) + pemText
		Expect(chainOf(ctx, holding([]byte(data)))).To(Equal([]byte(pemText)))
	})
	// expectLogged expects one log entry with message, with the string fields and an
	// error that cause matches.
	expectLogged := func(
		message string,
		fields map[string]string,
		cause OmegaMatcher,
	) {
		GinkgoHelper()
		matchers := []OmegaMatcher{
			HaveField("Context", ContainElement(HaveField("Interface", cause))),
		}
		for k, v := range fields {
			matchers = append(matchers,
				HaveField("ContextMap()", HaveKeyWithValue(k, v)))
		}
		Expect(logs.FilterMessage(message).All()).To(ConsistOf(SatisfyAll(matchers...)))
	}
	DescribeTable(
		"Should log why it cannot read a path, and return the same error for "+
			"each cause",
		func(ctx SpecContext, path func() string, cause OmegaMatcher) {
			c := e.create(ctx, atPath(coreRack, path()), nil)
			Expect(e.svc.Reveal(ctx, e.db, keyOf(c))).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(fmt.Sprintf(
					`read certificate "Plant": the Core cannot read a certificate from `+
						"`%s`. Make sure that the file exists, that the user who runs "+
						"the Core can read it, and that it is a PEM or DER certificate "+
						"of at most 1 MiB. The log of the Core gives the cause",
					fileOf(c).Path,
				)),
			))
			expectLogged(
				"failed to read a certificate file",
				map[string]string{"name": "Plant", "path": fileOf(c).Path},
				cause,
			)
		},
		Entry("a missing file", func() string {
			return filepath.Join(GinkgoT().TempDir(), "missing.pem")
		}, MatchError(fs.ErrNotExist)),
		Entry("a folder", func() string { return GinkgoT().TempDir() },
			MatchError(ContainSubstring("is not a regular file"))),
		Entry("a file with no permission", func() string {
			if runtime.GOOS == "windows" {
				Skip("Windows gives a file no read permission")
			}
			if os.Geteuid() == 0 {
				Skip("root reads every file")
			}
			path := fileOf(holding([]byte(pemText))).Path
			Expect(os.Chmod(path, 0)).To(Succeed())
			return path
		}, MatchError(fs.ErrPermission)),
		Entry("a file with no certificate", func() string {
			return fileOf(holding([]byte("not a certificate"))).Path
		}, MatchError(ContainSubstring("holds no certificate"))),
		Entry("a file larger than 1 MiB", func() string {
			data := append([]byte(pemText), make([]byte, 1<<20)...)
			return fileOf(holding(data)).Path
		}, MatchError(ContainSubstring("is larger than 1048576 bytes"))),
	)
	It("Should log why it cannot read a private key file", func(ctx SpecContext) {
		c := onDisk(coreRack)
		variant := fileOf(c)
		variant.PrivateKeyFile = new("missing.pem")
		c.Variant = variant
		c = e.create(ctx, c, nil)
		Expect(e.svc.Reveal(ctx, e.db, keyOf(c))).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(`read certificate "Plant": the Core cannot read the private `+
				"key file `missing.pem`. Make sure that the Core has a secrets "+
				"folder, that the folder holds the file, and that the user who runs "+
				"the Core can read it. The log of the Core gives the cause"),
		))
		expectLogged(
			"failed to read a private key file",
			map[string]string{"name": "Plant", "file": "missing.pem"},
			MatchError(fs.ErrNotExist),
		)
	})
	It("Should refuse a file certificate of another rack", func(ctx SpecContext) {
		c := e.create(ctx, onDisk(otherRack), nil)
		Expect(e.svc.Reveal(ctx, e.db, keyOf(c))).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring(
				`read certificate "Plant": certificate is a file of rack 2`,
			)),
		))
	})
	It("Should return not found for a missing certificate", func(ctx SpecContext) {
		Expect(e.svc.Reveal(ctx, e.db, uuid.New())).Error().
			To(MatchError(query.ErrNotFound))
	})
})
