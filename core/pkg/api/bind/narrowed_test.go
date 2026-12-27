// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package bind_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	. "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/synnax/pkg/service/auth/apikey"
	"github.com/synnaxlabs/synnax/pkg/service/panel"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/user"
)

var _ = Describe("A narrowed subject", func() {
	var u user.User
	// narrowed returns the context of a session of u that allows every action on each
	// of types.
	narrowed := func(ctx context.Context, types ...resource.Type) context.Context {
		return SessionCtx(ctx, auth.Session{
			Subject: u.ResourceID(),
			Scope: &auth.Scope{
				Name: "Alice",
				Permissions: []auth.Permission{
					{Types: types, Actions: access.AllActions},
				},
			},
		})
	}
	write := func(ctx context.Context, f apply) error {
		_, err := bind.Write(
			binder,
			func(ctx context.Context, tx gorp.Tx, _ struct{}) (struct{}, error) {
				return struct{}{}, f(ctx, tx)
			},
		)(ctx, struct{}{})
		return err
	}
	createKey := func(holder resource.ID) apply {
		return func(ctx context.Context, tx gorp.Tx) error {
			_, _, err := svc.APIKey.NewWriter(tx).
				Create(ctx, holder, "key", apikey.Expiry{})
			return err
		}
	}
	deniedHeld := func(what string) OmegaMatcher {
		return SatisfyAll(
			MatchError(access.ErrDenied),
			MatchError(ContainSubstring("cannot %s credentials", what)),
		)
	}
	BeforeEach(func(ctx SpecContext) { u = newUser(ctx) })

	Describe("On held records", func() {
		var r rack.Rack
		BeforeEach(func(ctx SpecContext) {
			r = rack.Rack{Name: uuid.New().String()}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				if err := svc.Rack.NewWriter(tx).Create(ctx, &r); err != nil {
					return err
				}
				return createKey(r.Key.ResourceID())(ctx, tx)
			})).To(Succeed())
		})

		It("Should not write what its user holds", func(ctx SpecContext) {
			Expect(
				write(narrowed(ctx), createKey(u.ResourceID())),
			).To(deniedHeld("change"))
		})

		It("Should not write what a rack that it may change holds", func(
			ctx SpecContext,
		) {
			grant(ctx, u, access.ActionCreate, r.Key.ResourceID())
			Expect(write(
				narrowed(ctx, resource.TypeRack),
				createKey(r.Key.ResourceID()),
			)).To(deniedHeld("change"))
		})

		It("Should delete a rack with what it holds", func(ctx SpecContext) {
			grant(
				ctx,
				u,
				access.ActionDelete,
				r.Key.ResourceID(),
				resource.ID{Type: resource.TypeStatus},
			)
			Expect(write(
				narrowed(ctx, resource.TypeRack, resource.TypeStatus),
				func(ctx context.Context, tx gorp.Tx) error {
					return svc.Rack.NewWriter(tx).Delete(ctx, nil, r.Key)
				},
			)).To(Succeed())
			Expect(svc.APIKey.NewRetrieve().
				Where(apikey.MatchSubjects(r.Key.ResourceID())).
				Exists(ctx, db)).To(BeFalse())
		})

		It("Should not read them", func(ctx SpecContext) {
			grant(ctx, u, access.ActionRetrieve, r.Key.ResourceID())
			Expect(bind.Read(
				binder,
				func(context.Context, bind.Snapshot, heldQuery) (struct{}, error) {
					return struct{}{}, nil
				},
			)(
				narrowed(ctx, resource.TypeRack),
				heldQuery{[]resource.ID{r.Key.ResourceID()}},
			)).Error().To(deniedHeld("read"))
		})
	})

	It("Should not own the drafts of its user", func(ctx SpecContext) {
		proj := project.Project{Name: uuid.New().String()}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Project.NewWriter(tx).Create(ctx, &proj)
		})).To(Succeed())
		grant(ctx, u, access.ActionRetrieve, proj.ResourceID())
		createDraft := func(ctx context.Context, tx gorp.Tx) error {
			return svc.Panel.NewWriter(tx).Create(ctx, &panel.Panel{
				Key:     uuid.New(),
				Name:    "draft",
				Project: &proj.Key,
				Owner:   &u.Key,
			})
		}
		Expect(write(AuthedCtx(ctx, u), createDraft)).To(Succeed())
		Expect(write(
			narrowed(ctx, resource.TypePanel, resource.TypeProject),
			createDraft,
		)).To(MatchError(access.ErrDenied))
	})
})
