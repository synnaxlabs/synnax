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
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/x/encoding/orc"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
)

// device is an entry that names one certificate.
type device struct {
	Key         string          `json:"key"`
	Certificate certificate.Key `json:"certificate"`
}

func (d device) GorpKey() string { return d.Key }

func (d device) EncodeOrc(w *orc.Writer) error {
	w.String(d.Key)
	w.Write(d.Certificate[:])
	return nil
}

func (d *device) DecodeOrc(r *orc.Reader) (err error) {
	if d.Key, err = r.String(); err != nil {
		return err
	}
	_, err = r.Read(d.Certificate[:])
	return err
}

var _ = Describe("Service", func() {
	var (
		e       *env
		devices *gorp.Table[string, *device]
		pemText string
	)
	BeforeEach(func(ctx SpecContext) {
		e = newEnv(ctx, 0)
		pemText = newCertificate(newKey(), "plant", 24*time.Hour)
		devices = MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[string, *device]{
			DB:   e.db,
			Name: "device",
			References: []gorp.Reference[string, *device]{
				gorp.NewKeyReference(
					gorp.KeyReferenceConfig[string, *device, certificate.Key]{
						Name:     "certificate",
						Table:    "certificate",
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
	create := func(ctx SpecContext, c certificate.Certificate) error {
		return devices.NewCreate().
			Entry(&device{Key: "d1", Certificate: c.Base().Key}).
			Exec(ctx, e.db)
	}
	d1 := resource.ID{Type: "device", Key: "d1"}

	Describe("Resources", func() {
		It("Should keep a certificate that an entry uses with no pin in view", func(
			ctx SpecContext,
		) {
			c := e.create(ctx, stored("Server", pemText), nil)
			Expect(create(ctx, c)).To(Succeed())
			Expect(e.svc.Resources().Placed(ctx, e.db)).To(HaveExactElements(SatisfyAll(
				HaveField("ID", c.ResourceID()), HaveField("Internal", false),
			)))
		})
	})

	Describe("Uses", func() {
		It("Should return no device for a certificate that nothing references",
			func(ctx SpecContext) {
				c := e.create(ctx, stored("Server", pemText), nil)
				Expect(e.svc.Uses(ctx, e.db, c.Base().Key)).ToNot(ContainElement(d1))
			},
		)
		It("Should return each record that references the certificate",
			func(ctx SpecContext) {
				c := e.create(ctx, stored("Server", pemText), nil)
				Expect(create(ctx, c)).To(Succeed())
				Expect(e.svc.Uses(ctx, e.db, c.Base().Key)).To(ContainElement(d1))
			},
		)
	})

	Describe("OwnedSecrets", func() {
		owned := func(ctx SpecContext, certs ...certificate.Certificate) []secret.Key {
			GinkgoHelper()
			return MustSucceed(e.svc.OwnedSecrets(ctx, e.db, lo.Map(
				certs,
				func(c certificate.Certificate, _ int) certificate.Key {
					return c.Base().Key
				},
			)...))
		}
		withKey := func(ctx SpecContext, name string) certificate.Certificate {
			GinkgoHelper()
			key := newKey()
			return e.create(
				ctx,
				stored(name, newCertificate(key, "a", time.Hour)),
				encodeKey(key),
			)
		}
		// share makes a certificate named name use the secret of c.
		share := func(
			ctx SpecContext,
			c certificate.Certificate,
			name string,
		) certificate.Certificate {
			GinkgoHelper()
			other := storedOf(c)
			other.Key, other.Name = uuid.New(), name
			shared := certificate.Certificate{Variant: other}
			Expect(gorp.WrapWriter[certificate.Key, *certificate.Certificate](e.db).
				Set(ctx, &shared)).To(Succeed())
			return shared
		}

		It("Should return the secret that a create made for the private key", func(
			ctx SpecContext,
		) {
			c, numbered := withKey(ctx, "Plant"), e.createNumbered(ctx, "Line")
			Expect(owned(ctx, c, numbered)).To(ConsistOf(
				*storedOf(c).PrivateKey, *storedOf(numbered).PrivateKey,
			))
		})
		It("Should return nothing for a certificate without a private key", func(
			ctx SpecContext,
		) {
			Expect(owned(ctx, e.create(ctx, stored("Plant", pemText), nil))).
				To(BeEmpty())
			Expect(owned(ctx, e.create(ctx, file("Rig", coreRack), nil))).To(BeEmpty())
		})
		It("Should return nothing for a missing certificate", func(ctx SpecContext) {
			Expect(e.svc.OwnedSecrets(ctx, e.db, uuid.New())).To(BeEmpty())
		})
		It("Should not return a secret that a person renamed", func(ctx SpecContext) {
			c := withKey(ctx, "Plant")
			Expect(e.db.WithTx(ctx, func(tx gorp.Tx) error {
				return e.secrets.NewWriter(tx).
					Rename(ctx, *storedOf(c).PrivateKey, "Shared key")
			})).To(Succeed())
			Expect(owned(ctx, c)).To(BeEmpty())
		})
		It("Should return a secret that two certificates share only for both", func(
			ctx SpecContext,
		) {
			c := withKey(ctx, "Plant")
			other := share(ctx, c, "Plant (1)")
			Expect(owned(ctx, c)).To(BeEmpty())
			Expect(owned(ctx, other)).To(BeEmpty())
			Expect(owned(ctx, c, other)).
				To(Equal([]secret.Key{*storedOf(c).PrivateKey}))
		})
	})

	Describe("HasPrivateKey", func() {
		hasPrivateKey := func(ctx SpecContext, c certificate.Certificate) bool {
			GinkgoHelper()
			return MustSucceed(e.svc.HasPrivateKey(ctx, e.db, c.Base().Key))
		}
		It("Should report a stored certificate with a private key", func(
			ctx SpecContext,
		) {
			key := newKey()
			pemText := newCertificate(key, "client", 24*time.Hour)
			c := e.create(ctx, stored("Client", pemText), encodeSEC1Key(key))
			Expect(hasPrivateKey(ctx, c)).To(BeTrue())
		})
		It("Should report a stored certificate without a private key", func(
			ctx SpecContext,
		) {
			c := e.create(ctx, stored("Server", pemText), nil)
			Expect(hasPrivateKey(ctx, c)).To(BeFalse())
		})
		It("Should report a file certificate with a private key file", func(
			ctx SpecContext,
		) {
			c := file("Client", coreRack)
			f, ok := c.Variant.(certificate.FileCertificate)
			Expect(ok).To(BeTrue())
			f.PrivateKeyFile = new("client.pem")
			c.Variant = f
			Expect(hasPrivateKey(ctx, e.create(ctx, c, nil))).To(BeTrue())
		})
		It("Should report a file certificate without a private key file", func(
			ctx SpecContext,
		) {
			Expect(hasPrivateKey(ctx, e.create(ctx, file("Client", coreRack), nil))).
				To(BeFalse())
		})
		It("Should return query.ErrNotFound for a certificate that does not exist",
			func(ctx SpecContext) {
				Expect(e.svc.HasPrivateKey(ctx, e.db, uuid.New())).
					Error().To(MatchError(query.ErrNotFound))
			},
		)
	})
})
