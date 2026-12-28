// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package testutil_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/auth"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	apilabel "github.com/synnaxlabs/synnax/pkg/api/label"
	. "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	rbactestutil "github.com/synnaxlabs/synnax/pkg/service/access/rbac/testutil"
	svcauth "github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/synnax/pkg/service/color"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("AuthedCtx", func() {
	It("Should install the user as the request subject", func(ctx SpecContext) {
		u := user.User{Key: uuid.New(), Name: "author"}
		Expect(auth.GetSubject(AuthedCtx(ctx, u))).
			To(Equal(rbactestutil.Subject(u.ResourceID())))
	})
})

var _ = Describe("SubjectCtx", func() {
	It("Should install the subject as the request subject", func(ctx SpecContext) {
		subject := rack.NewKey(1, 2).ResourceID()
		Expect(auth.GetSubject(SubjectCtx(ctx, subject))).
			To(Equal(rbactestutil.Subject(subject)))
	})
})

var _ = Describe("SessionCtx", func() {
	It("Should act in the session", func(ctx SpecContext) {
		session := svcauth.Session{
			Key:     uuid.New(),
			Subject: rack.NewKey(1, 2).ResourceID(),
			Scope:   &svcauth.Scope{Name: "through Core B"},
		}
		sessionCtx := SessionCtx(ctx, session)
		Expect(auth.GetSession(sessionCtx)).To(Equal(session))
		Expect(auth.GetSubject(sessionCtx)).To(Equal(access.SubjectOf(session)))
	})
})

var _ = Describe("StreamDispatchKeys", func() {
	It(
		"Should return the dispatch key of the batch for the given entry",
		func(ctx SpecContext) {
			node := testutil.NewNode(ctx)
			svc := layer.Start(ctx, node)
			next := StreamDispatchKeys(ctx, node.DB, svc, "sy_label_action_set")
			other := label.Label{
				Name:  "Other",
				Color: color.Ref{Variant: color.FixedRef{}},
			}
			streamed := label.Label{
				Name:  "Streamed",
				Color: color.Ref{Variant: color.FixedRef{}},
			}
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Label.NewWriter(tx).Create(ctx, &other)
			})).To(Succeed())
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Label.NewWriter(tx).
					WithDispatchKey("dk-stream").
					Create(ctx, &streamed)
			})).To(Succeed())
			Expect(next(streamed.Key)).To(Equal("dk-stream"))
		},
	)
})

var _ = Describe("CreateUser and Grant", func() {
	It("Should create a stored user that has no access", func(ctx SpecContext) {
		node := testutil.NewNode(ctx)
		svc := layer.Start(ctx, node)
		u := CreateUser(ctx, node.DB, svc)
		Expect(u.Name).To(HavePrefix("user-"))
		Expect(
			svc.User.NewRetrieve().Where(user.MatchKeys(u.Key)).Exists(ctx, node.DB),
		).
			To(BeTrue())
		Expect(svc.RBAC.NewEnforcer(node.DB).Enforce(ctx, access.Request{
			Subject: rbactestutil.Subject(u.ResourceID()),
			Action:  access.ActionRetrieve,
			Objects: []resource.ID{rack.NewKey(1, 2).ResourceID()},
		})).To(MatchError(access.ErrDenied))
	})

	It("Should let the user take the granted actions", func(ctx SpecContext) {
		node := testutil.NewNode(ctx)
		svc := layer.Start(ctx, node)
		u := CreateUser(ctx, node.DB, svc)
		obj := rack.NewKey(1, 2).ResourceID()
		Grant(ctx, node.DB, svc, u, []access.Action{access.ActionRetrieve}, obj)
		req := access.Request{
			Subject: rbactestutil.Subject(u.ResourceID()),
			Action:  access.ActionRetrieve,
			Objects: []resource.ID{obj},
		}
		Expect(svc.RBAC.NewEnforcer(node.DB).Enforce(ctx, req)).To(Succeed())
		req.Action = access.ActionDelete
		Expect(svc.RBAC.NewEnforcer(node.DB).Enforce(ctx, req)).
			To(MatchError(access.ErrDenied))
	})
})

var _ = Describe("GrantRetrieve", func() {
	It("Should grant only the retrieve of the objects", func(ctx SpecContext) {
		node := testutil.NewNode(ctx)
		svc := layer.Start(ctx, node)
		u := CreateUser(ctx, node.DB, svc)
		obj := rack.NewKey(1, 2).ResourceID()
		GrantRetrieve(ctx, node.DB, svc, u, obj)
		enforcer := svc.RBAC.NewEnforcer(node.DB)
		req := access.Request{
			Subject: rbactestutil.Subject(u.ResourceID()),
			Action:  access.ActionRetrieve,
			Objects: []resource.ID{obj},
		}
		Expect(enforcer.Enforce(ctx, req)).To(Succeed())
		for _, action := range Writes() {
			req.Action = action
			Expect(enforcer.Enforce(ctx, req)).To(MatchError(access.ErrDenied))
		}
	})
})

