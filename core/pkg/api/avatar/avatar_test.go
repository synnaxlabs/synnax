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
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/gorp"
	apiavatar "github.com/synnaxlabs/synnax/pkg/api/avatar"
	. "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/synnax/pkg/service/avatar"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("ServiceConfig", func() {
	full := func() apiavatar.ServiceConfig {
		return apiavatar.ServiceConfig{
			DB:     &gorp.DB{},
			Avatar: &avatar.Service{},
			RBAC:   &rbac.Service{},
		}
	}

	Describe("Validate", func() {
		It("Should succeed when every service is set", func() {
			Expect(full().Validate()).To(Succeed())
		})

		DescribeTable(
			"Should fail when a service is missing",
			func(unset func(*apiavatar.ServiceConfig), msg string) {
				cfg := full()
				unset(&cfg)
				Expect(cfg.Validate()).To(MatchError(msg))
			},
			Entry(
				"db",
				func(c *apiavatar.ServiceConfig) { c.DB = nil },
				"db: must be non-nil",
			),
			Entry(
				"avatar",
				func(c *apiavatar.ServiceConfig) { c.Avatar = nil },
				"avatar: must be non-nil",
			),
			Entry(
				"rbac",
				func(c *apiavatar.ServiceConfig) { c.RBAC = nil },
				"rbac: must be non-nil",
			),
		)
	})

	Describe("Override", func() {
		It("Should take the other config's services when set", func() {
			cfg := full()
			merged := apiavatar.ServiceConfig{}.Override(cfg)
			Expect(merged.DB).To(BeIdenticalTo(cfg.DB))
			Expect(merged.Avatar).To(BeIdenticalTo(cfg.Avatar))
			Expect(merged.RBAC).To(BeIdenticalTo(cfg.RBAC))
		})

		It("Should keep the receiver's services when the other's are nil", func() {
			cfg := full()
			merged := cfg.Override(apiavatar.ServiceConfig{})
			Expect(merged.DB).To(BeIdenticalTo(cfg.DB))
			Expect(merged.Avatar).To(BeIdenticalTo(cfg.Avatar))
			Expect(merged.RBAC).To(BeIdenticalTo(cfg.RBAC))
		})
	})
})

var _ = Describe("NewService", func() {
	It("Should return an error when the config is invalid", func() {
		Expect(apiavatar.NewService(apiavatar.ServiceConfig{})).Error().
			To(MatchError(ContainSubstring("db: must be non-nil")))
	})
})

