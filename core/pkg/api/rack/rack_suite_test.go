// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package rack_test

import (
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	apirack "github.com/synnaxlabs/synnax/pkg/api/rack"
	apistatus "github.com/synnaxlabs/synnax/pkg/api/status"
	apitestutil "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/rack/update"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/x/encoding/msgpack"
	. "github.com/synnaxlabs/x/testutil"
)

func TestAPIRack(t *testing.T) {
	RegisterFailHandler(Fail)
	msgpack.RegisterUUID()
	RunSpecs(t, "API Rack Suite", SuiteConfig())
}

var _ = ShouldNotLeakGoroutinesPerSpec()

var (
	db        *gorp.DB
	svc       *service.Layer
	apiSvc    *apirack.Service
	statusAPI *apistatus.Service
	// Each handler runs its route as the API layer binds it.
	create   freighter.UnaryHandler[apirack.CreateRequest, apirack.CreateResponse]
	dispatch freighter.UnaryHandler[apirack.DispatchRequest, apirack.DispatchResponse]
	del      freighter.UnaryHandler[apirack.DeleteRequest, struct{}]
	retrieve freighter.UnaryHandler[
		apirack.RetrieveRequest,
		apirack.RetrieveResponse,
	]
	writeLog    freighter.UnaryHandler[apirack.WriteLogRequest, struct{}]
	retrieveLog freighter.UnaryHandler[
		apirack.RetrieveLogRequest,
		apirack.RetrieveLogResponse,
	]
	checkUpdate    freighter.UnaryHandler[update.Check, update.Answer]
	requestUpdate  freighter.UnaryHandler[apirack.RequestUpdateRequest, struct{}]
	retrieveUpdate freighter.UnaryHandler[
		apirack.RetrieveUpdateRequest,
		apirack.RetrieveUpdateResponse,
	]
)

var _ = BeforeSuite(func(ctx SpecContext) {
	ShouldNotLeakGoroutines()
	node := testutil.NewNode(ctx)
	db = node.DB
	svc = MustOpenContext(layer.Open(ctx, node))
	grant = apitestutil.NewGrant(db, svc)
	apiSvc = MustSucceed(apirack.NewService(apirack.ServiceConfig{
		Rack:   svc.Rack,
		Update: svc.RackUpdate,
		Task:   svc.Task,
		Status: svc.Status,
		RBAC:   svc.RBAC,
	}))
	statusAPI = MustSucceed(apistatus.NewService(apistatus.ServiceConfig{
		Status: svc.Status,
	}))
	binder := apitestutil.NewBinder(node.DB, svc)
	create = apitestutil.BindCreate(binder, apiSvc.Create, apiSvc.Replay())
	dispatch = bind.Write(binder, apiSvc.Dispatch)
	del = bind.Write(binder, apiSvc.Delete)
	retrieve = bind.Read(binder, apiSvc.Retrieve)
	writeLog = bind.Read(binder, apiSvc.WriteLog)
	retrieveLog = bind.Read(binder, apiSvc.RetrieveLog)
	checkUpdate = bind.Read(binder, apiSvc.CheckUpdate)
	requestUpdate = bind.Read(binder, apiSvc.RequestUpdate)
	retrieveUpdate = bind.Read(binder, apiSvc.RetrieveUpdate)
})

var grant apitestutil.GrantFunc
