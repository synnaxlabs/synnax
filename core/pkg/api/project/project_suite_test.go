// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package project_test

import (
	"testing"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/gorp"
	apiauth "github.com/synnaxlabs/synnax/pkg/api/auth"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	apiproject "github.com/synnaxlabs/synnax/pkg/api/project"
	apitestutil "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac"
	rbactestutil "github.com/synnaxlabs/synnax/pkg/service/access/rbac/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/log"
	"github.com/synnaxlabs/synnax/pkg/service/panel"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/ranger"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	taskconfig "github.com/synnaxlabs/synnax/pkg/service/task/config"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/defaults"
	"github.com/synnaxlabs/x/encoding/msgpack"
	. "github.com/synnaxlabs/x/testutil"
)

func TestAPIProject(t *testing.T) {
	RegisterFailHandler(Fail)
	msgpack.RegisterUUID()
	RunSpecs(t, "API Project Suite", SuiteConfig())
}

var _ = ShouldNotLeakGoroutinesPerSpec()

var (
	db             *gorp.DB
	rbacSvc        *rbac.Service
	groupSvc       *group.Service
	projectSvc     *project.Service
	logSvc         *log.Service
	channelSvc     *channel.Service
	calculationSvc *calculation.Service
	panelSvc       *panel.Service
	rangerSvc      *ranger.Service
	userSvc        *user.Service
	apiSvc         *apiproject.Service
	// create, dispatch, importBundle, retrieve, and export run their routes as
	// the API layer binds them.
	create freighter.UnaryHandler[
		apiproject.CreateRequest,
		apiproject.CreateResponse,
	]
	dispatch     freighter.UnaryHandler[apiproject.DispatchRequest, apiproject.DispatchResponse]
	importBundle freighter.UnaryHandler[
		apiproject.ImportRequest,
		apiproject.ImportResponse,
	]
	retrieve freighter.UnaryHandler[
		apiproject.RetrieveRequest,
		apiproject.RetrieveResponse,
	]
	export freighter.UnaryHandler[apiproject.ExportRequest, apiproject.ExportResponse]
	author user.User
)

var _ = BeforeSuite(func(ctx SpecContext) {
	ShouldNotLeakGoroutines()
	node := testutil.NewNode(ctx)
	db = node.DB
	l := MustOpenContext(layer.Open(ctx, node))
	groupSvc, userSvc, rbacSvc = l.Group, l.User, l.RBAC
	panelSvc, logSvc, projectSvc = l.Panel, l.Log, l.Project
	channelSvc, calculationSvc = l.Channel, l.Calculation
	rangerSvc = l.Ranger
	apiSvc = MustSucceed(apiproject.NewService(apiproject.ServiceConfig{
		Project: projectSvc,
		Bundle:  l.Bundle,
		DB:      db,
		RBAC:    rbacSvc,
	}))
	binder := MustSucceed(bind.NewService(bind.ServiceConfig{
		IdempotencySecret: []byte("secret"),
		Holders:           taskconfig.NewHolders(),
		DB:                db,
		RBAC:              rbacSvc,
		Held:              apiauth.HeldTables(),
	}))
	create = apitestutil.BindCreate(binder, apiSvc.Create, apiSvc.Replay())
	dispatch = bind.Write(binder, apiSvc.Dispatch)
	importBundle = bind.WritePrepared(binder, apiSvc.PrepareImport, apiSvc.Import)
	retrieve = bind.Read(binder, apiSvc.Retrieve)
	export = bind.Read(binder, apiSvc.Export)
	author = MustSucceed(rbactestutil.CreateUser(ctx, db, rbacSvc, userSvc, user.User{
		Name: "test",
	}))
})

func createUser(ctx SpecContext) user.User {
	GinkgoHelper()
	return MustSucceed(rbactestutil.CreateUser(ctx, db, rbacSvc, userSvc, user.User{
		Name: "import-" + uuid.New().String(),
	}))
}

func createProject(ctx SpecContext, name string) project.Project {
	GinkgoHelper()
	p := project.Project{Name: name}
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return projectSvc.NewWriter(tx).Create(ctx, &p)
	})).To(Succeed())
	return p
}

func createLog(ctx SpecContext, proj project.Key, name string) log.Log {
	GinkgoHelper()
	l := defaults.Fill(log.Log{Project: &proj, Name: name})
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return logSvc.NewWriter(tx).Create(ctx, &l)
	})).To(Succeed())
	return l
}

// grantOn grants the action on the objects to the subject.
func grantOn(
	ctx SpecContext,
	subject resource.ID,
	action access.Action,
	objects ...resource.ID,
) {
	GinkgoHelper()
	key := MustSucceed(user.KeyFromResourceID(subject))
	actions := []access.Action{action}
	MustSucceed(rbactestutil.Grant(ctx, db, rbacSvc, userSvc, key, actions, objects...))
}

func grantRetrieveOn(ctx SpecContext, subject resource.ID, objects ...resource.ID) {
	GinkgoHelper()
	grantOn(ctx, subject, access.ActionRetrieve, objects...)
}
