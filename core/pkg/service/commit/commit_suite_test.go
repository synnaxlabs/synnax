// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package commit_test

import (
	"testing"
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/role"
	"github.com/synnaxlabs/synnax/pkg/service/commit"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
)

func TestCommit(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Service Commit Suite", SuiteConfig())
}

var _ = ShouldNotLeakGoroutinesPerSpec()

const (
	hashA = "3b4fcf4924f0c1d2e3f405162738495a6b7c8d9e"
	hashB = "22a413e3577f0c1d2e3f405162738495a6b7c8d9"
)

var (
	db         *gorp.DB
	clock      *timetestutil.Clock
	svc        *commit.Service
	projectSvc *project.Service
	userSvc    *user.Service
	viewer     role.Key
)

var _ = BeforeSuite(func(ctx SpecContext) {
	ShouldNotLeakGoroutines()
	db = DeferClose(gorp.Wrap(memkv.New()))
	StartRun(db.Run)
	projectSvc = MustOpen(project.OpenService(ctx, project.ServiceConfig{DB: db}))
	userSvc = MustOpen(user.OpenService(ctx, user.ServiceConfig{DB: db}))
	roleSvc := MustOpen(role.OpenService(ctx, role.ServiceConfig{DB: db}))
	r := role.Role{Name: "viewer"}
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return roleSvc.NewWriter(tx, false).Create(ctx, &r)
	})).To(Succeed())
	viewer = r.Key
	clock = timetestutil.NewClock(time.Unix(1_700_000_000, 0))
	svc = MustOpen(commit.OpenService(ctx, commit.ServiceConfig{
		DB:    db,
		Clock: clock,
	}))
})

func createProject(ctx SpecContext) *project.Key {
	GinkgoHelper()
	p := project.Project{Name: uuid.New().String()}
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return projectSvc.NewWriter(tx).Create(ctx, &p)
	})).To(Succeed())
	return &p.Key
}

func createUser(ctx SpecContext) *user.Key {
	GinkgoHelper()
	var u user.User
	Expect(db.WithTx(ctx, func(tx gorp.Tx) (err error) {
		u, err = userSvc.NewWriter(tx).Create(
			ctx,
			user.User{Name: uuid.New().String(), Role: viewer},
		)
		return err
	})).To(Succeed())
	return &u.Key
}

func set(ctx SpecContext, c commit.Commit) commit.Commit {
	GinkgoHelper()
	Expect(trySet(ctx, &c)).To(Succeed())
	return c
}

func trySet(ctx SpecContext, c *commit.Commit) error {
	return db.WithTx(ctx, func(tx gorp.Tx) error {
		return svc.NewWriter(tx).Set(ctx, c)
	})
}

func retrieve(ctx SpecContext, unit *project.Key) commit.Commit {
	GinkgoHelper()
	var c commit.Commit
	Expect(svc.NewRetrieve().
		Where(commit.MatchUnit(unit)).
		Entry(&c).
		Exec(ctx, db)).To(Succeed())
	return c
}
