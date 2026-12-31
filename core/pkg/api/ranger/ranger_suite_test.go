// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package ranger_test

import (
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	apiranger "github.com/synnaxlabs/synnax/pkg/api/ranger"
	apitestutil "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/x/encoding/msgpack"
	. "github.com/synnaxlabs/x/testutil"
)

func TestAPIRanger(t *testing.T) {
	RegisterFailHandler(Fail)
	msgpack.RegisterUUID()
	RunSpecs(t, "API Ranger Suite", SuiteConfig())
}

var _ = ShouldNotLeakGoroutinesPerSpec()

var (
	db     *gorp.DB
	svc    *service.Layer
	apiSvc *apiranger.Service
	// create, del, dispatch, attach, and retrieve run their routes as the API layer
	// binds them.
	create freighter.UnaryHandler[
		apiranger.CreateRequest,
		apiranger.CreateResponse,
	]
	del      freighter.UnaryHandler[apiranger.DeleteRequest, struct{}]
	dispatch freighter.UnaryHandler[apiranger.DispatchRequest, apiranger.DispatchResponse]
	attach   freighter.UnaryHandler[
		apiranger.AttachConfigurationRequest,
		apiranger.AttachConfigurationResponse,
	]
	retrieve freighter.UnaryHandler[
		apiranger.RetrieveRequest,
		apiranger.RetrieveResponse,
	]
)

var _ = BeforeSuite(func(ctx SpecContext) {
	ShouldNotLeakGoroutines()
	node := testutil.NewNode(ctx)
	db = node.DB
	svc = MustOpenContext(layer.Open(ctx, node))
	grant = apitestutil.NewGrant(db, svc)
	apiSvc = MustSucceed(apiranger.NewService(apiranger.ServiceConfig{
		DB:            db,
		Ranger:        svc.Ranger,
		Configuration: svc.RangeConfiguration,
		RBAC:          svc.RBAC,
	}))
	binder := apitestutil.NewBinder(node.DB, svc)
	create = apitestutil.BindCreate(binder, apiSvc.Create, apiSvc.Replay())
	del = bind.Write(binder, apiSvc.Delete)
	dispatch = bind.Write(binder, apiSvc.Dispatch)
	attach = bind.WriteUncheckedPrepared(
		node.DB, apiSvc.PrepareAttachConfiguration, apiSvc.AttachConfiguration,
	)
	retrieve = bind.Read(binder, apiSvc.Retrieve)
})

var grant apitestutil.GrantFunc
