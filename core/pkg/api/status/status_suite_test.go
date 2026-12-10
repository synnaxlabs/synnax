// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package status_test

import (
	"testing"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/gorp"
	apiauth "github.com/synnaxlabs/synnax/pkg/api/auth"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	apistatus "github.com/synnaxlabs/synnax/pkg/api/status"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac"
	rbactestutil "github.com/synnaxlabs/synnax/pkg/service/access/rbac/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	taskconfig "github.com/synnaxlabs/synnax/pkg/service/task/config"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/encoding/msgpack"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

func TestAPIStatus(t *testing.T) {
	RegisterFailHandler(Fail)
	msgpack.RegisterUUID()
	RunSpecs(t, "API Status Suite", SuiteConfig())
}

var _ = ShouldNotLeakGoroutinesPerSpec()

var (
	db        *gorp.DB
	rbacSvc   *rbac.Service
	statusSvc *status.Service
	labelSvc  *label.Service
	apiSvc    *apistatus.Service
	author    user.User
	userSvc   *user.Service
	rackSvc   *rack.Service
	devices   *gorp.Table[device.Key, device.Device]
	tasks     *gorp.Table[task.Key, task.Task]
	// The handlers below run their routes as the API layer binds them.
	setStatuses freighter.UnaryHandler[apistatus.SetRequest, apistatus.SetResponse]
	del         freighter.UnaryHandler[apistatus.DeleteRequest, struct{}]
	dispatch    freighter.UnaryHandler[
		apistatus.DispatchRequest,
		apistatus.DispatchResponse,
	]
	setByKeyOrName freighter.UnaryHandler[
		apistatus.SetByKeyOrNameRequest,
		apistatus.SetByKeyOrNameResponse,
	]
	retrieve freighter.UnaryHandler[
		apistatus.RetrieveRequest,
		apistatus.RetrieveResponse,
	]
)

var _ = BeforeSuite(func(ctx SpecContext) {
	ShouldNotLeakGoroutines()
	db = DeferClose(gorp.Wrap(memkv.New()))
	StartRun(db.Run)
	userSvc = MustOpen(user.OpenService(ctx, user.ServiceConfig{
		DB: db,
	}))
	labelSvc = MustOpen(label.OpenService(ctx, label.ServiceConfig{
		DB: db,
	}))
	// A status owner must exist, so the owner tables must be open.
	devices = MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[device.Key, device.Device]{
		DB: db, Name: string(resource.TypeDevice),
	}))
	tasks = MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[task.Key, task.Task]{
		DB: db, Name: string(resource.TypeTask),
	}))
	statusSvc = MustOpen(status.OpenService(ctx, status.ServiceConfig{
		DB: db,
	}))
	svcs := MustOpen(rbactestutil.Open(ctx, rbactestutil.Config{
		DB:     db,
		User:   userSvc,
		Status: statusSvc,
	}))
	rbacSvc, rackSvc = svcs.RBAC, svcs.Rack
	apiSvc = MustSucceed(apistatus.NewService(apistatus.ServiceConfig{
		Status: statusSvc,
	}))
	binder := MustSucceed(bind.NewService(bind.ServiceConfig{
		IdempotencySecret: []byte("secret"),
		Holders:           taskconfig.NewHolders(),
		DB:                db,
		RBAC:              rbacSvc,
		Held:              apiauth.HeldTables(),
	}))
	setStatuses = bind.Write(binder, apiSvc.Set)
	del = bind.Write(binder, apiSvc.Delete)
	dispatch = bind.Write(binder, apiSvc.Dispatch)
	setByKeyOrName = bind.Write(binder, apiSvc.SetByKeyOrName)
	retrieve = bind.Read(binder, apiSvc.Retrieve)
	author = MustSucceed(
		rbactestutil.CreateUser(ctx, db, rbacSvc, userSvc, user.User{Name: "test"}),
	)
})

// freshUser creates a user that can do nothing. Use this for "unauthorized"
// specs so accumulated grants on the shared author don't leak in.
func freshUser(ctx SpecContext) user.User {
	GinkgoHelper()
	return MustSucceed(
		rbactestutil.CreateUser(
			ctx,
			db,
			rbacSvc,
			userSvc,
			user.User{Name: "anon-" + uuid.New().String()},
		),
	)
}

// grantOn grants the actions on the objects to the subject.
func grantOn(
	ctx SpecContext,
	subject resource.ID,
	actions []access.Action,
	objects ...resource.ID,
) {
	GinkgoHelper()
	key := MustSucceed(user.KeyFromResourceID(subject))
	MustSucceed(rbactestutil.Grant(ctx, db, rbacSvc, userSvc, key, actions, objects...))
}
