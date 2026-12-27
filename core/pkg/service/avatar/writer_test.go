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
	"image/color"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/avatar"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Writer", func() {
	var (
		db    *gorp.DB
		users *gorp.Table[user.Key, *user.User]
		svc   *avatar.Service
		alice resource.ID
	)
	BeforeEach(func(ctx SpecContext) {
		db = DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		users = openUsers(ctx, db)
		svc = MustOpen(avatar.OpenService(ctx, avatar.ServiceConfig{DB: db}))
		alice = createUser(ctx, db, users)
	})
	set := func(ctx SpecContext, subject resource.ID, c color.Color) error {
		GinkgoHelper()
		img := MustSucceed(svc.Prepare(ctx, encodePNG(solid(8, 8, c))))
		return db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Set(ctx, subject, img)
		})
	}
	remove := func(ctx SpecContext, subject resource.ID) error {
		return db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Remove(ctx, subject)
		})
	}
	only := func(ctx SpecContext, subject resource.ID) avatar.Avatar {
		GinkgoHelper()
		avatars := retrieve(ctx, db, svc, subject)
		Expect(avatars).To(HaveLen(1))
		return avatars[0]
	}

	Describe("Set", func() {
		It("Should give a subject its first picture", func(ctx SpecContext) {
			Expect(set(ctx, alice, color.White)).To(Succeed())
			a := only(ctx, alice)
			Expect(a.Base().Key).ToNot(Equal(uuid.Nil()))
			Expect(a.Base().Subject).To(Equal(alice))
			Expect(a.Variant).To(BeAssignableToTypeOf(avatar.UploadedAvatar{}))
		})
		It("Should replace the picture and keep its key", func(ctx SpecContext) {
			Expect(set(ctx, alice, color.White)).To(Succeed())
			before := only(ctx, alice)
			Expect(set(ctx, alice, color.Black)).To(Succeed())
			after := only(ctx, alice)
			Expect(after.Base()).To(Equal(before.Base()))
			Expect(after).ToNot(Equal(before))
		})
		It("Should keep the pictures of two subjects apart", func(ctx SpecContext) {
			bob := createUser(ctx, db, users)
			Expect(set(ctx, alice, color.White)).To(Succeed())
			before := only(ctx, alice)
			Expect(set(ctx, bob, color.Black)).To(Succeed())
			Expect(only(ctx, alice)).To(Equal(before))
			Expect(only(ctx, bob).Base().Subject).To(Equal(bob))
		})
		It("Should replace a removal", func(ctx SpecContext) {
			Expect(remove(ctx, alice)).To(Succeed())
			Expect(set(ctx, alice, color.White)).To(Succeed())
			Expect(only(ctx, alice).Variant).
				To(BeAssignableToTypeOf(avatar.UploadedAvatar{}))
		})
	})

	Describe("Remove", func() {
		It("Should replace the picture with a removal", func(ctx SpecContext) {
			Expect(set(ctx, alice, color.White)).To(Succeed())
			before := only(ctx, alice)
			Expect(remove(ctx, alice)).To(Succeed())
			Expect(only(ctx, alice)).To(Equal(avatar.Avatar{
				Variant: avatar.RemovedAvatar{Base: before.Base()},
			}))
		})
		It("Should record a removal for a subject with no picture", func(
			ctx SpecContext,
		) {
			Expect(remove(ctx, alice)).To(Succeed())
			Expect(only(ctx, alice).Variant).
				To(BeAssignableToTypeOf(avatar.RemovedAvatar{}))
		})
	})

	DescribeTable("Should refuse a subject",
		func(ctx SpecContext, subject resource.ID, msg string) {
			Expect(set(ctx, subject, color.White)).To(SatisfyAll(
				MatchError(validate.ErrValidation), MatchError(ContainSubstring(msg)),
			))
			Expect(remove(ctx, subject)).To(SatisfyAll(
				MatchError(validate.ErrValidation), MatchError(ContainSubstring(msg)),
			))
		},
		Entry("that does not exist", user.ResourceID(uuid.New()), "does not exist"),
		Entry(
			"that is not a user",
			resource.ID{Type: resource.TypeRack, Key: "1"},
			"rack",
		),
	)

	It("Should delete the avatar with its user", func(ctx SpecContext) {
		Expect(set(ctx, alice, color.White)).To(Succeed())
		deleteUser(ctx, db, users, alice)
		Expect(retrieve(ctx, db, svc, alice)).To(BeEmpty())
	})
})

var _ = Describe("ServiceConfig", func() {
	It("Should require a database", func(ctx SpecContext) {
		Expect(avatar.OpenService(ctx)).Error().
			To(MatchError(ContainSubstring("db: must be non-nil")))
	})
})
