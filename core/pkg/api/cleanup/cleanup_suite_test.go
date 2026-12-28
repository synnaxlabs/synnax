// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package cleanup_test

import (
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	apicleanup "github.com/synnaxlabs/synnax/pkg/api/cleanup"
	apitestutil "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/x/encoding/msgpack"
	. "github.com/synnaxlabs/x/testutil"
)

func TestAPICleanup(t *testing.T) {
	RegisterFailHandler(Fail)
	msgpack.RegisterUUID()
	RunSpecs(t, "API Cleanup Suite", SuiteConfig())
}

var _ = ShouldNotLeakGoroutinesPerSpec()

var (
	db    *gorp.DB
	svc   *service.Layer
	grant apitestutil.GrantFunc
	// apiSvc serves the routes that the API layer binds with no wrapper.
	apiSvc *apicleanup.Service
	// The rest run their routes as the API layer binds them.
	create   freighter.UnaryHandler[apicleanup.CreateRequest, apicleanup.CreateResponse]
	del      freighter.UnaryHandler[apicleanup.DeleteRequest, struct{}]
	dispatch freighter.UnaryHandler[
		apicleanup.DispatchRequest,
		struct{},
	]
	retrieve freighter.UnaryHandler[
		apicleanup.RetrieveRequest,
		apicleanup.RetrieveResponse,
	]
	applied freighter.UnaryHandler[
		apicleanup.AppliedRequest,
		apicleanup.AppliedResponse,
	]
)

var _ = BeforeSuite(func(ctx SpecContext) {
	ShouldNotLeakGoroutines()
	node := testutil.NewNode(ctx)
	db = node.DB
	svc = MustOpenContext(layer.Open(ctx, node))
	grant = apitestutil.NewGrant(db, svc)
	apiSvc = MustSucceed(apicleanup.NewService(apicleanup.ServiceConfig{
		Cleanup: svc.Cleanup,
		Runtime: svc.CleanupRuntime,
		DB:      db,
		RBAC:    svc.RBAC,
	}))
	binder := apitestutil.NewBinder(node.DB, svc)
	create = apitestutil.BindCreate(binder, apiSvc.Create, apiSvc.Replay())
	del = bind.Write(binder, apiSvc.Delete)
	dispatch = bind.Write(binder, apiSvc.Dispatch)
	retrieve = bind.Read(binder, apiSvc.Retrieve)
	applied = bind.Read(binder, apiSvc.Applied)
})
