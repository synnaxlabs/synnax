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
	"io/fs"
	"os"
	"path/filepath"
	"testing/fstest"
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Reveal", func() {
	var (
		e       *env
		key     []byte
		pemText string
	)
	BeforeEach(func(ctx SpecContext) {
		k := newKey()
		key = encodeKey(k)
		pemText = newCertificate(k, "plc", time.Hour)
		e = newStore(ctx, secret.ServiceConfig{
			Folder: fstest.MapFS{"client.pem": {Data: key}},
		})
		e.open(ctx, telem.Hour)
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
	It("Should fail for a file certificate whose file does not exist", func(
		ctx SpecContext,
	) {
		c := e.create(ctx, file("Plant", coreRack), nil)
		Expect(e.svc.Reveal(ctx, e.db, keyOf(c))).Error().To(SatisfyAll(
			MatchError(fs.ErrNotExist),
			MatchError(ContainSubstring(`read certificate "Plant"`)),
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
	It("Should keep each certificate that follows a byte order mark", func(
		ctx SpecContext,
	) {
		data := "\uFEFF" + pemText + "\uFEFF" + pemText
		Expect(chainOf(ctx, holding([]byte(data)))).To(Equal([]byte(pemText + pemText)))
	})
	DescribeTable("Should refuse a file that holds no whole certificate",
		func(ctx SpecContext, data func() []byte, msg string) {
			c := e.create(ctx, holding(data()), nil)
			Expect(e.svc.Reveal(ctx, e.db, keyOf(c))).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(fileOf(c).Path+msg)),
				MatchError(Not(ContainSubstring("x509"))),
			))
		},
		Entry("text", func() []byte { return []byte("not a certificate") },
			" must be a certificate in PEM or DER format"),
		Entry("a cut PEM certificate", func() []byte { return []byte(pemText[:200]) },
			" is damaged or incomplete. Copy the whole certificate again."),
		Entry("a cut DER certificate", func() []byte {
			block, _ := pem.Decode([]byte(pemText))
			return block.Bytes[:len(block.Bytes)-16]
		}, " is damaged or incomplete. Copy the whole certificate again."),
	)
	It("Should keep the whole certificates of a file that also holds a cut one", func(
		ctx SpecContext,
	) {
		data := pemText[:200] + "\n" + pemText
		Expect(chainOf(ctx, holding([]byte(data)))).To(Equal([]byte(pemText)))
	})
	It("Should refuse a path that is not a regular file", func(ctx SpecContext) {
		c := e.create(ctx, atPath(coreRack, GinkgoT().TempDir()), nil)
		Expect(e.svc.Reveal(ctx, e.db, keyOf(c))).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("is not a regular file")),
		))
	})
	It("Should refuse a file larger than 1 MiB", func(ctx SpecContext) {
		data := append([]byte(pemText), make([]byte, 1<<20)...)
		c := e.create(ctx, holding(data), nil)
		Expect(e.svc.Reveal(ctx, e.db, keyOf(c))).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("is larger than 1048576 bytes")),
		))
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
