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
	"encoding/json/v2"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	certtestutil "github.com/synnaxlabs/synnax/pkg/service/certificate/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/certificate/versions"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	. "github.com/synnaxlabs/synnax/pkg/service/imex/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("ImEx", func() {
	var e *env
	BeforeEach(func(ctx SpecContext) { e = newEnv(ctx, telem.Hour) })
	read := func(body map[string]any) imex.Envelope {
		GinkgoHelper()
		body["version"], body["type"] = versions.Latest, "certificate"
		var env imex.Envelope
		Expect(json.Unmarshal(MustSucceed(json.Marshal(body)), &env)).To(Succeed())
		return env
	}
	storedFile := func(name, pem string, key *secret.Key) imex.Envelope {
		GinkgoHelper()
		body := map[string]any{"name": name, "source": "stored", "pem": pem}
		if key != nil {
			body["private_key"] = key.String()
		}
		return read(body)
	}
	pathFile := func(name, path string) imex.Envelope {
		GinkgoHelper()
		return read(map[string]any{"name": name, "source": "file", "path": path})
	}
	importOne := func(
		ctx SpecContext,
		env imex.Envelope,
		opts imex.ImportOptions,
	) (id resource.ID, err error) {
		write, err := e.svc.Decode(ctx, env)
		if err != nil {
			return resource.ID{}, err
		}
		opts.Tree = true
		err = e.db.WithTx(ctx, func(tx gorp.Tx) error {
			id, err = write(ctx, tx, opts)
			return err
		})
		return id, err
	}
	create := func(
		ctx SpecContext,
		variant certificate.CertificateVariant,
		privateKey string,
	) certificate.Certificate {
		GinkgoHelper()
		c := certificate.Certificate{Variant: variant}
		Expect(e.db.WithTx(ctx, func(tx gorp.Tx) error {
			return e.svc.NewWriter(tx).Create(ctx, &c, []byte(privateKey))
		})).To(Succeed())
		return c
	}
	createSecret := func(ctx SpecContext, name, value string) secret.Key {
		GinkgoHelper()
		s := secret.Secret{Variant: secret.StoredSecret{Base: secret.Base{Name: name}}}
		Expect(e.db.WithTx(ctx, func(tx gorp.Tx) error {
			return e.secrets.NewWriter(tx).Create(ctx, &s, []byte(value))
		})).To(Succeed())
		return s.Base().Key
	}
	retrieve := func(ctx SpecContext, id resource.ID) certificate.Certificate {
		GinkgoHelper()
		var c certificate.Certificate
		Expect(e.svc.NewRetrieve().
			Where(certificate.MatchKeys(MustSucceed(uuid.Parse(id.Key)))).
			Entry(&c).
			Exec(ctx, e.db)).To(Succeed())
		return c
	}
	stored := func(name, pem string) certificate.StoredCertificate {
		return certificate.StoredCertificate{
			Name: name, Pem: pem,
		}
	}

	It("Should report the form of its files", func() {
		Expect(e.svc.Type()).To(Equal(resource.TypeCertificate))
		Expect(e.svc.Match(map[string]any{"name": "Main"})).To(BeFalse())
		Expect(e.svc.RequiresLinks()).To(BeFalse())
		Expect(e.svc.Format("")).To(SatisfyAll(
			HaveField("Type", resource.TypeCertificate),
			HaveField("Version", versions.Latest),
			HaveField("Links", ContainElement(SatisfyAll(
				HaveField("Path", "private_key"),
				HaveField("Type", resource.TypeSecret),
			))),
			HaveField("Updates", true),
		))
	})

	It("Should refuse a file that is not in a tree", func(ctx SpecContext) {
		pem, _ := certtestutil.NewPair()
		write := MustSucceed(e.svc.Decode(ctx, storedFile("Plant", pem, nil)))
		tx := DeferClose(e.db.OpenTx())
		Expect(write(ctx, tx, imex.ImportOptions{})).Error().
			To(MatchError(ContainSubstring("cannot be imported by itself")))
	})

	Describe("Export", func() {
		It("Should hold the chain and the secret, and neither key nor details", func(
			ctx SpecContext,
		) {
			pem, key := certtestutil.NewPair()
			c := create(ctx, stored("Plant", pem), key)
			env := MustSucceed(e.svc.Export(ctx, e.db, c.ResourceID()))
			text := string(MustSucceed(json.Marshal(env)))
			Expect(text).ToNot(ContainSubstring("PRIVATE KEY"))
			read := WireRoundTrip(env)
			body := MustSucceed(read.Decode[map[string]any]())
			Expect(body).To(SatisfyAll(
				HaveKeyWithValue("source", "stored"),
				HaveKeyWithValue("pem", pem),
				HaveKey("private_key"),
				Not(HaveKey("details")),
			))
		})

		It("Should hold the path of a file certificate, and no rack", func(
			ctx SpecContext,
		) {
			c := create(ctx, certificate.FileCertificate{
				Name: "Plant",
				Path: "plant.pem",
				Rack: otherRack,
			}, "")
			env := WireRoundTrip(
				MustSucceed(e.svc.Export(ctx, e.db, c.ResourceID())),
			)
			Expect(MustSucceed(env.Decode[map[string]any]())).To(SatisfyAll(
				HaveKeyWithValue("source", "file"),
				HaveKeyWithValue("path", "plant.pem"),
				Not(HaveKey("rack")),
			))
		})
	})

	Describe("Import of a new record", func() {
		It("Should read the details of the chain and set the expiry status", func(
			ctx SpecContext,
		) {
			pem, key := certtestutil.NewPair()
			private := createSecret(ctx, "Plant key", key)
			env := storedFile("Plant", pem, &private)
			id := MustSucceed(importOne(ctx, env, imex.ImportOptions{}))
			got, ok := retrieve(ctx, id).Variant.(certificate.StoredCertificate)
			Expect(ok).To(BeTrue())
			Expect(got.PrivateKey).To(Equal(&private))
			Expect(got.Pem).To(Equal(pem))
			want := create(ctx, stored("Other", pem), key)
			Expect(got.Details).To(Equal(MustBeOK(want.Details())))
			Expect(e.expiry(ctx, got.Key).Name).To(Equal("Plant"))
		})

		It("Should take a certificate with no private key", func(ctx SpecContext) {
			pem, _ := certtestutil.NewPair()
			id := MustSucceed(
				importOne(ctx, storedFile("Plant", pem, nil), imex.ImportOptions{}),
			)
			Expect(retrieve(ctx, id).Variant).
				To(HaveField("PrivateKey", BeNil()))
		})

		It("Should refuse a secret that does not match the certificate", func(
			ctx SpecContext,
		) {
			pem, _ := certtestutil.NewPair()
			_, other := certtestutil.NewPair()
			private := createSecret(ctx, "Plant key", other)
			Expect(importOne(
				ctx, storedFile("Plant", pem, &private), imex.ImportOptions{},
			)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(
					"private_key: does not match the certificate",
				)),
			))
		})

		It("Should refuse a secret that the Core does not hold", func(
			ctx SpecContext,
		) {
			pem, _ := certtestutil.NewPair()
			Expect(importOne(
				ctx, storedFile("Plant", pem, new(uuid.New())), imex.ImportOptions{},
			)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("private_key: no secret has this key")),
			))
		})

		It("Should refuse a chain that is not PEM", func(ctx SpecContext) {
			Expect(importOne(
				ctx, storedFile("Plant", "plant", nil), imex.ImportOptions{},
			)).Error().To(MatchError(ContainSubstring("pem")))
		})

		It("Should put a file certificate on the rack of the options", func(
			ctx SpecContext,
		) {
			id := MustSucceed(importOne(ctx, pathFile("Plant", "plant.pem"),
				imex.ImportOptions{Rack: otherRack.ResourceID()}))
			Expect(retrieve(ctx, id).Variant).To(SatisfyAll(
				HaveField("Path", "plant.pem"), HaveField("Rack", otherRack),
			))
		})

		It("Should ask for a rack that the options do not name", func(
			ctx SpecContext,
		) {
			Expect(importOne(
				ctx, pathFile("Plant", "plant.pem"), imex.ImportOptions{},
			)).Error().To(MatchError(ContainSubstring("rack: pick the rack")))
		})
	})

	Describe("Import over a record", func() {
		It("Should take another chain and keep the key and the secret", func(
			ctx SpecContext,
		) {
			pem, key := certtestutil.NewPair()
			c := create(ctx, stored("Plant", pem), key)
			id := c.ResourceID()
			before, _ := retrieve(ctx, id).Variant.(certificate.StoredCertificate)
			next, _ := certtestutil.NewPair()
			Expect(importOne(ctx, storedFile("Plant A", next, nil),
				imex.ImportOptions{Record: &id})).To(Equal(id))
			got, _ := retrieve(ctx, id).Variant.(certificate.StoredCertificate)
			Expect(got.Name).To(Equal("Plant A"))
			Expect(got.Pem).To(Equal(next))
			Expect(got.PrivateKey).To(BeNil())
			Expect(got.Details).ToNot(Equal(before.Details))
			Expect(e.secrets.NewRetrieve().
				Where(secret.MatchKeys(*before.PrivateKey)).
				Exists(ctx, e.db)).To(BeTrue())
		})

		DescribeTable("Should keep the rack of a file certificate",
			func(ctx SpecContext, path string, details any) {
				c := create(ctx, certificate.FileCertificate{
					Name:    "Plant",
					Path:    "plant.pem",
					Rack:    otherRack,
					Details: &certificate.Details{Subject: "CN=plant"},
				}, "")
				id := c.ResourceID()
				Expect(importOne(ctx, pathFile("Plant", path), imex.ImportOptions{
					Record: &id, Rack: coreRack.ResourceID(),
				})).To(Equal(id))
				Expect(retrieve(ctx, id).Variant).To(SatisfyAll(
					HaveField("Path", path),
					HaveField("Rack", otherRack),
					HaveField("Details", details),
				))
			},
			Entry("and its details with the same path", "plant.pem", Not(BeNil())),
			Entry("and drop its details with another path", "new.pem", BeNil()),
		)

		It("Should refuse another source", func(ctx SpecContext) {
			pem, key := certtestutil.NewPair()
			c := create(ctx, stored("Plant", pem), key)
			id := c.ResourceID()
			Expect(importOne(ctx, pathFile("Plant", "plant.pem"),
				imex.ImportOptions{Record: &id})).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("source: cannot change the source")),
			))
		})

		It("Should return not found for a record that does not exist", func(
			ctx SpecContext,
		) {
			pem, _ := certtestutil.NewPair()
			id := certificate.ResourceID(uuid.New())
			Expect(importOne(ctx, storedFile("Plant", pem, nil),
				imex.ImportOptions{Record: &id})).Error().
				To(MatchError(query.ErrNotFound))
		})
	})

	Describe("The secret that a file names", func() {
		names := func(ctx SpecContext) []string {
			GinkgoHelper()
			var stored []secret.Secret
			Expect(e.secrets.NewRetrieve().Entries(&stored).Exec(ctx, e.db)).
				To(Succeed())
			return lo.Map(stored, func(s secret.Secret, _ int) string {
				return s.Base().Name
			})
		}

		DescribeTable("Should go with the certificate only under its own name",
			func(ctx SpecContext, name, renamed string, left []string) {
				pem, key := certtestutil.NewPair()
				private := createSecret(ctx, name, key)
				id := MustSucceed(importOne(
					ctx, storedFile("Plant", pem, &private), imex.ImportOptions{},
				))
				cert := retrieve(ctx, id).Base().Key
				Expect(e.write(ctx, func(w certificate.Writer) error {
					return w.Rename(ctx, cert, "Site")
				})).To(Succeed())
				Expect(names(ctx)).To(Equal([]string{renamed}))
				Expect(e.write(ctx, func(w certificate.Writer) error {
					return w.Delete(ctx, cert)
				})).To(Succeed())
				Expect(names(ctx)).To(Equal(left))
			},
			Entry("with the name that a create gives it",
				"Plant private key", "Site private key", []string{}),
			Entry("with a number after that name",
				"Plant private key (1)", "Site private key", []string{}),
			Entry("with a name that a person gave it",
				"Broker key", "Broker key", []string{"Broker key"}),
			Entry("with a name that starts like that name",
				"Plant private keys", "Plant private keys",
				[]string{"Plant private keys"}),
			Entry("with that name and a note in parentheses",
				"Plant private key (backup)", "Plant private key (backup)",
				[]string{"Plant private key (backup)"}),
		)

		It("Should stay while another certificate uses it", func(ctx SpecContext) {
			pem, key := certtestutil.NewPair()
			private := createSecret(ctx, "Plant private key", key)
			certs := make([]certificate.Key, 2)
			for i, name := range []string{"Plant", "Plant 2027"} {
				id := MustSucceed(importOne(
					ctx, storedFile(name, pem, &private), imex.ImportOptions{},
				))
				certs[i] = retrieve(ctx, id).Base().Key
			}

			By("Keeping its name when one of the two is renamed")
			Expect(e.write(ctx, func(w certificate.Writer) error {
				if err := w.Rename(ctx, certs[0], "Site"); err != nil {
					return err
				}
				return w.Rename(ctx, certs[0], "Plant")
			})).To(Succeed())
			Expect(names(ctx)).To(Equal([]string{"Plant private key"}))

			By("Keeping it when one of the two is deleted")
			Expect(e.write(ctx, func(w certificate.Writer) error {
				return w.Delete(ctx, certs[0])
			})).To(Succeed())
			Expect(names(ctx)).To(Equal([]string{"Plant private key"}))
			Expect(e.resolveKey(ctx, retrieve(ctx, certificate.ResourceID(certs[1])))).
				To(Equal([]byte(key)))
		})
	})

	It("Should refuse a file with no source", func(ctx SpecContext) {
		Expect(e.svc.Decode(ctx, read(map[string]any{"name": "Plant"}))).Error().
			To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("source")),
			))
	})
})
