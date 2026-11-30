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
	// onDisk returns a file certificate on rack r whose chain is in a file.
	onDisk := func(r rack.Key) certificate.Certificate {
		path := filepath.Join(GinkgoT().TempDir(), "cert.pem")
		Expect(os.WriteFile(path, []byte(pemText), 0o600)).To(Succeed())
		c := file("Plant", r)
		variant := fileOf(c)
		variant.CertificatePath = path
		c.Variant = variant
		return c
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
