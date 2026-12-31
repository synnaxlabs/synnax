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
	"strings"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	apicertificate "github.com/synnaxlabs/synnax/pkg/api/certificate"
	"github.com/synnaxlabs/synnax/pkg/api/idempotency"
	. "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	certtestutil "github.com/synnaxlabs/synnax/pkg/service/certificate/testutil"
	opcua "github.com/synnaxlabs/synnax/pkg/service/opcua/server"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/filter"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var (
	certificateType = resource.ID{Type: resource.TypeCertificate}
	secretType      = resource.ID{Type: resource.TypeSecret}
	statusType      = resource.ID{Type: resource.TypeStatus}
	rackType        = resource.ID{Type: resource.TypeRack}
	retrieves       = []access.Action{access.ActionRetrieve}
	creates         = []access.Action{access.ActionCreate}
)

func whereKeys(keys ...certificate.Key) apicertificate.RetrieveRequest {
	return apicertificate.RetrieveRequest{
		Where: &certificate.Where{Key: &filter.Set[certificate.Key]{In: keys}},
	}
}

func whereKeysWithUses(keys ...certificate.Key) apicertificate.RetrieveRequest {
	req := whereKeys(keys...)
	req.IncludeUses = true
	return req
}

func createCertificate(ctx SpecContext) certificate.Certificate {
	GinkgoHelper()
	certPEM, _ := certtestutil.NewPair()
	c := certificate.Certificate{Variant: certificate.StoredCertificate{
		Base: certificate.Base{Name: uuid.New().String()},
		Pem:  certPEM,
	}}
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return svc.Certificate.NewWriter(tx).Create(ctx, &c, nil)
	})).To(Succeed())
	return c
}

func createCertificateWithKey(ctx SpecContext) certificate.Certificate {
	GinkgoHelper()
	certPEM, keyPEM := certtestutil.NewPair()
	c := certificate.Certificate{Variant: certificate.StoredCertificate{
		Base: certificate.Base{Name: uuid.New().String()},
		Pem:  certPEM,
	}}
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return svc.Certificate.NewWriter(tx).Create(ctx, &c, []byte(keyPEM))
	})).To(Succeed())
	return c
}

// createRack creates a rack, which holds the Driver role.
func createRack(ctx SpecContext) rack.Rack {
	GinkgoHelper()
	r := rack.Rack{Name: "rack-" + uuid.New().String()}
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return svc.Rack.NewWriter(tx).Create(ctx, &r)
	})).To(Succeed())
	return r
}

// createFileCertificate creates a file certificate with details, and so an expiry
// status, on the rack with key rk.
func createFileCertificate(ctx SpecContext, rk rack.Key) certificate.Certificate {
	GinkgoHelper()
	c := certificate.Certificate{Variant: certificate.FileCertificate{
		Base: certificate.Base{Name: uuid.New().String()},
		Path: "/var/lib/synnax/driver.der",
		Details: &certificate.Details{
			Subject:  "CN=driver",
			Issuer:   "CN=driver",
			NotAfter: telem.Now().Add(telem.Hour),
			Sha1:     "aa",
			Sha256:   "bb",
		},
		Rack: rk,
	}}
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return svc.Certificate.NewWriter(tx).Create(ctx, &c, nil)
	})).To(Succeed())
	return c
}

// storedOf returns the stored variant of c.
func storedOf(c certificate.Certificate) certificate.StoredCertificate {
	GinkgoHelper()
	s, ok := c.Variant.(certificate.StoredCertificate)
	Expect(ok).To(BeTrue())
	return s
}

func retrieveCertificate(ctx SpecContext, key certificate.Key) certificate.Certificate {
	GinkgoHelper()
	var c certificate.Certificate
	Expect(svc.Certificate.NewRetrieve().
		Where(certificate.MatchKeys(key)).
		Entry(&c).
		Exec(ctx, db)).To(Succeed())
	return c
}

