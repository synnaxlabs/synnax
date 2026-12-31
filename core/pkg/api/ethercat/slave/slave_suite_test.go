// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package slave_test

import (
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	apiethercatslave "github.com/synnaxlabs/synnax/pkg/api/ethercat/slave"
	apitestutil "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/x/encoding/msgpack"
	. "github.com/synnaxlabs/x/testutil"
)

func TestAPIEtherCATSlave(t *testing.T) {
	RegisterFailHandler(Fail)
	msgpack.RegisterUUID()
	RunSpecs(t, "API EtherCAT Slave Suite", SuiteConfig())
}

var _ = ShouldNotLeakGoroutinesPerSpec()

var (
	db     *gorp.DB
	svc    *service.Layer
	apiSvc *apiethercatslave.Service
	binder *bind.Service
	// These handlers run their routes as the API layer binds them.
	create   freighter.UnaryHandler[apiethercatslave.CreateRequest, apiethercatslave.CreateResponse]
	dispatch freighter.UnaryHandler[apiethercatslave.DispatchRequest, apiethercatslave.DispatchResponse]
	del      freighter.UnaryHandler[apiethercatslave.DeleteRequest, struct{}]
	retrieve freighter.UnaryHandler[
		apiethercatslave.RetrieveRequest,
		apiethercatslave.RetrieveResponse,
	]
)

var _ = BeforeSuite(func(ctx SpecContext) {
	ShouldNotLeakGoroutines()
	node := testutil.NewNode(ctx)
	db = node.DB
	svc = layer.Start(ctx, node)
	apiSvc = MustSucceed(apiethercatslave.NewService(apiethercatslave.ServiceConfig{
		EtherCAT: svc.EtherCAT,
		Task:     svc.Task,
		Status:   svc.Status,
		Stopper:  svc.TaskStopper,
	}))
	binder = apitestutil.NewBinder(node.DB, svc)
	create = apitestutil.BindCreate(binder, apiSvc.Create, apiSvc.Replay())
	dispatch = bind.Write(binder, apiSvc.Dispatch)
	del = bind.Write(binder, apiSvc.Delete)
	retrieve = bind.Read(binder, apiSvc.Retrieve)
})
