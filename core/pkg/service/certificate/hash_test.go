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
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	certtestutil "github.com/synnaxlabs/synnax/pkg/service/certificate/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/x/content"
	"github.com/synnaxlabs/x/telem"
)

var _ = Describe("Hash", func() {
	var (
		e          *env
		pem        string
		privateKey string
	)
	BeforeEach(func(ctx SpecContext) {
		e = newEnv(ctx, telem.Hour)
		pem, privateKey = certtestutil.NewPair()
	})

	hash := func(ctx SpecContext, keys ...certificate.Key) string {
		GinkgoHelper()
		h := content.NewHash()
		Expect(e.svc.Hash(ctx, e.db, &h, keys...)).To(Succeed())
		return h.Sum()
	}
	apply := func(ctx SpecContext, key certificate.Key, a certificate.Action) {
		GinkgoHelper()
		Expect(e.write(ctx, func(w certificate.Writer) error {
			_, err := w.Apply(ctx, key, a)
			return err
		})).To(Succeed())
	}

	It("Should read the certificate and secret tables", func() {
		Expect(certificate.HashedTables()).
			To(ConsistOf("certificate", "secret"))
	})

	It("Should change when the chain of a stored certificate is replaced", func(
		ctx SpecContext,
	) {
		key := e.create(ctx, stored("Plant CA", pem), nil).Base().Key
		before := hash(ctx, key)
		next, _ := certtestutil.NewPair()
		apply(ctx, key, certificate.NewReplacePemAction(
			certificate.ReplacePemPayload{Pem: next},
		))
		Expect(hash(ctx, key)).ToNot(Equal(before))
	})

	It("Should change when the private key of a stored certificate is replaced", func(
		ctx SpecContext,
	) {
		c := e.create(ctx, stored("Plant", pem), []byte(privateKey))
		before := hash(ctx, c.Base().Key)
		e.advance(telem.Second)
		Expect(e.db.WithTx(ctx, func(tx gorp.Tx) error {
			_, err := e.secrets.NewWriter(tx).Apply(
				ctx,
				*storedOf(c).PrivateKey,
				secret.NewReplaceValueAction(
					secret.ReplaceValuePayload{Value: privateKey},
				),
			)
			return err
		})).To(Succeed())
		Expect(hash(ctx, c.Base().Key)).ToNot(Equal(before))
	})

	It("Should not change when a certificate is renamed", func(ctx SpecContext) {
		key := e.create(ctx, stored("Plant", pem), []byte(privateKey)).Base().Key
		before := hash(ctx, key)
		apply(ctx, key, certificate.NewSetAction(
			certificate.SetPayload{Path: []string{"name"}, Value: "Line"},
		))
		Expect(hash(ctx, key)).To(Equal(before))
	})

	It("Should not change when a rack saves the details of a file", func(
		ctx SpecContext,
	) {
		key := e.create(ctx, file("Plant", coreRack), nil).Base().Key
		before := hash(ctx, key)
		Expect(e.write(ctx, func(w certificate.Writer) error {
			return w.Refresh(ctx, key, certificate.Details{Subject: "CN=plant"})
		})).To(Succeed())
		Expect(hash(ctx, key)).To(Equal(before))
	})

	It("Should hash a missing certificate apart from one that exists", func(
		ctx SpecContext,
	) {
		key := e.create(ctx, file("Plant", coreRack), nil).Base().Key
		Expect(hash(ctx, uuid.New())).ToNot(Equal(hash(ctx, key)))
	})
})
