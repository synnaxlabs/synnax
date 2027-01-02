// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package policy_test

import (
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	apipolicy "github.com/synnaxlabs/synnax/pkg/api/link/replication/policy"
	apitestutil "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/x/encoding/msgpack"
	. "github.com/synnaxlabs/x/testutil"
)

func TestAPIReplicationPolicy(t *testing.T) {
	RegisterFailHandler(Fail)
	msgpack.RegisterUUID()
	RunSpecs(t, "API Replication Policy Suite", SuiteConfig())
}

var _ = ShouldNotLeakGoroutinesPerSpec()

var (
	db     *gorp.DB
	svc    *service.Layer
	grant  apitestutil.GrantFunc
	create freighter.UnaryHandler[
		apipolicy.CreateRequest,
		apipolicy.CreateResponse,
	]
	del      freighter.UnaryHandler[apipolicy.DeleteRequest, struct{}]
	dispatch freighter.UnaryHandler[apipolicy.DispatchRequest, struct{}]
	retrieve freighter.UnaryHandler[
		apipolicy.RetrieveRequest,
		apipolicy.RetrieveResponse,
	]
)

var _ = BeforeSuite(func(ctx SpecContext) {
	ShouldNotLeakGoroutines()
	node := testutil.NewNode(ctx)
	db = node.DB
	svc = MustOpenContext(layer.Open(ctx, node))
	grant = apitestutil.NewGrant(db, svc)
	apiSvc := MustSucceed(apipolicy.NewService(fullConfig()))
	binder := apitestutil.NewBinder(db, svc)
	create = apitestutil.BindCreate(binder, apiSvc.Create, apiSvc.Replay())
	del = bind.Write(binder, apiSvc.Delete)
	dispatch = bind.Write(binder, apiSvc.Dispatch)
	retrieve = bind.Read(binder, apiSvc.Retrieve)
})

func fullConfig() apipolicy.ServiceConfig {
	return apipolicy.ServiceConfig{Policy: svc.ReplicationPolicy, RBAC: svc.RBAC}
}
