// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package rack_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	apirack "github.com/synnaxlabs/synnax/pkg/api/rack"
	. "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/rack/update"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Update", func() {
	var (
		r     rack.Rack
		check update.Check
		tasks []uuid.UUID
	)
	BeforeEach(func(ctx SpecContext) {
		r = rack.Rack{Name: "Updated"}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Rack.NewWriter(tx).Create(ctx, &r)
		})).To(Succeed())
		check = update.Check{
			Version:   "0.63.0",
			Platform:  "linux",
			Instance:  uuid.New(),
			Updatable: true,
		}
		tasks = []uuid.UUID{uuid.New()}
	})

	Describe("CheckUpdate", func() {
		It("Should give the calling rack the request of a person", func(
			ctx SpecContext,
		) {
			rackCtx := SubjectCtx(ctx, r.ResourceID())
			Expect(MustSucceed(checkUpdate(rackCtx, check)).Request).To(BeNil())
			u := CreateUser(ctx, db, svc)
			grant(ctx, access.ActionUpdate, u.ResourceID(), r.ResourceID())
			MustSucceed(requestUpdate(AuthedCtx(ctx, u), apirack.RequestUpdateRequest{
				Key:     r.Key,
				Version: check.Version,
				Tasks:   tasks,
			}))
			res := MustSucceed(checkUpdate(rackCtx, check))
			Expect(res.Request.Key).ToNot(Equal(uuid.Nil()))
			Expect(res.Request.Version).To(Equal(check.Version))
			Expect(res.Request.Tasks).To(Equal(tasks))
		})

		It("Should refuse a user, also one who can update every rack", func(
			ctx SpecContext,
		) {
			u := CreateUser(ctx, db, svc)
			for _, action := range Writes() {
				grant(ctx, action, u.ResourceID(), r.ResourceID())
			}
			Expect(checkUpdate(
				AuthedCtx(ctx, u),
				check,
			)).Error().To(SatisfyAll(
				MatchError(access.ErrDenied),
				MatchError(ContainSubstring("only a rack can check for its update")),
			))
		})

		It("Should refuse a narrowed session of the rack", func(ctx SpecContext) {
			Expect(checkUpdate(
				SessionCtx(ctx, auth.Session{
					Subject: r.ResourceID(),
					Scope: &auth.Scope{
						Name: "Through Core B",
						Permissions: []auth.Permission{{
							Types:   []resource.Type{resource.TypeRack},
							Actions: access.AllActions,
						}},
					},
				}),
				check,
			)).Error().To(MatchError(access.ErrDenied))
			Expect(svc.RackUpdate.Retrieve(r.Key).Check).To(BeNil())
		})

		It("Should refuse an embedded rack", func(ctx SpecContext) {
			Expect(checkUpdate(
				SubjectCtx(ctx, svc.Rack.EmbeddedKey.ResourceID()),
				check,
			)).Error().To(MatchError(validate.ErrValidation))
		})

		It("Should refuse a rack that does not exist", func(ctx SpecContext) {
			Expect(checkUpdate(
				SubjectCtx(ctx, rack.Key(65000).ResourceID()),
				check,
			)).Error().To(MatchError(query.ErrNotFound))
		})
	})

	Describe("RequestUpdate", func() {
		BeforeEach(func() { svc.RackUpdate.Check(r.Key, check) })

		It("Should refuse a user with only retrieve on the rack", func(
			ctx SpecContext,
		) {
			u := CreateUser(ctx, db, svc)
			grant(ctx, access.ActionRetrieve, u.ResourceID(), r.ResourceID())
			Expect(requestUpdate(
				AuthedCtx(ctx, u),
				apirack.RequestUpdateRequest{Key: r.Key, Version: check.Version},
			)).Error().To(Denied(u, access.ActionUpdate, r.ResourceID()))
			Expect(svc.RackUpdate.Retrieve(r.Key).Requested).To(BeNil())
		})

		It("Should refuse a release that the Core does not have", func(
			ctx SpecContext,
		) {
			u := CreateUser(ctx, db, svc)
			grant(ctx, access.ActionUpdate, u.ResourceID(), r.ResourceID())
			Expect(requestUpdate(
				AuthedCtx(ctx, u),
				apirack.RequestUpdateRequest{Key: r.Key, Version: "0.99.0"},
			)).Error().To(MatchError(validate.ErrValidation))
		})

		It("Should refuse an embedded rack", func(ctx SpecContext) {
			u := CreateUser(ctx, db, svc)
			id := svc.Rack.EmbeddedKey.ResourceID()
			grant(ctx, access.ActionUpdate, u.ResourceID(), id)
			Expect(requestUpdate(
				AuthedCtx(ctx, u),
				apirack.RequestUpdateRequest{Key: svc.Rack.EmbeddedKey},
			)).Error().To(MatchError(
				ContainSubstring("an embedded Driver updates with its Core"),
			))
		})
	})

	Describe("RetrieveUpdate", func() {
		BeforeEach(func() { svc.RackUpdate.Check(r.Key, check) })

		It("Should return the state to a user with update on the rack", func(
			ctx SpecContext,
		) {
			u := CreateUser(ctx, db, svc)
			grant(ctx, access.ActionUpdate, u.ResourceID(), r.ResourceID())
			res := MustSucceed(retrieveUpdate(
				AuthedCtx(ctx, u),
				apirack.RetrieveUpdateRequest{Key: r.Key},
			))
			Expect(res.State.Check).To(HaveValue(Equal(check)))
		})

		It("Should refuse a user with only retrieve on the rack", func(
			ctx SpecContext,
		) {
			u := CreateUser(ctx, db, svc)
			grant(ctx, access.ActionRetrieve, u.ResourceID(), r.ResourceID())
			Expect(retrieveUpdate(
				AuthedCtx(ctx, u),
				apirack.RetrieveUpdateRequest{Key: r.Key},
			)).Error().To(Denied(u, access.ActionUpdate, r.ResourceID()))
		})
	})
})
