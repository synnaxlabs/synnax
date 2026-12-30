// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package avatar_test

import (
	"context"
	"image/color"
	"net/http"
	"sync/atomic"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/role"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/synnax/pkg/service/auth/oidc"
	"github.com/synnaxlabs/synnax/pkg/service/auth/oidc/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/avatar"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	"github.com/synnaxlabs/x/types"
)

var _ = Describe("Provider pictures", func() {
	const redirect = "http://127.0.0.1:4242/callback"
	var (
		db     *gorp.DB
		users  *user.Service
		svc    *avatar.Service
		logins *oidc.Service
		idp    *testutil.Provider
		white  []byte
		black  []byte
	)
	BeforeEach(func(ctx SpecContext) {
		db = DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		users = MustOpen(user.OpenService(ctx, user.ServiceConfig{DB: db}))
		roles := MustOpen(role.OpenService(ctx, role.ServiceConfig{DB: db}))
		viewer := role.Role{Name: "viewer"}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return roles.NewWriter(tx, false).Create(ctx, &viewer)
		})).To(Succeed())
		idp = testutil.NewProvider()
		DeferCleanup(idp.Close)
		svc = MustOpen(avatar.OpenService(ctx, avatar.ServiceConfig{DB: db}))
		logins = MustOpen(oidc.OpenService(ctx, oidc.ServiceConfig{
			DB:          db,
			User:        users,
			NewUserRole: viewer.Key,
			Providers: []oidc.Provider{{
				Name: "idp", Issuer: idp.Issuer(), ClientID: testutil.ClientID,
				UserCreationEnabled: true,
			}},
			CopyPicture: svc.CopyPicture,
		}))
		StartRun(logins.Run)
		white = encodePNG(solid(8, 8, color.White))
		black = encodePNG(solid(8, 8, color.Black))
	})
	// serve serves a picture at a new path of the provider.
	serve := func(body []byte) string {
		return idp.Serve("/"+uuid.New().String(), func(
			w http.ResponseWriter,
			_ *http.Request,
		) {
			MustSucceed(w.Write(body))
		})
	}
	// logIn logs the account ada in and returns the identity of its user.
	logIn := func(ctx context.Context, g testutil.Grant) auth.Identity {
		GinkgoHelper()
		g.Subject, g.Verifier, g.RedirectURI = "ada", "v", redirect
		g.Nonce = "n"
		code := uuid.New().String()
		idp.Grant(code, g)
		return MustSucceed(logins.Authenticate(ctx, auth.Proof{Variant: auth.OIDCProof{
			OIDCCredentials: auth.OIDCCredentials{
				Provider: "idp", Code: code, Verifier: "v", Nonce: "n",
				RedirectURI: redirect,
			},
		}}))
	}
	// settled logs in once more with a picture that marks the end of its copy, so every
	// earlier copy is done when it returns. Run copies one picture at a time.
	settled := func(ctx context.Context) {
		GinkgoHelper()
		var asked atomic.Bool
		u := idp.Serve("/"+uuid.New().String(), func(
			w http.ResponseWriter,
			_ *http.Request,
		) {
			asked.Store(true)
			w.WriteHeader(http.StatusNotFound)
		})
		code := uuid.New().String()
		idp.Grant(code, testutil.Grant{
			Subject: "marker-" + code, Verifier: "v", Nonce: "n",
			RedirectURI: redirect, Picture: u,
		})
		MustSucceed(logins.Authenticate(ctx, auth.Proof{Variant: auth.OIDCProof{
			OIDCCredentials: auth.OIDCCredentials{
				Provider: "idp", Code: code, Verifier: "v", Nonce: "n",
				RedirectURI: redirect,
			},
		}}))
		Eventually(asked.Load).Should(BeTrue())
	}
	copied := func(ctx context.Context, subject resource.ID) avatar.ProviderAvatar {
		GinkgoHelper()
		avatars := retrieve(ctx, db, svc, subject)
		Expect(avatars).To(HaveLen(1))
		v, ok := avatars[0].Variant.(avatar.ProviderAvatar)
		return MustBeOK(v, ok)
	}
	write := func(ctx context.Context, f func(avatar.Writer) error) {
		GinkgoHelper()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return f(svc.NewWriter(tx))
		})).To(Succeed())
	}
	upload := func(ctx context.Context, subject resource.ID) {
		GinkgoHelper()
		img := MustSucceed(svc.Prepare(ctx, white))
		write(ctx, func(w avatar.Writer) error { return w.Set(ctx, subject, img) })
	}

	Describe("a running service", func() {
		BeforeEach(func() { StartRun(svc.Run) })

		It("Should copy the picture of a login", func(ctx SpecContext) {
			identity := logIn(ctx, testutil.Grant{Picture: serve(white)})
			settled(ctx)
			v := copied(ctx, identity.Subject)
			Expect(v.Link).To(Equal(identity.Credential))
			// The start of a JPEG file.
			Expect(v.Image[:3]).To(Equal([]byte{0xff, 0xd8, 0xff}))
		})
		It("Should follow a new picture and keep the key", func(ctx SpecContext) {
			identity := logIn(ctx, testutil.Grant{Picture: serve(white)})
			settled(ctx)
			before := copied(ctx, identity.Subject)
			logIn(ctx, testutil.Grant{Picture: serve(black)})
			settled(ctx)
			after := copied(ctx, identity.Subject)
			Expect(after.Base).To(Equal(before.Base))
			Expect(after.Image).ToNot(Equal(before.Image))
		})
		It("Should not write a picture that did not change", func(ctx SpecContext) {
			identity := logIn(ctx, testutil.Grant{Picture: serve(white)})
			settled(ctx)
			copied(ctx, identity.Subject)
			var (
				writes  atomic.Int32
				deleted atomic.Bool
			)
			DeferCleanup(db.Observe().OnChange(func(_ context.Context, c gorp.Commit) {
				for _, ch := range c.Changes {
					if ch.Record.Table != types.Name[avatar.Avatar]() {
						continue
					}
					if ch.Kind == gorp.ChangeDelete {
						deleted.Store(true)
					} else {
						writes.Add(1)
					}
				}
			}))
			logIn(ctx, testutil.Grant{Picture: serve(white)})
			settled(ctx)
			// Commits arrive in order, so the delete proves that no write came first.
			write(ctx, func(w avatar.Writer) error {
				return w.Reset(ctx, identity.Subject)
			})
			Eventually(deleted.Load).Should(BeTrue())
			Expect(writes.Load()).To(BeZero())
		})

		DescribeTable("Should keep a choice of the user",
			func(
				ctx SpecContext,
				choose func(context.Context, resource.ID),
				kind avatar.AvatarVariant,
			) {
				identity := logIn(ctx, testutil.Grant{Picture: serve(black)})
				settled(ctx)
				choose(ctx, identity.Subject)
				var asked atomic.Bool
				logIn(ctx, testutil.Grant{Picture: idp.Serve(
					"/"+uuid.New().String(),
					func(http.ResponseWriter, *http.Request) { asked.Store(true) },
				)})
				settled(ctx)
				Expect(retrieve(ctx, db, svc, identity.Subject)).To(HaveExactElements(
					HaveField("Variant", BeAssignableToTypeOf(kind)),
				))
				Expect(asked.Load()).To(BeFalse())
			},
			Entry("an upload", func(ctx context.Context, subject resource.ID) {
				upload(ctx, subject)
			}, avatar.UploadedAvatar{}),
			Entry("a removal", func(ctx context.Context, subject resource.ID) {
				write(
					ctx,
					func(w avatar.Writer) error { return w.Remove(ctx, subject) },
				)
			}, avatar.RemovedAvatar{}),
		)
		It("Should not wait for a picture, and keep an upload made during it", func(
			ctx SpecContext,
		) {
			started, release := make(chan struct{}), make(chan struct{})
			u := idp.Serve("/slow", func(w http.ResponseWriter, _ *http.Request) {
				close(started)
				<-release
				MustSucceed(w.Write(black))
			})
			identity := logIn(ctx, testutil.Grant{Picture: u})
			Eventually(started).Should(BeClosed())
			upload(ctx, identity.Subject)
			close(release)
			settled(ctx)
			Expect(retrieve(ctx, db, svc, identity.Subject)).To(HaveExactElements(
				HaveField("Variant", BeAssignableToTypeOf(avatar.UploadedAvatar{})),
			))
		})
		It("Should copy the picture again after a reset", func(ctx SpecContext) {
			identity := logIn(ctx, testutil.Grant{Picture: serve(white)})
			settled(ctx)
			upload(ctx, identity.Subject)
			write(ctx, func(w avatar.Writer) error {
				return w.Reset(ctx, identity.Subject)
			})
			Expect(retrieve(ctx, db, svc, identity.Subject)).To(BeEmpty())
			logIn(ctx, testutil.Grant{Picture: serve(white)})
			settled(ctx)
			copied(ctx, identity.Subject)
		})

		none := testutil.Grant{UserInfo: map[string]any{"sub": "ada"}}
		It("Should delete a picture that the provider no longer has", func(
			ctx SpecContext,
		) {
			identity := logIn(ctx, testutil.Grant{Picture: serve(white)})
			settled(ctx)
			logIn(ctx, none)
			settled(ctx)
			Expect(retrieve(ctx, db, svc, identity.Subject)).To(BeEmpty())
		})
		It("Should store nothing for an account with no picture", func(
			ctx SpecContext,
		) {
			identity := logIn(ctx, none)
			settled(ctx)
			Expect(retrieve(ctx, db, svc, identity.Subject)).To(BeEmpty())
		})
		DescribeTable("Should keep the picture when a copy fails",
			func(ctx SpecContext, picture func() string) {
				identity := logIn(ctx, testutil.Grant{Picture: serve(white)})
				settled(ctx)
				before := copied(ctx, identity.Subject)
				logIn(ctx, testutil.Grant{Picture: picture()})
				settled(ctx)
				Expect(copied(ctx, identity.Subject)).To(Equal(before))
			},
			Entry("to download", func() string { return idp.Issuer() + "/missing" }),
			Entry("to decode", func() string { return serve([]byte("not an image")) }),
		)
		It("Should delete the picture with its link", func(ctx SpecContext) {
			identity := logIn(ctx, testutil.Grant{Picture: serve(white)})
			settled(ctx)
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return logins.NewWriter(tx).Delete(ctx, identity.Credential)
			})).To(Succeed())
			Expect(retrieve(ctx, db, svc, identity.Subject)).To(BeEmpty())
		})
		It("Should keep an upload when the link goes", func(ctx SpecContext) {
			identity := logIn(ctx, testutil.Grant{Picture: serve(white)})
			settled(ctx)
			upload(ctx, identity.Subject)
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return logins.NewWriter(tx).Delete(ctx, identity.Credential)
			})).To(Succeed())
			Expect(retrieve(ctx, db, svc, identity.Subject)).To(HaveLen(1))
		})
		It("Should drop the picture of a link that went during the download", func(
			ctx SpecContext,
		) {
			started, release := make(chan struct{}), make(chan struct{})
			u := idp.Serve("/slow", func(w http.ResponseWriter, _ *http.Request) {
				close(started)
				<-release
				MustSucceed(w.Write(black))
			})
			identity := logIn(ctx, testutil.Grant{Picture: u})
			Eventually(started).Should(BeClosed())
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return logins.NewWriter(tx).Delete(ctx, identity.Credential)
			})).To(Succeed())
			close(release)
			settled(ctx)
			Expect(retrieve(ctx, db, svc, identity.Subject)).To(BeEmpty())
		})
		It("Should refuse a second Run, and a Close before Run returns", func(
			ctx SpecContext,
		) {
			// The login's copy proves that the first Run started.
			settled(ctx)
			Expect(svc.Run(ctx)).To(MatchError("run called twice"))
			Expect(svc.Close()).To(MatchError("close called while Run runs"))
		})
	})

	It("Should drop pictures when too many wait, and not hold a login", func(
		ctx SpecContext,
	) {
		var asked atomic.Int32
		u := idp.Serve("/counted", func(w http.ResponseWriter, _ *http.Request) {
			asked.Add(1)
			w.WriteHeader(http.StatusNotFound)
		})
		for range 70 {
			logIn(ctx, testutil.Grant{Picture: u})
		}
		StartRun(svc.Run)
		Eventually(asked.Load).Should(BeEquivalentTo(64))
		settled(ctx)
		Expect(asked.Load()).To(BeEquivalentTo(64))
	})
})

var _ = Describe("Reset", func() {
	It("Should do nothing for a subject with no avatar", func(ctx SpecContext) {
		db := DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		alice := createUser(ctx, db, openUsers(ctx, db))
		svc := MustOpen(avatar.OpenService(ctx, avatar.ServiceConfig{DB: db}))
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Reset(ctx, alice)
		})).To(Succeed())
	})
})
