// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package link_test

import (
	"context"
	"fmt"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	certtestutil "github.com/synnaxlabs/synnax/pkg/service/certificate/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/core"
	"github.com/synnaxlabs/synnax/pkg/service/link"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/tls"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	storagetestutil "github.com/synnaxlabs/synnax/pkg/storage/testutil"
	"github.com/synnaxlabs/x/filter"
	"github.com/synnaxlabs/x/handle"
	"github.com/synnaxlabs/x/net"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/search"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	xtime "github.com/synnaxlabs/x/time"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Service", func() {
	var (
		services services
		db       *gorp.DB
		stat     *status.Service
		rackSvc  *rack.Service
		svc      *link.Service
		tx       gorp.Tx
	)
	BeforeEach(func(ctx SpecContext) {
		env := racktestutil.OpenServices(ctx)
		db, stat, rackSvc = env.DB, env.Status, env.Rack
		services = openServices(ctx, db, stat, rackSvc, nil)
		svc = services.link
		tx = DeferClose(db.OpenTx())
	})

	overTLS := func(ca, client *certificate.Key) tls.Transport {
		t := tls.TLS{
			ServerTrust:       tls.ServerTrust{Variant: tls.SystemRootsServerTrust{}},
			ClientCertificate: client,
		}
		if ca != nil {
			t.ServerTrust = tls.ServerTrust{
				Variant: tls.CertificateAuthorityServerTrust{Certificate: *ca},
			}
		}
		return tls.Transport{Variant: tls.TLSTransport{TLS: t}}
	}
	plaintext := tls.Transport{Variant: tls.PlaintextTransport{}}
	dial := func(t tls.Transport, u *user.Key) link.Route {
		return link.Route{Variant: link.DialRoute{
			Address:   net.Address{Host: "core-a.example.com"},
			Transport: t,
			User:      u,
		}}
	}
	// caller stores a user that the other Core may log in as.
	caller := func(ctx context.Context) *user.Key {
		GinkgoHelper()
		key := uuid.New()
		createUser(ctx, tx, key)
		return &key
	}
	newLink := func(ctx context.Context) link.Link {
		GinkgoHelper()
		return link.Link{
			Name:   "Core A " + uuid.New().String(),
			Route:  dial(overTLS(nil, nil), caller(ctx)),
			Secret: services.createSecret(ctx, tx),
		}
	}
	create := func(ctx context.Context) link.Link {
		GinkgoHelper()
		l := newLink(ctx)
		Expect(svc.NewWriter(tx).Create(ctx, &l)).To(Succeed())
		return l
	}
	retrieve := func(ctx context.Context, key link.Key) link.Link {
		GinkgoHelper()
		var l link.Link
		Expect(svc.NewRetrieve().
			Where(link.MatchKeys(key)).
			Entry(&l).
			Exec(ctx, tx)).To(Succeed())
		return l
	}
	retrieveStatus := func(ctx context.Context, key link.Key) (link.Status, error) {
		var s link.Status
		err := stat.NewRetrieve[link.StatusDetails]().
			Where(status.MatchOwners[link.StatusDetails](link.ResourceID(key))).
			Entry(&s).
			Exec(ctx, tx)
		return s, err
	}
	createFileCertificate := func(ctx context.Context, r rack.Key) certificate.Key {
		GinkgoHelper()
		c := certificate.Certificate{Variant: certificate.FileCertificate{
			Base: certificate.Base{Name: "CA of Core A"},
			Path: "/certs/ca.pem",
			Rack: r,
		}}
		Expect(services.certs.NewWriter(tx).Create(ctx, &c, nil)).To(Succeed())
		return c.Base().Key
	}
	createCertificate := func(ctx context.Context, withKey bool) certificate.Key {
		GinkgoHelper()
		pem, privateKey := certtestutil.NewPair()
		c := certificate.Certificate{Variant: certificate.StoredCertificate{
			Base: certificate.Base{Name: uuid.New().String()},
			Pem:  pem,
		}}
		var k []byte
		if withKey {
			k = []byte(privateKey)
		}
		Expect(services.certs.NewWriter(tx).Create(ctx, &c, k)).To(Succeed())
		return c.Base().Key
	}
	beInvalid := func(path, reason string) OmegaMatcher {
		return SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring(path)),
			MatchError(ContainSubstring(reason)),
		)
	}

	Describe("OpenService", func() {
		DescribeTable("Should reject a config missing a required field",
			func(ctx SpecContext, field string, unset func(*link.ServiceConfig)) {
				cfg := services.cfg
				unset(&cfg)
				Expect(link.OpenService(ctx, cfg)).Error().
					To(MatchError(ContainSubstring(field + ": must be non-nil")))
			},
			Entry("db", "db", func(c *link.ServiceConfig) { c.DB = nil }),
			Entry("core", "core", func(c *link.ServiceConfig) { c.Core = nil }),
			Entry("status", "status", func(c *link.ServiceConfig) { c.Status = nil }),
			Entry("secret", "secret", func(c *link.ServiceConfig) { c.Secret = nil }),
			Entry("certificate", "certificate", func(c *link.ServiceConfig) {
				c.Certificate = nil
			}),
			Entry("access", "access", func(c *link.ServiceConfig) { c.Access = nil }),
			Entry("user", "user", func(c *link.ServiceConfig) { c.User = nil }),
		)

		It("Should reject a config without the rack of the Core", func(
			ctx SpecContext,
		) {
			cfg := services.cfg
			cfg.Rack = 0
			Expect(link.OpenService(ctx, cfg)).Error().
				To(MatchError(ContainSubstring("rack: must be non-zero")))
		})

		It("Should let a later config override an earlier one", func() {
			cfg := link.ServiceConfig{DB: db, Clock: xtime.Real}.Override(services.cfg)
			Expect(cfg.Core).To(BeIdenticalTo(services.core))
			Expect(cfg.Validate()).To(Succeed())
		})
	})

	Describe("Create", func() {
		It("Should store the link with a new key, connecting", func(
			ctx SpecContext,
		) {
			l := create(ctx)
			Expect(l.Key).ToNot(Equal(uuid.Nil()))
			Expect(retrieve(ctx, l.Key)).To(Equal(l))
			st := MustSucceed(retrieveStatus(ctx, l.Key))
			Expect(st.Variant).To(Equal(status.VariantLoading))
			Expect(st.Message).To(Equal("Connecting"))
			Expect(st.Name).To(Equal(l.Name))
			Expect(st.Details).To(Equal(link.StatusDetails{
				Link: l.Key, State: link.StateConnecting,
			}))
		})

		It("Should keep a key that the caller set", func(ctx SpecContext) {
			l := newLink(ctx)
			l.Key = uuid.New()
			key := l.Key
			Expect(svc.NewWriter(tx).Create(ctx, &l)).To(Succeed())
			Expect(retrieve(ctx, key).Name).To(Equal(l.Name))
		})

		It("Should refuse a link when this Core has no name", func(ctx SpecContext) {
			nameless := services.cfg
			nameless.DB = racktestutil.OpenServices(ctx).DB
			nameless.Core = MustOpen(core.OpenService(ctx, core.ServiceConfig{
				DB:      nameless.DB,
				Storage: DeferClose(storagetestutil.OpenLayer(ctx)).Layer,
				Key:     uuid.New(),
			}))
			nameless.Secret, nameless.Certificate = services.secrets, services.certs
			other := MustOpen(link.OpenService(ctx, nameless))
			l := newLink(ctx)
			otherTx := DeferClose(nameless.DB.OpenTx())
			Expect(other.NewWriter(otherTx).Create(ctx, &l)).
				To(beInvalid("core.name", "name this Core first"))
		})

		DescribeTable("Should refuse",
			func(
				ctx SpecContext,
				path, reason string,
				change func(context.Context, *link.Link),
			) {
				l := newLink(ctx)
				change(ctx, &l)
				Expect(svc.NewWriter(tx).Create(ctx, &l)).To(beInvalid(path, reason))
			},
			Entry("a link with no name", "name", "required",
				func(_ context.Context, l *link.Link) { l.Name = "" }),
			Entry("a missing secret", "secret", "does not exist",
				func(_ context.Context, l *link.Link) { l.Secret = uuid.New() }),
			Entry("to serve this API over plain TCP", "route.user",
				"this Core serves only TLS",
				func(ctx context.Context, l *link.Link) {
					l.Route = dial(plaintext, caller(ctx))
				}),
			Entry("a missing certificate", "route.transport.server_trust.certificate",
				"does not exist",
				func(_ context.Context, l *link.Link) {
					l.Route = dial(overTLS(new(uuid.New()), nil), nil)
				}),
			Entry("a client certificate with no private key",
				"route.transport.client_certificate", "has no private key",
				func(ctx context.Context, l *link.Link) {
					client := createCertificate(ctx, false)
					l.Route = dial(overTLS(nil, &client), nil)
				}),
		)

		DescribeTable("Should refuse a file of another rack",
			func(
				ctx SpecContext,
				path, name string,
				use func(context.Context, *link.Link, rack.Key),
			) {
				other := rack.Rack{Name: "Other"}
				Expect(rackSvc.NewWriter(tx).Create(ctx, &other)).To(Succeed())
				l := newLink(ctx)
				use(ctx, &l, other.Key)
				Expect(
					svc.NewWriter(tx).Create(ctx, &l),
				).To(beInvalid(path, fmt.Sprintf(
					"%s is a file of rack %d, not of rack %d",
					name,
					other.Key,
					rackSvc.EmbeddedKey,
				)))
			},
			Entry("as the secret", "secret", `secret "Key of Core A"`,
				func(ctx context.Context, l *link.Link, r rack.Key) {
					l.Secret = services.createFileSecret(ctx, tx, r)
				}),
			Entry(
				"as the certificate authority",
				"route.transport.server_trust.certificate",
				`certificate "CA of Core A"`,
				func(ctx context.Context, l *link.Link, r rack.Key) {
					l.Route = dial(
						overTLS(new(createFileCertificate(ctx, r)), nil),
						nil,
					)
				},
			),
		)

		It("Should store a link with files of the Core's own rack", func(
			ctx SpecContext,
		) {
			l := newLink(ctx)
			l.Secret = services.createFileSecret(ctx, tx, rackSvc.EmbeddedKey)
			l.Route = dial(
				overTLS(
					new(createFileCertificate(ctx, rackSvc.EmbeddedKey)),
					nil,
				),
				nil,
			)
			Expect(svc.NewWriter(tx).Create(ctx, &l)).To(Succeed())
			stored := retrieve(ctx, l.Key)
			Expect(stored.Secret).To(Equal(l.Secret))
			Expect(stored.Route).To(Equal(l.Route))
		})

		It("Should store the certificates of a link", func(ctx SpecContext) {
			ca, client := createCertificate(ctx, false), createCertificate(ctx, true)
			l := newLink(ctx)
			l.Route = dial(overTLS(&ca, &client), caller(ctx))
			Expect(svc.NewWriter(tx).Create(ctx, &l)).To(Succeed())
			Expect(retrieve(ctx, l.Key).Route).To(Equal(l.Route))
			Expect(services.certs.NewWriter(tx).Delete(ctx, ca)).To(MatchError(
				ContainSubstring("because core_link %s references it", l.Key),
			))
		})

		It("Should store a link over plain TCP that does not serve", func(
			ctx SpecContext,
		) {
			l := newLink(ctx)
			l.Route = dial(plaintext, nil)
			Expect(svc.NewWriter(tx).Create(ctx, &l)).To(Succeed())
			Expect(retrieve(ctx, l.Key).Route).To(Equal(l.Route))
		})

		It("Should let a Core with no TLS serve over plain TCP", func(
			ctx SpecContext,
		) {
			env := racktestutil.OpenServices(ctx)
			insecure := openServices(
				ctx, env.DB, env.Status, env.Rack, nil,
				link.ServiceConfig{PlaintextServed: new(true)},
			)
			insecureTx := DeferClose(env.DB.OpenTx())
			key := uuid.New()
			createUser(ctx, insecureTx, key)
			l := link.Link{
				Name:   "Core A",
				Route:  dial(plaintext, &key),
				Secret: insecure.createSecret(ctx, insecureTx),
			}
			Expect(insecure.link.NewWriter(insecureTx).Create(ctx, &l)).To(Succeed())
		})
	})

	Describe("A link that the other Core opens", func() {
		answer := func(ctx context.Context) (link.Link, uuid.UUID) {
			GinkgoHelper()
			key := uuid.New()
			createUser(ctx, tx, key)
			l := newLink(ctx)
			l.Route = link.Route{Variant: link.AnswerRoute{User: key}}
			return l, key
		}

		DescribeTable("Should refuse a second link of the same user",
			func(ctx SpecContext, route func(user.Key) link.Route) {
				l, key := answer(ctx)
				Expect(svc.NewWriter(tx).Create(ctx, &l)).To(Succeed())
				again := newLink(ctx)
				again.Route = route(key)
				Expect(svc.NewWriter(tx).Create(ctx, &again)).To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(key.String())),
				))
			},
			Entry("that the other Core opens", func(key user.Key) link.Route {
				return link.Route{Variant: link.AnswerRoute{User: key}}
			}),
			Entry("that this Core opens", func(key user.Key) link.Route {
				return dial(overTLS(nil, nil), &key)
			}),
		)

		It("Should refuse a user that does not exist", func(ctx SpecContext) {
			l := newLink(ctx)
			missing := uuid.New()
			l.Route = link.Route{Variant: link.AnswerRoute{User: missing}}
			Expect(svc.NewWriter(tx).Create(ctx, &l)).
				To(MatchError(ContainSubstring(missing.String())))
		})

		It("Should keep the user of a link", func(ctx SpecContext) {
			l, key := answer(ctx)
			Expect(svc.NewWriter(tx).Create(ctx, &l)).To(Succeed())
			Expect(services.users.NewWriter(tx).Delete(ctx, key)).To(MatchError(
				ContainSubstring("because core_link %s references it", l.Key),
			))
		})

		It("Should find the link of a user", func(ctx SpecContext) {
			create(ctx)
			l, key := answer(ctx)
			Expect(svc.NewWriter(tx).Create(ctx, &l)).To(Succeed())
			var got []link.Link
			Expect(svc.NewRetrieve().
				Where(link.MatchUsers(key)).
				Entries(&got).
				Exec(ctx, tx)).To(Succeed())
			Expect(got).To(Equal([]link.Link{l}))
		})
	})

	svctestutil.DescribeHandles(func(
		ctx SpecContext,
	) svctestutil.Handles[link.Key, *link.Link] {
		// The specs call New after ctx ends, so New makes no secret. A user belongs to
		// one link, so the links name none.
		base := newLink(ctx)
		base.Route = dial(overTLS(nil, nil), nil)
		return svctestutil.Handles[link.Key, *link.Link]{
			Tx: tx,
			New: func(name string, h handle.Handle) *link.Link {
				l := base
				l.Key, l.Name, l.Handle = uuid.New(), name, h
				return &l
			},
			Handle: func(l *link.Link) handle.Handle { return l.Handle },
			Create: func(ctx context.Context, l *link.Link, _ bool) error {
				return svc.NewWriter(tx).Create(ctx, l)
			},
			RefusesTaken: true,
			SetHandle: func(ctx context.Context, key link.Key, h handle.Handle) error {
				return svc.NewWriter(tx).Apply(ctx, key, link.NewSetAction(
					link.SetPayload{Path: []string{"handle"}, Value: h},
				))
			},
			Matched: func(
				ctx context.Context,
				where filter.String,
			) ([]*link.Link, error) {
				match, err := link.MatchWhere(link.Where{Handle: &where})
				if err != nil {
					return nil, err
				}
				var ls []link.Link
				err = svc.NewRetrieve().Where(match).Entries(&ls).Exec(ctx, tx)
				return lo.ToSlicePtr(ls), err
			},
		}
	})

	Describe("Apply", func() {
		set := func(value any, path ...string) link.Action {
			return link.NewSetAction(link.SetPayload{Path: path, Value: value})
		}

		It("Should rename the link and its status", func(ctx SpecContext) {
			l := create(ctx)
			Expect(svc.NewWriter(tx).Apply(ctx, l.Key, set("Core C", "name"))).
				To(Succeed())
			Expect(retrieve(ctx, l.Key).Name).To(Equal("Core C"))
			Expect(MustSucceed(retrieveStatus(ctx, l.Key)).Name).To(Equal("Core C"))
		})

		It("Should refuse a change that Create refuses", func(ctx SpecContext) {
			l := create(ctx)
			Expect(svc.NewWriter(tx).Apply(ctx, l.Key, set(uuid.New(), "secret"))).
				To(beInvalid("secret", "does not exist"))
			Expect(retrieve(ctx, l.Key).Secret).To(Equal(l.Secret))
		})

		It("Should change only the number of backups to keep",
			func(ctx SpecContext) {
				l := newLink(ctx)
				l.Backups = &link.Backups{Interval: telem.Day, Keep: 7}
				Expect(svc.NewWriter(tx).Create(ctx, &l)).To(Succeed())
				Expect(svc.NewWriter(tx).Apply(ctx, l.Key, set(2, "backups", "keep"))).
					To(Succeed())
				Expect(retrieve(ctx, l.Key).Backups).To(HaveValue(Equal(
					link.Backups{Interval: telem.Day, Keep: 2},
				)))
			})

		DescribeTable("Should refuse backups",
			func(ctx SpecContext, field string, refused link.Backups, reason string) {
				l := newLink(ctx)
				l.Backups = &refused
				Expect(svc.NewWriter(tx).Create(ctx, &l)).
					To(beInvalid("backups."+field, reason))
				l = create(ctx)
				Expect(svc.NewWriter(tx).Apply(ctx, l.Key, set(refused, "backups"))).
					To(beInvalid("backups."+field, reason))
				Expect(retrieve(ctx, l.Key).Backups).To(BeNil())
			},
			Entry("more often than once an hour", "interval",
				link.Backups{Interval: telem.Hour - 1, Keep: 1}, "must be"),
			Entry("with none to keep", "keep",
				link.Backups{Interval: telem.Hour, Keep: 0}, "must be"),
		)

		It("Should refuse a create action", func(ctx SpecContext) {
			l := create(ctx)
			Expect(svc.NewWriter(tx).Apply(
				ctx, l.Key, link.NewCreateAction(link.CreatePayload{Link: l}),
			)).To(MatchError(validate.ErrValidation))
		})

		It("Should return not found for a missing link", func(ctx SpecContext) {
			Expect(svc.NewWriter(tx).Apply(ctx, uuid.New(), set("Core C", "name"))).
				To(MatchError(query.ErrNotFound))
		})
	})

	Describe("PlanDelete", func() {
		It("Should plan the delete of the status of a link, and write nothing", func(
			ctx SpecContext,
		) {
			l := create(ctx)
			effects := MustSucceed(svc.PlanDelete(ctx, tx, []link.Key{l.Key}))
			Expect(effects.Restricts).To(BeEmpty())
			Expect(effects.Cascades).To(HaveLen(1))
			Expect(effects.Cascades[0].Holder.Table).To(Equal("status"))
			Expect(retrieve(ctx, l.Key).Name).To(Equal(l.Name))
		})
	})

	Describe("Changes", func() {
		It("Should return the link that a commit creates and deletes", func(
			ctx SpecContext,
		) {
			var kinds []gorp.ChangeKind
			DeferCleanup(db.Observe().OnChange(
				func(_ context.Context, c gorp.Commit) {
					for ch := range svc.Changes(c) {
						kinds = append(kinds, ch.Kind)
					}
				},
			))
			l := create(ctx)
			Expect(tx.Commit(ctx)).To(Succeed())
			Expect(kinds).To(Equal([]gorp.ChangeKind{gorp.ChangeCreate}))
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Delete(ctx, l.Key)
			})).To(Succeed())
			Expect(kinds).To(Equal([]gorp.ChangeKind{
				gorp.ChangeCreate, gorp.ChangeDelete,
			}))
		})
	})

	Describe("Delete", func() {
		It("Should remove the link and its status", func(ctx SpecContext) {
			l := create(ctx)
			Expect(services.secrets.NewWriter(tx).Delete(ctx, l.Secret)).To(MatchError(
				ContainSubstring("because core_link %s references it", l.Key),
			))
			Expect(svc.NewWriter(tx).Delete(ctx, l.Key)).To(Succeed())
			Expect(svc.NewRetrieve().
				Where(link.MatchKeys(l.Key)).
				Exists(ctx, tx)).To(BeFalse())
			Expect(retrieveStatus(ctx, l.Key)).Error().
				To(MatchError(query.ErrNotFound))
			Expect(services.secrets.NewWriter(tx).Delete(ctx, l.Secret)).To(Succeed())
		})

		It("Should be idempotent", func(ctx SpecContext) {
			Expect(svc.NewWriter(tx).Delete(ctx, uuid.New())).To(Succeed())
		})
	})

	It("Should record the keys of a create in the idempotency index", func(
		ctx SpecContext,
	) {
		rec := gorp.IdempotencyRecord[link.Key]{
			Keys: []link.Key{uuid.New()}, Hash: []byte{1},
		}
		Expect(svc.Idempotency().Set(ctx, tx, "user", "a", rec)).To(Succeed())
		Expect(svc.Idempotency().Get(tx, "user", "a")).To(Equal(rec))
	})

	Describe("Resources", func() {
		It("Should name a link by its resource ID", func(ctx SpecContext) {
			l := create(ctx)
			Expect(svc.Resources().Retrieve(ctx, tx, []resource.ID{l.ResourceID()})).
				To(Equal([]resource.Resource{{ID: l.ResourceID(), Name: l.Name}}))
		})

		It("Should find a link by its name", func(ctx SpecContext) {
			l := create(ctx)
			res := MustSucceed(svc.Resources().Search(
				ctx, tx, search.Query[resource.ID]{Term: "core", Limit: 10},
			))
			Expect(res.Keys).To(ContainElement(l.ResourceID()))
		})

		It("Should reject a resource ID with a malformed key", func(ctx SpecContext) {
			Expect(svc.Resources().Retrieve(ctx, tx, []resource.ID{{
				Type: resource.TypeCoreLink, Key: "core_a",
			}})).Error().To(MatchError(validate.ErrValidation))
		})
	})
})