var _ = Describe("GrantWrites", func() {
	It("Should grant the writes of the type and of a status, and the update of each "+
		"parent", func(ctx SpecContext) {
		node := testutil.NewNode(ctx)
		svc := layer.Start(ctx, node)
		u := CreateUser(ctx, node.DB, svc)
		typ := resource.ID{Type: resource.TypeLabel}
		parents := []resource.ID{
			rack.NewKey(1, 2).ResourceID(),
			rack.NewKey(1, 3).ResourceID(),
		}
		GrantWrites(ctx, node.DB, svc, u, typ, parents...)
		enforcer := svc.RBAC.NewEnforcer(node.DB)
		enforce := func(action access.Action, obj resource.ID) error {
			return enforcer.Enforce(ctx, access.Request{
				Subject: rbactestutil.Subject(u.ResourceID()),
				Action:  action,
				Objects: []resource.ID{obj},
			})
		}
		for _, action := range Writes() {
			Expect(enforce(action, typ)).To(Succeed())
			Expect(enforce(action, resource.ID{Type: resource.TypeStatus})).
				To(Succeed())
		}
		Expect(enforce(access.ActionRetrieve, typ)).To(MatchError(access.ErrDenied))
		for _, parent := range parents {
			Expect(enforce(access.ActionUpdate, parent)).To(Succeed())
			Expect(enforce(access.ActionDelete, parent)).
				To(MatchError(access.ErrDenied))
		}
	})
})

var _ = Describe("NewGrant", func() {
	It("Should grant only the action to the user behind the subject", func(
		ctx SpecContext,
	) {
		node := testutil.NewNode(ctx)
		svc := layer.Start(ctx, node)
		u := CreateUser(ctx, node.DB, svc)
		obj := rack.NewKey(1, 2).ResourceID()
		NewGrant(node.DB, svc)(ctx, access.ActionRetrieve, u.ResourceID(), obj)
		req := access.Request{
			Subject: rbactestutil.Subject(u.ResourceID()),
			Action:  access.ActionRetrieve,
			Objects: []resource.ID{obj},
		}
		Expect(svc.RBAC.NewEnforcer(node.DB).Enforce(ctx, req)).To(Succeed())
		req.Action = access.ActionDelete
		Expect(svc.RBAC.NewEnforcer(node.DB).Enforce(ctx, req)).
			To(MatchError(access.ErrDenied))
	})
})

var _ = Describe("NewBinder", func() {
	It("Should let only a granted user run a bound route", func(ctx SpecContext) {
		node := testutil.NewNode(ctx)
		svc := layer.Start(ctx, node)
		apiSvc := MustSucceed(apilabel.NewService(apilabel.ServiceConfig{
			Label: svc.Label,
		}))
		create := bind.Write(NewBinder(node.DB, svc), apiSvc.Create)
		l := label.Label{
			Key:   uuid.New(),
			Name:  "Bound",
			Color: color.Ref{Variant: color.FixedRef{}},
		}
		req := apilabel.CreateRequest{Labels: []label.Label{l}}
		u := CreateUser(ctx, node.DB, svc)
		Expect(create(AuthedCtx(ctx, u), req)).Error().
			To(Denied(u, access.ActionCreate, l.ResourceID()))
		Grant(
			ctx,
			node.DB,
			svc,
			u,
			[]access.Action{access.ActionCreate},
			resource.ID{Type: resource.TypeLabel},
		)
		MustSucceed(create(AuthedCtx(ctx, u), req))
		Expect(
			svc.Label.NewRetrieve().Where(label.MatchKeys(l.Key)).Exists(ctx, node.DB),
		).To(BeTrue())
	})
})

var _ = Describe("Denied", func() {
	u := user.User{Key: uuid.New(), Name: "denied"}
	object := rack.NewKey(1, 2).ResourceID()
	It("Should match the error that denies the user the action", func() {
		Expect(
			access.Denied(
				rbactestutil.Subject(u.ResourceID()),
				access.ActionUpdate,
				object,
			),
		).
			To(Denied(u, access.ActionUpdate, object))
	})
	DescribeTable(
		"Should not match another error",
		func(err error) {
			Expect(err).ToNot(Denied(u, access.ActionUpdate, object))
		},
		Entry("a denial of another action", access.Denied(
			rbactestutil.Subject(u.ResourceID()),
			access.ActionDelete,
			object,
		)),
		Entry("a denial of another object", access.Denied(
			rbactestutil.Subject(u.ResourceID()),
			access.ActionUpdate,
			rack.NewKey(1, 3).ResourceID(),
		)),
		Entry("an error that is not a denial", errors.New(
			u.ResourceID().String()+" cannot update "+object.String(),
		)),
	)
})

var _ = Describe("Writes", func() {
	It("Should return the create, update, and delete actions", func() {
		Expect(Writes()).To(ConsistOf(
			access.ActionCreate,
			access.ActionUpdate,
			access.ActionDelete,
		))
	})
})

var _ = Describe("CreateProjectGroup", func() {
	It("Should store the project and a group in it of the same name", func(
		ctx SpecContext,
	) {
		node := testutil.NewNode(ctx)
		svc := layer.Start(ctx, node)
		p, g := CreateProjectGroup(ctx, node.DB, svc)
		var storedP project.Project
		Expect(svc.Project.NewRetrieve().
			Where(project.MatchKeys(p.Key)).
			Entry(&storedP).
			Exec(ctx, node.DB)).To(Succeed())
		Expect(storedP.Name).To(Equal(p.Name))
		var storedG group.Group
		Expect(svc.Group.NewRetrieve().
			Where(group.MatchKeys(g.Key)).
			Entry(&storedG).
			Exec(ctx, node.DB)).To(Succeed())
		Expect(storedG.Name).To(Equal(p.Name))
		Expect(storedG.Parent).To(HaveValue(Equal(p.ResourceID())))
	})
})