var _ = Describe("Avatars", func() {
	var (
		bob, eve      user.User
		asRoot, asBob func(context.Context) freighter.Context
		// asNarrowedBob is bob in a session with a scope that allows every action on
		// the resource types.
		asNarrowedBob func(context.Context, ...resource.Type) context.Context
		setOf         func(resource.ID) apiavatar.SetRequest
		avatarOf      func(context.Context, resource.ID) avatar.Avatar
		denied        func(access.Action, resource.ID) OmegaMatcher
	)
	BeforeEach(func(ctx SpecContext) {
		bob = createUser(ctx, "bob-"+uuid.New().String(), "synnax-password")
		eve = createUser(ctx, "eve-"+uuid.New().String(), "synnax-password")
		asRoot = func(ctx context.Context) freighter.Context {
			GinkgoHelper()
			return logIn(ctx, creds.Username)
		}
		asBob = func(ctx context.Context) freighter.Context {
			GinkgoHelper()
			return logIn(ctx, bob.Name)
		}
		asNarrowedBob = func(
			ctx context.Context,
			types ...resource.Type,
		) context.Context {
			return SessionCtx(ctx, auth.Session{
				Subject: bob.ResourceID(),
				Scope: &auth.Scope{
					Name: "narrowed",
					Permissions: []auth.Permission{
						{Types: types, Actions: access.AllActions},
					},
				},
			})
		}
		setOf = func(subject resource.ID) apiavatar.SetRequest {
			GinkgoHelper()
			return apiavatar.SetRequest{Subject: subject, Image: picture()}
		}
		avatarOf = func(ctx context.Context, subject resource.ID) avatar.Avatar {
			GinkgoHelper()
			res := MustSucceed(retrieveAvatars(asRoot(ctx), apiavatar.RetrieveRequest{
				Subjects: []resource.ID{subject},
			}))
			Expect(res.Avatars).To(HaveLen(1))
			return res.Avatars[0]
		}
		denied = func(action access.Action, subject resource.ID) OmegaMatcher {
			return SatisfyAll(
				MatchError(access.ErrDenied),
				MatchError(ContainSubstring("cannot %s %s", action, subject)),
			)
		}
	})

	Describe("Set", func() {
		It("Should give the caller a picture by default", func(ctx SpecContext) {
			MustSucceed(setAvatar(asBob(ctx), setOf(resource.ID{})))
			Expect(avatarOf(ctx, bob.ResourceID()).Variant).
				To(BeAssignableToTypeOf(avatar.UploadedAvatar{}))
		})

		It("Should let a user name itself", func(ctx SpecContext) {
			MustSucceed(setAvatar(asBob(ctx), setOf(bob.ResourceID())))
			Expect(avatarOf(ctx, bob.ResourceID()).Variant).
				To(BeAssignableToTypeOf(avatar.UploadedAvatar{}))
		})

		It("Should let the owner give another user a picture", func(ctx SpecContext) {
			MustSucceed(setAvatar(asRoot(ctx), setOf(eve.ResourceID())))
			MustSucceed(setAvatar(asRoot(ctx), setOf(eve.ResourceID())))
			Expect(
				avatarOf(ctx, eve.ResourceID()).Base().Subject,
			).To(Equal(eve.ResourceID()))
		})

		It("Should need create on another user for its first avatar", func(
			ctx SpecContext,
		) {
			grant(ctx, bob.Key, access.ActionUpdate, eve.ResourceID())
			Expect(setAvatar(asBob(ctx), setOf(eve.ResourceID()))).Error().
				To(denied(access.ActionCreate, eve.ResourceID()))
			grant(ctx, bob.Key, access.ActionCreate, eve.ResourceID())
			MustSucceed(setAvatar(asBob(ctx), setOf(eve.ResourceID())))
		})

		It("Should need update on another user for its next avatar", func(
			ctx SpecContext,
		) {
			MustSucceed(setAvatar(asRoot(ctx), setOf(eve.ResourceID())))
			grant(ctx, bob.Key, access.ActionCreate, eve.ResourceID())
			Expect(setAvatar(asBob(ctx), setOf(eve.ResourceID()))).Error().
				To(denied(access.ActionUpdate, eve.ResourceID()))
			grant(ctx, bob.Key, access.ActionUpdate, eve.ResourceID())
			MustSucceed(setAvatar(asBob(ctx), setOf(eve.ResourceID())))
		})

		It("Should deny a caller before it reads the image", func(ctx SpecContext) {
			Expect(setAvatar(asBob(ctx), apiavatar.SetRequest{
				Subject: eve.ResourceID(),
				Image:   []byte("not an image"),
			})).Error().To(denied(access.ActionCreate, eve.ResourceID()))
		})

		It("Should deny the user itself in a session that a scope narrows", func(
			ctx SpecContext,
		) {
			Expect(setAvatar(
				asNarrowedBob(ctx, resource.TypeUser),
				setOf(bob.ResourceID()),
			)).Error().To(MatchError(access.ErrDenied))
		})

		It("Should refuse a file that is not a picture", func(ctx SpecContext) {
			Expect(setAvatar(asBob(ctx), apiavatar.SetRequest{
				Image: []byte("not an image"),
			})).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("image: ")),
			))
		})

		It("Should refuse a user that does not exist", func(ctx SpecContext) {
			missing := user.ResourceID(uuid.New())
			Expect(setAvatar(asRoot(ctx), setOf(missing))).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(
					ContainSubstring("subject: user %s does not exist", missing.Key),
				),
			))
		})
	})

	Describe("Remove", func() {
		It("Should take the caller's picture away by default", func(ctx SpecContext) {
			MustSucceed(setAvatar(asBob(ctx), setOf(resource.ID{})))
			MustSucceed(removeAvatar(asBob(ctx), apiavatar.RemoveRequest{}))
			Expect(avatarOf(ctx, bob.ResourceID()).Variant).
				To(BeAssignableToTypeOf(avatar.RemovedAvatar{}))
		})

		It(
			"Should let the owner take another user's picture away",
			func(ctx SpecContext) {
				MustSucceed(setAvatar(asBob(ctx), setOf(resource.ID{})))
				MustSucceed(removeAvatar(asRoot(ctx), apiavatar.RemoveRequest{
					Subject: bob.ResourceID(),
				}))
				Expect(avatarOf(ctx, bob.ResourceID()).Variant).
					To(BeAssignableToTypeOf(avatar.RemovedAvatar{}))
			},
		)

		It("Should need update on another user that has a picture", func(
			ctx SpecContext,
		) {
			MustSucceed(setAvatar(asRoot(ctx), setOf(eve.ResourceID())))
			req := apiavatar.RemoveRequest{Subject: eve.ResourceID()}
			Expect(removeAvatar(asBob(ctx), req)).Error().
				To(denied(access.ActionUpdate, eve.ResourceID()))
			grant(ctx, bob.Key, access.ActionUpdate, eve.ResourceID())
			MustSucceed(removeAvatar(asBob(ctx), req))
		})

		It("Should need create on another user that has no avatar", func(
			ctx SpecContext,
		) {
			req := apiavatar.RemoveRequest{Subject: eve.ResourceID()}
			Expect(removeAvatar(asBob(ctx), req)).Error().
				To(denied(access.ActionCreate, eve.ResourceID()))
			grant(ctx, bob.Key, access.ActionCreate, eve.ResourceID())
			MustSucceed(removeAvatar(asBob(ctx), req))
		})
	})

	Describe("Reset", func() {
		It("Should delete the caller's avatar by default", func(ctx SpecContext) {
			MustSucceed(setAvatar(asBob(ctx), setOf(resource.ID{})))
			MustSucceed(resetAvatar(asBob(ctx), apiavatar.ResetRequest{}))
			Expect(retrieveAvatars(asBob(ctx), apiavatar.RetrieveRequest{})).
				To(HaveField("Avatars", BeEmpty()))
		})

		It("Should do nothing for a user with no avatar", func(ctx SpecContext) {
			MustSucceed(resetAvatar(asBob(ctx), apiavatar.ResetRequest{}))
		})

		It("Should need delete on another user", func(ctx SpecContext) {
			MustSucceed(setAvatar(asRoot(ctx), setOf(eve.ResourceID())))
			req := apiavatar.ResetRequest{Subject: eve.ResourceID()}
			grant(ctx, bob.Key, access.ActionUpdate, eve.ResourceID())
			Expect(resetAvatar(asBob(ctx), req)).Error().
				To(denied(access.ActionDelete, eve.ResourceID()))
			grant(ctx, bob.Key, access.ActionDelete, eve.ResourceID())
			MustSucceed(resetAvatar(asBob(ctx), req))
		})
	})

	DescribeTable(
		"Should refuse a subject that is not a user",
		func(ctx SpecContext, call func(context.Context, resource.ID) error) {
			Expect(
				call(ctx, resource.ID{Type: resource.TypeRack, Key: "1"}),
			).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("subject: must be a user, not a rack")),
			))
		},
		Entry("set", func(ctx context.Context, subject resource.ID) error {
			_, err := setAvatar(asRoot(ctx), setOf(subject))
			return err
		}),
		Entry("remove", func(ctx context.Context, subject resource.ID) error {
			_, err := removeAvatar(
				asRoot(ctx),
				apiavatar.RemoveRequest{Subject: subject},
			)
			return err
		}),
		Entry("reset", func(ctx context.Context, subject resource.ID) error {
			_, err := resetAvatar(asRoot(ctx), apiavatar.ResetRequest{Subject: subject})
			return err
		}),
	)

	Describe("Retrieve", func() {
		It("Should return the caller's avatar by default", func(ctx SpecContext) {
			MustSucceed(setAvatar(asBob(ctx), setOf(resource.ID{})))
			res := MustSucceed(retrieveAvatars(asBob(ctx), apiavatar.RetrieveRequest{}))
			Expect(res.Avatars).To(HaveExactElements(
				WithTransform(
					avatar.Avatar.Base,
					HaveField("Subject", bob.ResourceID()),
				),
			))
		})

		It("Should leave out a user with no avatar", func(ctx SpecContext) {
			MustSucceed(setAvatar(asBob(ctx), setOf(resource.ID{})))
			res := MustSucceed(retrieveAvatars(asRoot(ctx), apiavatar.RetrieveRequest{
				Subjects: []resource.ID{eve.ResourceID(), bob.ResourceID()},
			}))
			Expect(res.Avatars).To(HaveExactElements(
				WithTransform(
					avatar.Avatar.Base,
					HaveField("Subject", bob.ResourceID()),
				),
			))
		})

		It("Should return no avatars when the caller has none", func(ctx SpecContext) {
			Expect(retrieveAvatars(asBob(ctx), apiavatar.RetrieveRequest{})).
				To(HaveField("Avatars", BeEmpty()))
		})

		It("Should need retrieve on another user", func(ctx SpecContext) {
			MustSucceed(setAvatar(asRoot(ctx), setOf(eve.ResourceID())))
			req := apiavatar.RetrieveRequest{Subjects: []resource.ID{eve.ResourceID()}}
			Expect(retrieveAvatars(asBob(ctx), req)).Error().
				To(denied(access.ActionRetrieve, eve.ResourceID()))
			grant(ctx, bob.Key, access.ActionRetrieve, eve.ResourceID())
			Expect(
				retrieveAvatars(asBob(ctx), req),
			).To(HaveField("Avatars", HaveLen(1)))
		})

		It("Should need retrieve on each user in a session that a scope narrows", func(
			ctx SpecContext,
		) {
			MustSucceed(setAvatar(asRoot(ctx), setOf(bob.ResourceID())))
			MustSucceed(setAvatar(asRoot(ctx), setOf(eve.ResourceID())))
			ofEve := apiavatar.RetrieveRequest{
				Subjects: []resource.ID{eve.ResourceID()},
			}
			users := asNarrowedBob(ctx, resource.TypeUser)
			Expect(retrieveAvatars(users, apiavatar.RetrieveRequest{})).Error().
				To(denied(access.ActionRetrieve, bob.ResourceID()))
			grant(ctx, bob.Key, access.ActionRetrieve, bob.ResourceID())
			grant(ctx, bob.Key, access.ActionRetrieve, eve.ResourceID())
			Expect(retrieveAvatars(users, apiavatar.RetrieveRequest{})).
				To(HaveField("Avatars", HaveLen(1)))
			Expect(retrieveAvatars(users, ofEve)).
				To(HaveField("Avatars", HaveLen(1)))
			Expect(retrieveAvatars(asNarrowedBob(ctx, resource.TypeChannel), ofEve)).
				Error().To(denied(access.ActionRetrieve, eve.ResourceID()))
		})
	})
})
