// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package chassis_test

import (
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/gorp"
	apiauth "github.com/synnaxlabs/synnax/pkg/api/auth"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	apichassis "github.com/synnaxlabs/synnax/pkg/api/ni/chassis"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	"github.com/synnaxlabs/x/encoding/msgpack"
	. "github.com/synnaxlabs/x/testutil"
)

func TestAPINIChassis(t *testing.T) {
	RegisterFailHandler(Fail)
	msgpack.RegisterUUID()
	RunSpecs(t, "API NI Chassis Suite", SuiteConfig())
}

var _ = ShouldNotLeakGoroutinesPerSpec()

var (
	db     *gorp.DB
	svc    *service.Layer
	apiSvc *apichassis.Service
	// These handlers run their routes as the API layer binds them.
	create   freighter.UnaryHandler[apichassis.CreateRequest, apichassis.CreateResponse]
	dispatch freighter.UnaryHandler[apichassis.DispatchRequest, apichassis.DispatchResponse]
	del      freighter.UnaryHandler[apichassis.DeleteRequest, struct{}]
	retrieve freighter.UnaryHandler[
		apichassis.RetrieveRequest,
		apichassis.RetrieveResponse,
	]
)

var _ = BeforeSuite(func(ctx SpecContext) {
	ShouldNotLeakGoroutines()
	node := testutil.NewNode(ctx)
	db = node.DB
	svc = svctestutil.StartLayer(ctx, node)
	apiSvc = MustSucceed(apichassis.NewService(apichassis.ServiceConfig{
		Chassis: svc.NI.Chassis,
		Status:  svc.Status,
	}))
	binder := MustSucceed(bind.NewService(bind.ServiceConfig{
		Holders: svc.TaskHolders,
		DB:      node.DB,
		RBAC:    svc.RBAC,
		Held:    apiauth.HeldTables(),
	}))
	create = bind.Write(binder, apiSvc.Create)
	dispatch = bind.Write(binder, apiSvc.Dispatch)
	del = bind.Write(binder, apiSvc.Delete)
	retrieve = bind.Read(binder, apiSvc.Retrieve)
})
