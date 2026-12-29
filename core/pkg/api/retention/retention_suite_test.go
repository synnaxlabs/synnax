// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package retention_test

import (
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	apiretention "github.com/synnaxlabs/synnax/pkg/api/retention"
	apitestutil "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/x/encoding/msgpack"
	. "github.com/synnaxlabs/x/testutil"
)

func TestAPIRetention(t *testing.T) {
	RegisterFailHandler(Fail)
	msgpack.RegisterUUID()
	RunSpecs(t, "API Retention Suite", SuiteConfig())
}

var _ = ShouldNotLeakGoroutinesPerSpec()

var (
	db    *gorp.DB
	svc   *service.Layer
	grant apitestutil.GrantFunc
	// apiSvc serves the routes that the API layer binds with no wrapper.
	apiSvc *apiretention.Service
	// The rest run their routes as the API layer binds them.
	create   freighter.UnaryHandler[apiretention.CreateRequest, apiretention.CreateResponse]
	del      freighter.UnaryHandler[apiretention.DeleteRequest, struct{}]
	dispatch freighter.UnaryHandler[
		apiretention.DispatchRequest,
		struct{},
	]
	retrieve freighter.UnaryHandler[
		apiretention.RetrieveRequest,
		apiretention.RetrieveResponse,
	]
	applied freighter.UnaryHandler[
		apiretention.AppliedRequest,
		apiretention.AppliedResponse,
	]
)

var _ = BeforeSuite(func(ctx SpecContext) {
	ShouldNotLeakGoroutines()
	node := testutil.NewNode(ctx)
	db = node.DB
	svc = MustOpenContext(layer.Open(ctx, node))
	grant = apitestutil.NewGrant(db, svc)
	apiSvc = MustSucceed(apiretention.NewService(apiretention.ServiceConfig{
		Retention: svc.Retention,
		Runtime:   svc.RetentionRuntime,
		DB:        db,
		RBAC:      svc.RBAC,
	}))
	binder := apitestutil.NewBinder(node.DB, svc)
	create = apitestutil.BindCreate(binder, apiSvc.Create, apiSvc.Replay())
	del = bind.Write(binder, apiSvc.Delete)
	dispatch = bind.Write(binder, apiSvc.Dispatch)
	retrieve = bind.Read(binder, apiSvc.Retrieve)
	applied = bind.Read(binder, apiSvc.Applied)
})
