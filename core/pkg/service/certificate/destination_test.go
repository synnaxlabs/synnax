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
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	secrettestutil "github.com/synnaxlabs/synnax/pkg/service/secret/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Destination", func() {
	var (
		e       *env
		key     certificate.Key
		clients *gorp.Table[string, *device]
	)
	used := resource.ID{Type: resource.TypeDevice, Key: "a"}
	BeforeEach(func(ctx SpecContext) {
		e = newEnv(ctx, telem.Hour)
		clients = MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[string, *device]{
			DB:   e.db,
			Name: string(resource.TypeDevice),
			References: []gorp.Reference[string, *device]{
				gorp.NewKeyReference(
					gorp.KeyReferenceConfig[string, *device, certificate.Key]{
						Name:     "certificate",
						Table:    string(resource.TypeCertificate),
						OnDelete: gorp.Restrict,
						Kind:     gorp.Use,
						Targets: func(d *device) []certificate.Key {
							return []certificate.Key{d.Certificate}
						},
					},
				),
			},
		}))
	})
	stored := func() certificate.Certificate {
		GinkgoHelper()
		pem, _ := certtestutil.NewPair()
		return certificate.Certificate{Variant: certificate.StoredCertificate{
			Base: certificate.Base{Key: key, Name: "CA"}, Pem: pem,
		}}
	}
	file := func(path string, r rack.Key) certificate.Certificate {
		return certificate.Certificate{Variant: certificate.FileCertificate{
			Base: certificate.Base{Key: key, Name: "CA"}, Path: path, Rack: r,
		}}
	}
	// create stores c under a new key, and a client that uses it.
	create := func(ctx SpecContext, c func() certificate.Certificate) {
		GinkgoHelper()
		key = uuid.New()
		cert := c()
		Expect(e.db.WithTx(ctx, func(tx gorp.Tx) error {
			if err := e.svc.NewWriter(tx).Create(ctx, &cert, nil); err != nil {
				return err
			}
			return clients.NewCreate().
				Entry(&device{Key: used.Key, Certificate: key}).
				Exec(ctx, tx)
		})).To(Succeed())
	}
	redirected := func(
		ctx SpecContext,
		write func(tx gorp.Tx) error,
	) []resource.ID {
		GinkgoHelper()
		return secrettestutil.Redirected(
			ctx, e.db, e.svc.Destination(), certificate.ResourceID(key), write,
		)
	}
	apply := func(ctx SpecContext, a certificate.Action) []resource.ID {
		GinkgoHelper()
		return redirected(ctx, func(tx gorp.Tx) error {
			_, err := e.svc.NewWriter(tx).Apply(ctx, key, a)
			return err
		})
	}
	// recreate deletes the certificate and its client, then creates both again with the
	// same keys and the certificate next.
	recreate := func(ctx SpecContext, next certificate.Certificate) []resource.ID {
		GinkgoHelper()
		return redirected(ctx, func(tx gorp.Tx) error {
			if err := clients.NewDelete().
				Where(gorp.MatchKeys[string, *device](used.Key)).
				Exec(ctx, tx); err != nil {
				return err
			}
			w := e.svc.NewWriter(tx)
			if err := w.Delete(ctx, key); err != nil {
				return err
			}
			if err := w.Create(ctx, &next, nil); err != nil {
				return err
			}
			return clients.NewCreate().
				Entry(&device{Key: used.Key, Certificate: key}).
				Exec(ctx, tx)
		})
	}

	It("Should redirect the records that use a certificate with a new PEM", func(
		ctx SpecContext,
	) {
		create(ctx, stored)
		pem, _ := certtestutil.NewPair()
		Expect(apply(ctx, certificate.NewReplacePemAction(
			certificate.ReplacePemPayload{Pem: pem},
		))).To(ConsistOf(used))
	})

	It("Should redirect nothing when a certificate gets a new name", func(
		ctx SpecContext,
	) {
		create(ctx, stored)
		Expect(apply(ctx, certificate.NewSetAction(certificate.SetPayload{
			Path: []string{"name"}, Value: "Plant CA",
		}))).To(BeEmpty())
	})

	It("Should redirect nothing when a rack refreshes the details of a file", func(
		ctx SpecContext,
	) {
		create(ctx, func() certificate.Certificate {
			return file("/certs/ca.pem", coreRack)
		})
		Expect(redirected(ctx, func(tx gorp.Tx) error {
			return e.svc.NewWriter(tx).Refresh(
				ctx, key, certificate.Details{Subject: "CN=Plant"},
			)
		})).To(BeEmpty())
	})

	It("Should redirect the records when a file replaces a stored PEM", func(
		ctx SpecContext,
	) {
		create(ctx, stored)
		Expect(recreate(ctx, file("/certs/ca.pem", coreRack))).To(ConsistOf(used))
	})

	DescribeTable("Should compare a file certificate made again with the same key",
		func(ctx SpecContext, next func() certificate.Certificate, redirects bool) {
			create(ctx, func() certificate.Certificate {
				return file("/certs/ca.pem", coreRack)
			})
			holders := recreate(ctx, next())
			if redirects {
				Expect(holders).To(ConsistOf(used))
			} else {
				Expect(holders).To(BeEmpty())
			}
		},
		Entry("a stored PEM", stored, true),
		Entry("another path", func() certificate.Certificate {
			return file("/certs/other.pem", coreRack)
		}, true),
		Entry("another rack", func() certificate.Certificate {
			return file("/certs/ca.pem", otherRack)
		}, true),
		Entry("the same file", func() certificate.Certificate {
			return file("/certs/ca.pem", coreRack)
		}, false),
	)
})