var _ = Describe("ServiceConfig", func() {
	full := func() apicertificate.ServiceConfig {
		return apicertificate.ServiceConfig{Certificate: &certificate.Service{}}
	}
	DescribeTable("Should fail when a service is missing",
		func(unset func(*apicertificate.ServiceConfig), msg string) {
			cfg := full()
			unset(&cfg)
			Expect(cfg.Validate()).To(MatchError(msg))
		},
		Entry("certificate",
			func(c *apicertificate.ServiceConfig) { c.Certificate = nil },
			"certificate: must be non-nil"),
	)
	It("Should take the other config's services when set", func() {
		cfg := full()
		Expect(cfg.Validate()).To(Succeed())
		merged := apicertificate.ServiceConfig{}.Override(cfg)
		Expect(merged.Certificate).To(BeIdenticalTo(cfg.Certificate))
	})
})

var _ = Describe("Service", func() {
	Describe("Create", func() {
		It("Should replay a certificate create that carries an idempotency key", func(
			ctx SpecContext,
		) {
			u := createUser(ctx)
			grant(ctx, u.ResourceID(), creates, certificateType, secretType, statusType)
			grant(
				ctx,
				u.ResourceID(),
				[]access.Action{access.ActionRetrieve},
				certificateType,
			)
			certPEM, keyPEM := certtestutil.NewPair()
			idemKey := uuid.New().String()
			req := apicertificate.CreateRequest{Certificates: []apicertificate.Input{{
				Source:        secret.SourceStored,
				Name:          uuid.New().String(),
				Pem:           certPEM,
				PrivateKeyPem: keyPEM,
			}}}
			res := MustSucceed(create(KeyedCtx(AuthedCtx(ctx, u), idemKey), req))
			again := MustSucceed(create(KeyedCtx(AuthedCtx(ctx, u), idemKey), req))
			Expect(again.Certificates).To(HaveLen(1))
			Expect(
				again.Certificates[0].GorpKey(),
			).To(Equal(res.Certificates[0].GorpKey()))
			Expect(
				create(
					KeyedCtx(AuthedCtx(ctx, u), idemKey),
					apicertificate.CreateRequest{},
				),
			).Error().
				To(MatchError(idempotency.ErrMismatch))
		})

		It("Should fail a replay of a certificate that no longer exists", func(
			ctx SpecContext,
		) {
			u := createUser(ctx)
			grant(ctx, u.ResourceID(), creates, certificateType, secretType, statusType)
			grant(
				ctx,
				u.ResourceID(),
				[]access.Action{access.ActionRetrieve},
				certificateType,
			)
			certPEM, keyPEM := certtestutil.NewPair()
			keyed := KeyedCtx(AuthedCtx(ctx, u), uuid.New().String())
			req := apicertificate.CreateRequest{Certificates: []apicertificate.Input{{
				Source:        secret.SourceStored,
				Name:          uuid.New().String(),
				Pem:           certPEM,
				PrivateKeyPem: keyPEM,
			}}}
			res := MustSucceed(create(keyed, req))
			key := res.Certificates[0].GorpKey()
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Certificate.NewWriter(tx).Delete(ctx, key)
			})).To(Succeed())
			Expect(create(keyed, req)).Error().To(MatchError(query.ErrNotFound))
		})

		It("Should refuse a certificate whose key exists", func(ctx SpecContext) {
			u := createUser(ctx)
			grant(ctx, u.ResourceID(), creates, certificateType, statusType)
			c := createCertificate(ctx)
			certPEM, _ := certtestutil.NewPair()
			Expect(create(AuthedCtx(ctx, u),
				apicertificate.CreateRequest{Certificates: []apicertificate.Input{{
					Key:    c.Base().Key,
					Source: secret.SourceStored,
					Name:   uuid.New().String(),
					Pem:    certPEM,
				}}},
			)).Error().To(MatchError(validate.ErrValidation))
			Expect(retrieveCertificate(ctx, c.Base().Key).Base().Name).
				To(Equal(c.Base().Name))
		})
		It(
			"Should create a stored certificate with its private key",
			func(ctx SpecContext) {
				u := createUser(ctx)
				grant(
					ctx,
					u.ResourceID(),
					creates,
					certificateType,
					secretType,
					statusType,
				)
				certPEM, keyPEM := certtestutil.NewPair()
				res := MustSucceed(create(AuthedCtx(ctx, u),
					apicertificate.CreateRequest{Certificates: []apicertificate.Input{{
						Source:        secret.SourceStored,
						Name:          uuid.New().String(),
						Pem:           certPEM,
						PrivateKeyPem: keyPEM,
					}}},
				))
				stored := storedOf(res.Certificates[0])
				Expect(stored.Details.Subject).To(Equal("CN=plant"))
				Expect(stored.PrivateKey).ToNot(BeNil())
			},
		)
		It("Should keep the handle of a certificate, and make one when it is empty",
			func(ctx SpecContext) {
				u := createUser(ctx)
				grant(ctx, u.ResourceID(), creates, certificateType, statusType)
				grant(ctx, u.ResourceID(), retrieves, rackType)
				id := strings.ReplaceAll(uuid.New().String(), "-", "")
				res := MustSucceed(create(AuthedCtx(ctx, u),
					apicertificate.CreateRequest{Certificates: []apicertificate.Input{
						{
							Source: secret.SourceFile,
							Name:   "Plant CA " + id,
							Handle: "plant_" + id,
							Path:   "/etc/plant/ca.pem",
							Rack:   svc.Rack.EmbeddedKey,
						},
						{
							Source: secret.SourceFile,
							Name:   "Broker CA " + id,
							Path:   "/etc/plant/broker.pem",
							Rack:   svc.Rack.EmbeddedKey,
						},
					}},
				))
				Expect(res.Certificates[0].Base().Handle).
					To(BeEquivalentTo("plant_" + id))
				Expect(res.Certificates[1].Base().Handle).
					To(BeEquivalentTo("broker_ca_" + id))
			},
		)
		It("Should create a file certificate with the details it is given",
			func(ctx SpecContext) {
				u := createUser(ctx)
				grant(ctx, u.ResourceID(), creates, certificateType, statusType)
				grant(ctx, u.ResourceID(), retrieves, rackType)
				keyFile := "key.pem"
				res := MustSucceed(create(AuthedCtx(ctx, u),
					apicertificate.CreateRequest{Certificates: []apicertificate.Input{{
						Source:         secret.SourceFile,
						Name:           uuid.New().String(),
						Path:           "/etc/plant/cert.pem",
						Rack:           svc.Rack.EmbeddedKey,
						PrivateKeyFile: &keyFile,
						Details:        &certificate.Details{Subject: "CN=plant"},
					}}},
				))
				file, ok := retrieveCertificate(ctx, res.Certificates[0].Base().Key).
					Variant.(certificate.FileCertificate)
				Expect(ok).To(BeTrue())
				Expect(*file.PrivateKeyFile).To(Equal(keyFile))
				Expect(file.Details.Subject).To(Equal("CN=plant"))
			},
		)
		It("Should deny a user without create access", func(ctx SpecContext) {
			u := createUser(ctx)
			Expect(create(AuthedCtx(ctx, u),
				apicertificate.CreateRequest{Certificates: []apicertificate.Input{{
					Source: secret.SourceFile,
					Name:   uuid.New().String(),
					Path:   "/etc/plant/cert.pem",
					Rack:   svc.Rack.EmbeddedKey,
				}}},
			)).Error().To(MatchError(access.ErrDenied))
		})
		It("Should require create access on secrets for a private key",
			func(ctx SpecContext) {
				u := createUser(ctx)
				grant(ctx, u.ResourceID(), creates, certificateType, statusType)
				certPEM, keyPEM := certtestutil.NewPair()
				Expect(create(AuthedCtx(ctx, u),
					apicertificate.CreateRequest{Certificates: []apicertificate.Input{{
						Source:        secret.SourceStored,
						Name:          uuid.New().String(),
						Pem:           certPEM,
						PrivateKeyPem: keyPEM,
					}}},
				)).Error().To(MatchError(access.ErrDenied))
			},
		)
		It("Should create a certificate at an unused key without update access",
			func(ctx SpecContext) {
				u := createUser(ctx)
				grant(ctx, u.ResourceID(), creates, certificateType)
				grant(ctx, u.ResourceID(), retrieves, rackType)
				key := uuid.New()
				res := MustSucceed(create(AuthedCtx(ctx, u),
					apicertificate.CreateRequest{Certificates: []apicertificate.Input{{
						Key:    key,
						Source: secret.SourceFile,
						Name:   key.String(),
						Path:   "/etc/plant/cert.pem",
						Rack:   svc.Rack.EmbeddedKey,
					}}},
				))
				Expect(res.Certificates[0].Base().Key).To(Equal(key))
				Expect(retrieveCertificate(ctx, key).Base().Name).
					To(Equal(key.String()))
			},
		)
		It("Should deny a file certificate on a rack the user cannot retrieve",
			func(ctx SpecContext) {
				u := createUser(ctx)
				grant(ctx, u.ResourceID(), creates, certificateType)
				Expect(create(AuthedCtx(ctx, u),
					apicertificate.CreateRequest{Certificates: []apicertificate.Input{{
						Source: secret.SourceFile,
						Name:   uuid.New().String(),
						Path:   "/etc/plant/cert.pem",
						Rack:   svc.Rack.EmbeddedKey,
					}}},
				)).Error().To(MatchError(
					"subject " + u.ResourceID().String() + " cannot retrieve " +
						svc.Rack.EmbeddedKey.ResourceID().String() +
						": access denied: auth error",
				))
			},
		)
		DescribeTable("Should reject an invalid input",
			func(ctx SpecContext, in apicertificate.Input, msg string) {
				u := createUser(ctx)
				grant(ctx, u.ResourceID(), creates, certificateType)
				Expect(create(
					AuthedCtx(ctx, u),
					apicertificate.CreateRequest{
						Certificates: []apicertificate.Input{in},
					},
				)).Error().To(MatchError(ContainSubstring(msg)))
			},
			Entry(
				"an unknown source",
				apicertificate.Input{Source: "cloud", Name: "A"},
				`source: must be stored or file, not "cloud"`,
			),
			Entry(
				"a stored certificate with a path",
				apicertificate.Input{
					Source: secret.SourceStored,
					Name:   "A",
					Path:   "/c.pem",
				},
				"path: must be empty for a stored certificate",
			),
			Entry(
				"a stored certificate with a rack",
				apicertificate.Input{
					Source: secret.SourceStored,
					Name:   "A",
					Pem:    "pem",
					Rack:   1,
				},
				"rack: must be empty for a stored certificate",
			),
			Entry(
				"a file certificate with PEM",
				apicertificate.Input{
					Source: secret.SourceFile,
					Name:   "A",
					Path:   "/c.pem",
					Pem:    "pem",
				},
				"pem: must be empty for a file certificate",
			),
		)
	})

	Describe("Retrieve", func() {
		It("Should retrieve certificates by key", func(ctx SpecContext) {
			u := createUser(ctx)
			grant(
				ctx,
				u.ResourceID(),
				[]access.Action{access.ActionRetrieve},
				certificateType,
			)
			c := createCertificate(ctx)
			res := MustSucceed(
				retrieve(AuthedCtx(ctx, u), whereKeys(c.Base().Key)),
			)
			Expect(res.Certificates).To(HaveLen(1))
			Expect(res.Certificates[0].Base().Name).To(Equal(c.Base().Name))
		})
		It("Should leave out a key that no certificate has", func(ctx SpecContext) {
			u := createUser(ctx)
			grant(
				ctx,
				u.ResourceID(),
				[]access.Action{access.ActionRetrieve},
				certificateType,
			)
			c := createCertificate(ctx)
			res := MustSucceed(retrieve(
				AuthedCtx(ctx, u),
				whereKeys(c.Base().Key, uuid.New()),
			))
			Expect(res.Certificates).To(HaveLen(1))
			Expect(res.Certificates[0].Base().Key).To(Equal(c.Base().Key))
		})
		It("Should deny a user without retrieve access", func(ctx SpecContext) {
			u := createUser(ctx)
			c := createCertificate(ctx)
			Expect(retrieve(AuthedCtx(ctx, u), whereKeys(c.Base().Key))).
				Error().To(MatchError(access.ErrDenied))
		})
		Describe("IncludeUses", func() {
			var (
				u   user.User
				c   certificate.Certificate
				srv opcua.Server
			)
			BeforeEach(func(ctx SpecContext) {
				u = createUser(ctx)
				grant(ctx, u.ResourceID(), retrieves, certificateType)
				c = createCertificate(ctx)
				var ch opcua.SecuredChannel
				ch.SetDefaults()
				ch.Policy = opcua.SecurityPolicyBasic256Sha256
				ch.ServerTrust = opcua.Trust{
					Variant: opcua.PinnedTrust{Certificate: c.Base().Key},
				}
				var conn opcua.Connection
				conn.SetDefaults()
				conn.Endpoint = "opc.tcp://plc:4840"
				conn.Auth = opcua.Auth{Variant: opcua.AnonymousAuth{}}
				conn.Security = opcua.Security{
					Variant: opcua.SignSecurity{SecuredChannel: ch},
				}
				srv = opcua.Server{
					Key:        uuid.New(),
					Rack:       svc.Rack.EmbeddedKey,
					Name:       "PLC " + uuid.New().String(),
					Connection: conn,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.OPCUA.Servers.NewWriter(tx).Create(ctx, &srv)
				})).To(Succeed())
			})
			It("Should return the resources that use each certificate",
				func(ctx SpecContext) {
					grant(ctx, u.ResourceID(), retrieves, opcua.ResourceID(srv.Key))
					res := MustSucceed(
						retrieve(AuthedCtx(ctx, u), whereKeysWithUses(c.Base().Key)),
					)
					Expect(res.Certificates).To(HaveLen(1))
					Expect(res.Certificates[0].Base().Uses).
						To(Equal([]resource.ID{opcua.ResourceID(srv.Key)}))
				},
			)
			It("Should leave out the uses that the caller cannot read",
				func(ctx SpecContext) {
					res := MustSucceed(
						retrieve(AuthedCtx(ctx, u), whereKeysWithUses(c.Base().Key)),
					)
					Expect(res.Certificates).To(HaveLen(1))
					Expect(res.Certificates[0].Base().Uses).To(Equal([]resource.ID{}))
				},
			)
			It("Should leave uses nil when the request does not ask for them",
				func(ctx SpecContext) {
					grant(ctx, u.ResourceID(), retrieves, opcua.ResourceID(srv.Key))
					res := MustSucceed(
						retrieve(AuthedCtx(ctx, u), whereKeys(c.Base().Key)),
					)
					Expect(res.Certificates).To(HaveLen(1))
					Expect(res.Certificates[0].Base().Uses).To(BeNil())
				},
			)
		})
		It(
			"Should leave out the certificates a user cannot retrieve",
			func(ctx SpecContext) {
				u := createUser(ctx)
				a := createCertificate(ctx)
				b := createCertificate(ctx)
				grant(
					ctx,
					u.ResourceID(),
					[]access.Action{access.ActionRetrieve},
					a.ResourceID(),
				)
				res := MustSucceed(
					retrieve(AuthedCtx(ctx, u), apicertificate.RetrieveRequest{}),
				)
				keys := make([]certificate.Key, len(res.Certificates))
				for i, c := range res.Certificates {
					keys[i] = c.Base().Key
				}
				Expect(keys).To(ContainElement(a.Base().Key))
				Expect(keys).NotTo(ContainElement(b.Base().Key))
			},
		)
	})

	Describe("Dispatch", func() {
		// setName returns a request that names the certificate with key after its key.
		setName := func(key certificate.Key) apicertificate.DispatchRequest {
			return apicertificate.DispatchRequest{
				Key: key,
				Actions: []certificate.Action{certificate.NewSetAction(
					certificate.SetPayload{Path: []string{"name"}, Value: key.String()},
				)},
			}
		}
		It("Should apply the actions when update is granted", func(ctx SpecContext) {
			u := createUser(ctx)
			c := createCertificate(ctx)
			grant(
				ctx,
				u.ResourceID(),
				[]access.Action{access.ActionUpdate},
				c.ResourceID(),
				statusType,
			)
			MustSucceed(dispatch(AuthedCtx(ctx, u), setName(c.Base().Key)))
			Expect(retrieveCertificate(ctx, c.Base().Key).Base().Name).
				To(Equal(c.Base().Key.String()))
		})
		It("Should return the PEM change of a replace", func(ctx SpecContext) {
			u := createUser(ctx)
			c := createCertificate(ctx)
			grant(
				ctx,
				u.ResourceID(),
				[]access.Action{access.ActionUpdate},
				c.ResourceID(),
				statusType,
			)
			pem, _ := certtestutil.NewPair()
			req := apicertificate.DispatchRequest{
				Key: c.Base().Key,
				Actions: []certificate.Action{certificate.NewReplacePemAction(
					certificate.ReplacePemPayload{Pem: pem},
				)},
			}
			res := MustSucceed(dispatch(AuthedCtx(ctx, u), req))
			got, ok := retrieveCertificate(ctx, c.Base().Key).
				Variant.(certificate.StoredCertificate)
			Expect(ok).To(BeTrue())
			Expect(res.Actions).To(Equal([]certificate.Action{
				certificate.NewPemChangedAction(certificate.PemChangedPayload{
					Pem:     got.Pem,
					Details: got.Details,
				}),
			}))
		})
		It("Should let a rack apply the actions to a file certificate on it",
			func(ctx SpecContext) {
				r := createRack(ctx)
				c := createFileCertificate(ctx, r.Key)
				MustSucceed(
					dispatch(
						SubjectCtx(ctx, r.Key.ResourceID()),
						setName(c.Base().Key),
					),
				)
				Expect(retrieveCertificate(ctx, c.Base().Key).Base().Name).
					To(Equal(c.Base().Key.String()))
			},
		)
		It("Should deny a user without update access", func(ctx SpecContext) {
			u := createUser(ctx)
			c := createCertificate(ctx)
			Expect(dispatch(AuthedCtx(ctx, u), setName(c.Base().Key))).
				Error().To(SatisfyAll(
				MatchError(access.ErrDenied),
				MatchError(ContainSubstring(
					u.ResourceID().String()+" cannot update "+c.ResourceID().String(),
				)),
			))
			Expect(retrieveCertificate(ctx, c.Base().Key).Base().Name).
				To(Equal(c.Base().Name))
		})
		It("Should deny a name edit without update access on the key secret",
			func(ctx SpecContext) {
				u := createUser(ctx)
				c := createCertificateWithKey(ctx)
				key := *storedOf(c).PrivateKey
				grant(
					ctx,
					u.ResourceID(),
					[]access.Action{access.ActionUpdate},
					c.ResourceID(),
					statusType,
				)
				Expect(dispatch(AuthedCtx(ctx, u), setName(c.Base().Key))).
					Error().To(SatisfyAll(
					MatchError(access.ErrDenied),
					MatchError(ContainSubstring(
						u.ResourceID().String()+" cannot update "+
							secret.ResourceID(key).String(),
					)),
				))
				Expect(retrieveCertificate(ctx, c.Base().Key).Base().Name).
					To(Equal(c.Base().Name))
			},
		)
		It("Should rename the key secret with update access on it",
			func(ctx SpecContext) {
				u := createUser(ctx)
				c := createCertificateWithKey(ctx)
				key := *storedOf(c).PrivateKey
				grant(
					ctx,
					u.ResourceID(),
					[]access.Action{access.ActionUpdate},
					c.ResourceID(),
					secret.ResourceID(key),
					statusType,
				)
				MustSucceed(dispatch(AuthedCtx(ctx, u), setName(c.Base().Key)))
				var s secret.Secret
				Expect(svc.Secret.NewRetrieve().
					Where(secret.MatchKeys(key)).
					Entry(&s).
					Exec(ctx, db)).To(Succeed())
				Expect(s.Base().Name).To(Equal(c.Base().Key.String() + " private key"))
			},
		)
	})

	Describe("Delete", func() {
		It(
			"Should delete the certificate when delete is granted",
			func(ctx SpecContext) {
				u := createUser(ctx)
				c := createCertificate(ctx)
				grant(
					ctx,
					u.ResourceID(),
					[]access.Action{access.ActionDelete},
					c.ResourceID(),
					statusType,
				)
				MustSucceed(del(AuthedCtx(ctx, u),
					apicertificate.DeleteRequest{Keys: []certificate.Key{c.Base().Key}},
				))
				Expect(svc.Certificate.NewRetrieve().
					Where(certificate.MatchKeys(c.Base().Key)).
					Exec(ctx, db)).To(MatchError(query.ErrNotFound))
			},
		)
		It(
			"Should require delete access on the secret of a private key",
			func(ctx SpecContext) {
				owner := createUser(ctx)
				grant(
					ctx,
					owner.ResourceID(),
					creates,
					certificateType,
					secretType,
					statusType,
				)
				certPEM, keyPEM := certtestutil.NewPair()
				res := MustSucceed(create(AuthedCtx(ctx, owner),
					apicertificate.CreateRequest{Certificates: []apicertificate.Input{{
						Source:        secret.SourceStored,
						Name:          uuid.New().String(),
						Pem:           certPEM,
						PrivateKeyPem: keyPEM,
					}}},
				))
				c := res.Certificates[0]
				key := *storedOf(c).PrivateKey
				u := createUser(ctx)
				grant(
					ctx,
					u.ResourceID(),
					[]access.Action{access.ActionDelete},
					c.ResourceID(),
					statusType,
				)
				Expect(del(AuthedCtx(ctx, u),
					apicertificate.DeleteRequest{Keys: []certificate.Key{c.Base().Key}},
				)).Error().To(SatisfyAll(
					MatchError(access.ErrDenied),
					MatchError(ContainSubstring(
						u.ResourceID().String()+" cannot delete "+
							secret.ResourceID(key).String(),
					)),
				))
				Expect(retrieveCertificate(ctx, c.Base().Key)).To(Equal(c))
			},
		)
		It("Should deny a user without delete access", func(ctx SpecContext) {
			u := createUser(ctx)
			c := createCertificate(ctx)
			Expect(del(AuthedCtx(ctx, u),
				apicertificate.DeleteRequest{Keys: []certificate.Key{c.Base().Key}},
			)).Error().To(MatchError(access.ErrDenied))
		})
		It("Should let a rack delete a file certificate on it", func(ctx SpecContext) {
			r := createRack(ctx)
			c := createFileCertificate(ctx, r.Key)
			MustSucceed(del(SubjectCtx(ctx, r.Key.ResourceID()),
				apicertificate.DeleteRequest{Keys: []certificate.Key{c.Base().Key}},
			))
			Expect(svc.Certificate.NewRetrieve().
				Where(certificate.MatchKeys(c.Base().Key)).
				Exec(ctx, db)).To(MatchError(query.ErrNotFound))
		})
		It("Should deny a rack a file certificate on another rack",
			func(ctx SpecContext) {
				c := createFileCertificate(ctx, createRack(ctx).Key)
				other := createRack(ctx)
				Expect(del(SubjectCtx(ctx, other.Key.ResourceID()),
					apicertificate.DeleteRequest{Keys: []certificate.Key{c.Base().Key}},
				)).Error().To(SatisfyAll(
					MatchError(access.ErrDenied),
					MatchError(ContainSubstring(
						other.Key.ResourceID().String()+" cannot delete "+
							c.ResourceID().String(),
					)),
				))
				Expect(retrieveCertificate(ctx, c.Base().Key)).To(Equal(c))
			},
		)
		It("Should deny a rack a stored certificate", func(ctx SpecContext) {
			r := createRack(ctx)
			c := createCertificate(ctx)
			Expect(del(SubjectCtx(ctx, r.Key.ResourceID()),
				apicertificate.DeleteRequest{Keys: []certificate.Key{c.Base().Key}},
			)).Error().To(SatisfyAll(
				MatchError(access.ErrDenied),
				MatchError(ContainSubstring(
					r.Key.ResourceID().String()+" cannot delete "+
						c.ResourceID().String(),
				)),
			))
			Expect(retrieveCertificate(ctx, c.Base().Key)).To(Equal(c))
		})
	})

	Describe("Refresh", func() {
		var (
			rk   rack.Key
			file certificate.Certificate
		)
		BeforeEach(func(ctx SpecContext) {
			rk = svc.Rack.EmbeddedKey
			file = certificate.Certificate{Variant: certificate.FileCertificate{
				Base: certificate.Base{Name: uuid.New().String()},
				Path: "/etc/plant/cert.pem",
				Rack: rk,
			}}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Certificate.NewWriter(tx).Create(ctx, &file, nil)
			})).To(Succeed())
		})
		details := certificate.Details{
			Subject:   "CN=plant",
			Issuer:    "CN=plant",
			NotBefore: telem.TimeStamp(1),
			NotAfter:  telem.TimeStamp(2),
			Sha1:      "aa",
			Sha256:    "bb",
		}
		It("Should save the details that the certificate's rack read",
			func(ctx SpecContext) {
				MustSucceed(refresh(
					SubjectCtx(ctx, rk.ResourceID()),
					apicertificate.RefreshRequest{
						Key:     file.Base().Key,
						Details: details,
					},
				))
				got, ok := retrieveCertificate(ctx, file.Base().Key).
					Variant.(certificate.FileCertificate)
				Expect(ok).To(BeTrue())
				Expect(got.Details).To(Equal(&details))
				Expect(got.Path).To(Equal("/etc/plant/cert.pem"))
			},
		)
		It("Should deny a rack that the certificate does not name",
			func(ctx SpecContext) {
				other := rack.Rack{Name: "Other"}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.Rack.NewWriter(tx).Create(ctx, &other)
				})).To(Succeed())
				Expect(refresh(
					SubjectCtx(ctx, other.Key.ResourceID()),
					apicertificate.RefreshRequest{
						Key:     file.Base().Key,
						Details: details,
					},
				)).Error().To(SatisfyAll(
					MatchError(access.ErrDenied),
					MatchError(ContainSubstring(
						"certificate %q is read by %s, not %s",
						file.Base().Name,
						rk.ResourceID(),
						other.Key.ResourceID(),
					)),
				))
				got, ok := retrieveCertificate(ctx, file.Base().Key).
					Variant.(certificate.FileCertificate)
				Expect(ok).To(BeTrue())
				Expect(got.Details).To(BeNil())
			},
		)
		It("Should deny the certificate's rack in a session that a scope narrows",
			func(ctx SpecContext) {
				Expect(refresh(
					SessionCtx(ctx, auth.Session{
						Subject: rk.ResourceID(),
						Scope: &auth.Scope{
							Name: "narrowed",
							Permissions: []auth.Permission{{
								Types:   []resource.Type{resource.TypeCertificate},
								Actions: access.AllActions,
							}},
						},
					}),
					apicertificate.RefreshRequest{
						Key:     file.Base().Key,
						Details: details,
					},
				)).Error().To(MatchError(access.ErrDenied))
			},
		)
		It("Should deny a subject that is not a rack", func(ctx SpecContext) {
			u := createUser(ctx)
			grant(ctx, u.ResourceID(), access.AllActions, certificateType)
			Expect(refresh(
				AuthedCtx(ctx, u),
				apicertificate.RefreshRequest{Key: file.Base().Key, Details: details},
			)).Error().To(SatisfyAll(
				MatchError(access.ErrDenied),
				MatchError(ContainSubstring("only a rack can refresh a certificate")),
			))
		})
		It("Should refuse a stored certificate", func(ctx SpecContext) {
			c := createCertificate(ctx)
			Expect(refresh(
				SubjectCtx(ctx, rk.ResourceID()),
				apicertificate.RefreshRequest{Key: c.Base().Key, Details: details},
			)).Error().To(SatisfyAll(
				BeAssignableToTypeOf(validate.PathError{}),
				MatchError(ContainSubstring(
					"key: certificate %q is stored, so the Core reads its details",
					c.Base().Name,
				)),
			))
		})
		It("Should return not found for a missing certificate", func(ctx SpecContext) {
			Expect(refresh(
				SubjectCtx(ctx, rk.ResourceID()),
				apicertificate.RefreshRequest{Key: uuid.New(), Details: details},
			)).Error().To(MatchError(query.ErrNotFound))
		})
	})
})

var _ = Describe("OwnedTables", func() {
	It("Should name the table of a file certificate that uses a rack", func(
		ctx SpecContext,
	) {
		r := createRack(ctx)
		tx := DeferClose(db.OpenTx())
		c := certificate.Certificate{Variant: certificate.FileCertificate{
			Base: certificate.Base{Name: "Driver"},
			Path: "/var/lib/synnax/driver.der",
			Rack: r.Key,
		}}
		Expect(svc.Certificate.NewWriter(tx).Create(ctx, &c, nil)).To(Succeed())
		changes := gorp.ChangesOf(tx)
		tables := make([]string, 0, len(changes))
		var uses []string
		for _, ch := range changes {
			tables = append(tables, ch.Record.Table)
			for _, l := range ch.Added {
				if l.Kind == gorp.Use {
					uses = append(uses, l.Target.Table)
				}
			}
		}
		Expect(tables).To(ConsistOf(apicertificate.OwnedTables()))
		Expect(uses).To(ConsistOf(string(resource.TypeRack)))
	})
})
