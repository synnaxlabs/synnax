// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package api_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/auth/session"
	apigroup "github.com/synnaxlabs/synnax/pkg/api/group"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	rbactestutil "github.com/synnaxlabs/synnax/pkg/service/access/rbac/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Name clash", func() {
	var (
		stand project.Project
		held  group.Group
	)
	BeforeEach(func(ctx SpecContext) {
		stand = project.Project{Name: "stand-" + uuid.New().String()}
		held = group.Group{
			Name:   "Pressures",
			Handle: channeltestutil.UniqueChannelName(),
			Scope:  resource.TypeChannel,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			if err := svc.Project.NewWriter(tx).Create(ctx, &stand); err != nil {
				return err
			}
			held.Parent = new(project.ResourceID(stand.Key))
			return svc.Group.NewWriter(tx).Create(ctx, &held)
		})).To(Succeed())
	})
	// create creates a global folder with the handle of held as the holder of token.
	create := func(token string) error {
		GinkgoHelper()
		return post(token, "/api/v1/group/create", apigroup.CreateRequest{
			Groups: []group.Group{{
				Name: "Valves", Handle: held.Handle, Scope: resource.TypeChannel,
			}},
		}, nil)
	}
	// login returns the session token of a new user who can create folders and read the
	// records of objects.
	login := func(ctx SpecContext, objects ...resource.ID) string {
		GinkgoHelper()
		creds := auth.Credentials{
			Username: "user-" + uuid.New().String(),
			Password: "synnax-password",
		}
		u := MustSucceed(rbactestutil.CreateUser(
			ctx, db, svc.RBAC, svc.User, user.User{Name: creds.Username},
		))
		for action, on := range map[access.Action][]resource.ID{
			access.ActionCreate:   {{Type: resource.TypeGroup}},
			access.ActionRetrieve: append(objects, resource.ID{Type: resource.TypeGroup}),
		} {
			MustSucceed(rbactestutil.Grant(
				ctx, db, svc.RBAC, svc.User, u.Key, []access.Action{action}, on...,
			))
		}
		hash := MustSucceed(svc.Password.Hash(ctx, creds.Password))
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Password.NewWriter(tx).
				Set(ctx, u.ResourceID(), creds.Username, hash)
		})).To(Succeed())
		var res session.CreateResponse
		Expect(post("", "/api/v1/auth/session/create", session.CreateRequest{
			Proof: auth.Proof{Variant: auth.PasswordProof{Credentials: creds}},
		}, &res)).To(Succeed())
		return res.Token
	}

	It("Should name the project that holds the handle", func(ctx SpecContext) {
		token := login(ctx, project.ResourceID(stand.Key))
		Expect(create(token)).To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring(
				"a group with the handle "+held.Handle+" already exists in the project "+stand.Name,
			)),
		))
	})

	It("Should not name a project that the caller cannot retrieve", func(
		ctx SpecContext,
	) {
		Expect(create(login(ctx))).To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring(
				"a group with the handle "+held.Handle+" already exists in a project",
			)),
			Not(MatchError(ContainSubstring(stand.Name))),
			Not(MatchError(ContainSubstring(stand.Key.String()))),
		))
	})

	It("Should name no project for a clash in Global", func(
		ctx SpecContext,
	) {
		wide := group.Group{
			Name:   "Pressures",
			Handle: channeltestutil.UniqueChannelName(),
			Scope:  resource.TypeChannel,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Group.NewWriter(tx).Create(ctx, &wide)
		})).To(Succeed())
		Expect(post(rootToken, "/api/v1/group/create", apigroup.CreateRequest{
			Groups: []group.Group{{
				Name: "Valves", Handle: wide.Handle, Scope: resource.TypeChannel,
			}},
		}, nil)).To(MatchError(HaveSuffix(
			"a group with the handle " + wide.Handle + " already exists",
		)))
	})
})
