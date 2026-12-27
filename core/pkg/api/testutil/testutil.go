// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package testutil provides helpers for api layer test suites.
package testutil

import (
	"context"
	"uuid"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	rbactestutil "github.com/synnaxlabs/synnax/pkg/service/access/rbac/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/testutil"
)

// AuthedCtx returns a freighter.Context derived from ctx that acts for the given user
// in a full session, so auth.GetSubject succeeds inside an api service.
func AuthedCtx(ctx context.Context, u user.User) freighter.Context {
	return SubjectCtx(ctx, u.ResourceID())
}

// SubjectCtx returns a freighter.Context derived from ctx that acts for subject in a
// full session, so auth.GetSubject succeeds inside an api service.
func SubjectCtx(ctx context.Context, subject resource.ID) freighter.Context {
	return SessionCtx(ctx, auth.Session{Subject: subject})
}

// SessionCtx returns a freighter.Context derived from ctx that acts in session, so
// auth.GetSubject and auth.GetSession succeed inside an api service.
func SessionCtx(ctx context.Context, session auth.Session) freighter.Context {
	fctx := freighter.Context{Context: ctx, Params: freighter.Params{}}
	fctx.Set("Session", session)
	return fctx
}

// CreateUser creates a user that can do nothing.
func CreateUser(ctx context.Context, db *gorp.DB, svc *service.Layer) user.User {
	ginkgo.GinkgoHelper()
	return testutil.MustSucceed(rbactestutil.CreateUser(
		ctx, db, svc.RBAC, svc.User, user.User{Name: "user-" + uuid.New().String()},
	))
}

// Grant grants the actions on the objects to u.
func Grant(
	ctx context.Context,
	db *gorp.DB,
	svc *service.Layer,
	u user.User,
	actions []access.Action,
	objects ...resource.ID,
) {
	ginkgo.GinkgoHelper()
	testutil.MustSucceed(
		rbactestutil.Grant(ctx, db, svc.RBAC, svc.User, u.Key, actions, objects...),
	)
}

// GrantRetrieve grants u the retrieve of the objects.
func GrantRetrieve(
	ctx context.Context,
	db *gorp.DB,
	svc *service.Layer,
	u user.User,
	objects ...resource.ID,
) {
	ginkgo.GinkgoHelper()
	Grant(ctx, db, svc, u, []access.Action{access.ActionRetrieve}, objects...)
}

// GrantWrites grants u the writes of each object of the type typ and of each status,
// and the update of each of parents, such as the rack that the object sits on.
func GrantWrites(
	ctx context.Context,
	db *gorp.DB,
	svc *service.Layer,
	u user.User,
	typ resource.ID,
	parents ...resource.ID,
) {
	ginkgo.GinkgoHelper()
	Grant(ctx, db, svc, u, Writes(), typ, resource.ID{Type: resource.TypeStatus})
	Grant(ctx, db, svc, u, []access.Action{access.ActionUpdate}, parents...)
}

// Writes returns the actions that create, update, and delete a resource.
func Writes() []access.Action {
	return []access.Action{
		access.ActionCreate,
		access.ActionUpdate,
		access.ActionDelete,
	}
}

// Denied matches an error that denies u the action on object.
func Denied(u user.User, action access.Action, object resource.ID) types.GomegaMatcher {
	return gomega.SatisfyAll(
		gomega.MatchError(access.ErrDenied),
		gomega.MatchError(gomega.ContainSubstring(
			"%s cannot %s %s",
			u.ResourceID(),
			action,
			object,
		)),
	)
}

// GrantFunc grants the action on the objects to subject, the resource of a user.
type GrantFunc func(
	ctx context.Context,
	action access.Action,
	subject resource.ID,
	objects ...resource.ID,
)

// NewGrant returns a GrantFunc that grants through the RBAC and user services of svc.
func NewGrant(db *gorp.DB, svc *service.Layer) GrantFunc {
	return func(
		ctx context.Context,
		action access.Action,
		subject resource.ID,
		objects ...resource.ID,
	) {
		ginkgo.GinkgoHelper()
		key := testutil.MustSucceed(user.KeyFromResourceID(subject))
		actions := []access.Action{action}
		testutil.MustSucceed(
			rbactestutil.Grant(ctx, db, svc.RBAC, svc.User, key, actions, objects...),
		)
	}
}

// CreateProjectGroup creates a project with a name of its own, and a group of the same
// name in it.
func CreateProjectGroup(
	ctx context.Context,
	db *gorp.DB,
	svc *service.Layer,
) (project.Project, group.Group) {
	ginkgo.GinkgoHelper()
	p := project.Project{Name: uuid.New().String()}
	gomega.Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return svc.Project.NewWriter(tx).Create(ctx, &p)
	})).To(gomega.Succeed())
	g := group.Group{Name: p.Name, Parent: new(p.ResourceID())}
	gomega.Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return svc.Group.NewWriter(tx).Create(ctx, &g)
	})).To(gomega.Succeed())
	return p, g
}
