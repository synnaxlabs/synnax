// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package metadata_test

import (
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	apimetadata "github.com/synnaxlabs/synnax/pkg/api/ranger/metadata"
	apitestutil "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	rbactestutil "github.com/synnaxlabs/synnax/pkg/service/access/rbac/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/encoding/msgpack"
	. "github.com/synnaxlabs/x/testutil"
)

func TestAPIMetadata(t *testing.T) {
	RegisterFailHandler(Fail)
	msgpack.RegisterUUID()
	RunSpecs(t, "API Range Metadata Suite", SuiteConfig())
}

var _ = ShouldNotLeakGoroutinesPerSpec()

var (
	db  *gorp.DB
	svc *service.Layer
	// The handlers run their routes as the API layer binds them.
	create   freighter.UnaryHandler[apimetadata.CreateRequest, apimetadata.CreateResponse]
	retrieve freighter.UnaryHandler[apimetadata.RetrieveRequest, apimetadata.RetrieveResponse]
	dispatch freighter.UnaryHandler[apimetadata.DispatchRequest, apimetadata.DispatchResponse]
	del      freighter.UnaryHandler[apimetadata.DeleteRequest, struct{}]
)

var _ = BeforeSuite(func(ctx SpecContext) {
	ShouldNotLeakGoroutines()
	node := testutil.NewNode(ctx)
	db = node.DB
	svc = MustOpenContext(layer.Open(ctx, node))
	apiSvc := MustSucceed(apimetadata.NewService(apimetadata.ServiceConfig{
		Metadata: svc.RangeMetadata,
	}))
	binder := apitestutil.NewBinder(node.DB, svc)
	create = bind.Write(binder, apiSvc.Create)
	retrieve = bind.Read(binder, apiSvc.Retrieve)
	dispatch = bind.Write(binder, apiSvc.Dispatch)
	del = bind.Write(binder, apiSvc.Delete)
})

// grant grants u the action on the objects.
func grant(ctx SpecContext, u user.User, action access.Action, objects ...resource.ID) {
	GinkgoHelper()
	actions := []access.Action{action}
	MustSucceed(
		rbactestutil.Grant(ctx, db, svc.RBAC, svc.User, u.Key, actions, objects...),
	)
}
