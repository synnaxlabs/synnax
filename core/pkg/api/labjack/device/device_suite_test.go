// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package device_test

import (
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	apidevice "github.com/synnaxlabs/synnax/pkg/api/labjack/device"
	apitestutil "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/x/encoding/msgpack"
	. "github.com/synnaxlabs/x/testutil"
)

func TestAPILabJackDevice(t *testing.T) {
	RegisterFailHandler(Fail)
	msgpack.RegisterUUID()
	RunSpecs(t, "API LabJack Device Suite", SuiteConfig())
}

var _ = ShouldNotLeakGoroutinesPerSpec()

var (
	db     *gorp.DB
	svc    *service.Layer
	apiSvc *apidevice.Service
	// These handlers run their routes as the API layer binds them.
	create   freighter.UnaryHandler[apidevice.CreateRequest, apidevice.CreateResponse]
	update   freighter.UnaryHandler[apidevice.DispatchRequest, apidevice.DispatchResponse]
	del      freighter.UnaryHandler[apidevice.DeleteRequest, struct{}]
	replace  freighter.UnaryHandler[apidevice.ReplaceRequest, apidevice.ReplaceResponse]
	retrieve freighter.UnaryHandler[
		apidevice.RetrieveRequest,
		apidevice.RetrieveResponse,
	]
)

var _ = BeforeSuite(func(ctx SpecContext) {
	ShouldNotLeakGoroutines()
	node := testutil.NewNode(ctx)
	db = node.DB
	svc = layer.Start(ctx, node)
	apiSvc = MustSucceed(apidevice.NewService(apidevice.ServiceConfig{
		Device: svc.LabJack.Devices,
		Status: svc.Status,
		Move:   svc.TaskMove,
	}))
	binder := apitestutil.NewBinder(node.DB, svc)
	create = apitestutil.BindCreate(binder, apiSvc.Create, apiSvc.Replay())
	update = bind.Write(binder, apiSvc.Dispatch)
	del = bind.Write(binder, apiSvc.Delete)
	replace = bind.WriteRetrievable(binder, apiSvc.Replace)
	retrieve = bind.Read(binder, apiSvc.Retrieve)
})
