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
	Expect(roleSvc.NewWriter(db, false).Create(ctx, &r)).To(Succeed())
	viewer = r.Key
	clock = timetestutil.NewClock(time.Unix(1_700_000_000, 0))
	svc = MustOpen(commit.OpenService(ctx, commit.ServiceConfig{
		DB:    db,
		Clock: clock,
	}))
})

func createProject(ctx SpecContext, name string) *project.Key {
	GinkgoHelper()
	p := project.Project{Name: name}
	Expect(projectSvc.NewWriter(db).Create(ctx, &p)).To(Succeed())
	return &p.Key
}

func createUser(ctx SpecContext) *user.Key {
	GinkgoHelper()
	u := MustSucceed(userSvc.NewWriter(db).Create(
		ctx,
		user.User{Name: uuid.New().String(), Role: viewer},
	))
	return &u.Key
}

func set(ctx SpecContext, c commit.Commit) commit.Commit {
	GinkgoHelper()
	Expect(svc.NewWriter(db).Set(ctx, &c)).To(Succeed())
	return c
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
