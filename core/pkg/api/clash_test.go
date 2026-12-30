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
	apiarc "github.com/synnaxlabs/synnax/pkg/api/arc"
	"github.com/synnaxlabs/synnax/pkg/api/auth/session"
	apigroup "github.com/synnaxlabs/synnax/pkg/api/group"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	rbactestutil "github.com/synnaxlabs/synnax/pkg/service/access/rbac/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/arc/directory"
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
			Name:  channeltestutil.UniqueChannelName(),
			Scope: resource.TypeChannel,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			if err := svc.Project.NewWriter(tx).Create(ctx, &stand); err != nil {
				return err
			}
			held.Parent = new(project.ResourceID(stand.Key))
			return svc.Group.NewWriter(tx).Create(ctx, &held)
		})).To(Succeed())
	})
	// create creates a global folder of the name of held as the holder of token.
	create := func(token string) error {
		GinkgoHelper()
		return post(token, "/api/v1/group/create", apigroup.CreateRequest{
			Groups: []group.Group{{Name: held.Name, Scope: resource.TypeChannel}},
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

	It("Should name the project that holds the name", func(ctx SpecContext) {
		token := login(ctx, project.ResourceID(stand.Key))
		Expect(create(token)).To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring(
				"a group named "+held.Name+" already exists in the project "+stand.Name,
			)),
		))
	})

	It("Should not name a project that the caller cannot retrieve", func(
		ctx SpecContext,
	) {
		Expect(create(login(ctx))).To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring(
				"a group named "+held.Name+" already exists in a project",
			)),
			Not(MatchError(ContainSubstring(stand.Name))),
			Not(MatchError(ContainSubstring(stand.Key.String()))),
		))
	})

	It("Should name no project for a clash in Global", func(
		ctx SpecContext,
	) {
		wide := group.Group{
			Name:  channeltestutil.UniqueChannelName(),
			Scope: resource.TypeChannel,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Group.NewWriter(tx).Create(ctx, &wide)
		})).To(Succeed())
		Expect(post(rootToken, "/api/v1/group/create", apigroup.CreateRequest{
			Groups: []group.Group{{Name: wide.Name, Scope: resource.TypeChannel}},
		}, nil)).To(MatchError(HaveSuffix(
			"a group named " + wide.Name + " already exists",
		)))
	})

	Describe("Arc", func() {
		var root directory.Key
		// makeDirectory creates a directory of the name of held in p as the holder of
		// token.
		makeDirectory := func(token string, p *project.Key) error {
			GinkgoHelper()
			return post(token, "/api/v1/arc/directory/create",
				apiarc.CreateDirectoryRequest{Directories: []directory.Directory{
					{Name: held.Name, Parent: &root, Project: p},
				}}, nil)
		}
		BeforeEach(func(ctx SpecContext) {
			var r directory.Directory
			Expect(svc.Arc.NewDirectoryRetrieve().
				Where(directory.MatchNested(false)).
				Entry(&r).
				Exec(ctx, db)).To(Succeed())
			root = r.Key
			d := directory.Directory{Name: held.Name, Project: &stand.Key}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Arc.NewWriter(tx).CreateDirectory(ctx, &d, root)
			})).To(Succeed())
		})

		It("Should name the project that holds the name", func() {
			named := "directories.0.name: a folder with this name already exists " +
				"in the project \"" + stand.Name + "\""
			Expect(
				makeDirectory(rootToken, &stand.Key),
			).To(MatchError(HavePrefix(named)))
			Expect(makeDirectory(rootToken, nil)).To(MatchError(HavePrefix(named)))
		})

		It("Should not name a project that the caller cannot retrieve", func(
			ctx SpecContext,
		) {
			token := login(ctx)
			text := "directories.0.name: a folder with this name already exists in "
			Expect(makeDirectory(token, &stand.Key)).To(SatisfyAll(
				MatchError(HavePrefix(text+"this project")),
				Not(MatchError(ContainSubstring(stand.Name))),
			))
			Expect(makeDirectory(token, nil)).To(SatisfyAll(
				MatchError(HavePrefix(text+"a project")),
				Not(MatchError(ContainSubstring(stand.Name))),
			))
		})
	})
})
