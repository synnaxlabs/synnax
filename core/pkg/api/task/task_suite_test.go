// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package task_test

import (
	"testing"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/freighter"
	apiauth "github.com/synnaxlabs/synnax/pkg/api/auth"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	apiimex "github.com/synnaxlabs/synnax/pkg/api/imex"
	apiproject "github.com/synnaxlabs/synnax/pkg/api/project"
	apitask "github.com/synnaxlabs/synnax/pkg/api/task"
	apitestutil "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	rbactestutil "github.com/synnaxlabs/synnax/pkg/service/access/rbac/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/encoding/msgpack"
	. "github.com/synnaxlabs/x/testutil"
)

func TestAPITask(t *testing.T) {
	RegisterFailHandler(Fail)
	msgpack.RegisterUUID()
	RunSpecs(t, "API Task Suite", SuiteConfig())
}

var _ = ShouldNotLeakGoroutinesPerSpec()

var (
	node   testutil.Node
	svc    *service.Layer
	binder *bind.Service
	// create, dispatch, provision, changeSource, tare, retrieve, importFile, and
	// importBundle run
	// their routes as the API layer binds them.
	create       freighter.UnaryHandler[apitask.CreateRequest, apitask.CreateResponse]
	dispatch     freighter.UnaryHandler[apitask.DispatchRequest, apitask.DispatchResponse]
	provision    freighter.UnaryHandler[apitask.ProvisionRequest, apitask.ProvisionResponse]
	tare         freighter.UnaryHandler[apitask.TareRequest, struct{}]
	changeSource freighter.UnaryHandler[
		apitask.ChangeSourceRequest,
		apitask.ChangeSourceResponse,
	]
	retrieve freighter.UnaryHandler[
		apitask.RetrieveRequest,
		apitask.RetrieveResponse,
	]
	importFile   freighter.UnaryHandler[apiimex.ImportRequest, apiimex.ImportResponse]
	importBundle freighter.UnaryHandler[
		apiproject.ImportRequest,
		apiproject.ImportResponse,
	]
)

var _ = BeforeSuite(func(ctx SpecContext) {
	ShouldNotLeakGoroutines()
	node = testutil.NewNode(ctx)
	svc = MustOpenContext(layer.Open(ctx, node))
	grant = apitestutil.NewGrant(node.DB, svc)
	apiSvc := MustSucceed(apitask.NewService(apitask.ServiceConfig{
		DB:        node.DB,
		Task:      svc.Task,
		Status:    svc.Status,
		RBAC:      svc.RBAC,
		Stopper:   svc.TaskStopper,
		Provision: svc.TaskProvision,
		Move:      svc.TaskMove,
	}))
	binder = MustSucceed(bind.NewService(bind.ServiceConfig{
		IdempotencySecret: []byte("secret"),
		Holders:           svc.TaskHolders,
		DB:                node.DB,
		RBAC:              svc.RBAC,
		Held:              apiauth.HeldTables(),
	}))
	create = apitestutil.BindCreate(binder, apiSvc.Create, apiSvc.Replay())
	dispatch = bind.Write(binder, apiSvc.Dispatch)
	provision = bind.Write(binder, apiSvc.Provision)
	changeSource = bind.WriteRetrievable(binder, apiSvc.ChangeSource)
	tare = bind.Write(binder, apiSvc.Tare)
	retrieve = bind.Read(binder, apiSvc.Retrieve)
	imexSvc := MustSucceed(apiimex.NewService(apiimex.ServiceConfig{
		ImEx:     svc.ImEx,
		Channel:  svc.Channel,
		Resource: svc.Resource,
		Status:   svc.Status,
	}))
	importFile = bind.WriteRights(binder, imexSvc.Import)
	projectSvc := MustSucceed(apiproject.NewService(apiproject.ServiceConfig{
		Project: svc.Project,
		Bundle:  svc.Bundle,
		DB:      node.DB,
		RBAC:    svc.RBAC,
	}))
	importBundle = bind.WritePrepared(
		binder,
		projectSvc.PrepareImport,
		projectSvc.Import,
	)
})

// createUser creates a user that can do nothing.
func createUser(ctx SpecContext) user.User {
	GinkgoHelper()
	return MustSucceed(
		rbactestutil.CreateUser(ctx, node.DB, svc.RBAC, svc.User, user.User{
			Name: "user-" + uuid.New().String(),
		}),
	)
}

// grant grants the action on the objects to the subject.
var grant apitestutil.GrantFunc

var testSubject = control.Subject{Name: "test_writer"}
