// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package certificate_test

import (
	"testing"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/gorp"
	apiauth "github.com/synnaxlabs/synnax/pkg/api/auth"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	apicertificate "github.com/synnaxlabs/synnax/pkg/api/certificate"
	apitestutil "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	rbactestutil "github.com/synnaxlabs/synnax/pkg/service/access/rbac/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/encoding/msgpack"
	. "github.com/synnaxlabs/x/testutil"
)

func TestAPICertificate(t *testing.T) {
	RegisterFailHandler(Fail)
	msgpack.RegisterUUID()
	RunSpecs(t, "API Certificate Suite", SuiteConfig())
}

var _ = ShouldNotLeakGoroutinesPerSpec()

var (
	db  *gorp.DB
	svc *service.Layer
	// The handlers run the routes as the API layer binds them.
	create freighter.UnaryHandler[
		apicertificate.CreateRequest,
		apicertificate.CreateResponse,
	]
	retrieve freighter.UnaryHandler[
		apicertificate.RetrieveRequest,
		apicertificate.RetrieveResponse,
	]
	del      freighter.UnaryHandler[apicertificate.DeleteRequest, struct{}]
	dispatch freighter.UnaryHandler[apicertificate.DispatchRequest, apicertificate.DispatchResponse]
	refresh  freighter.UnaryHandler[apicertificate.RefreshRequest, struct{}]
)

var _ = BeforeSuite(func(ctx SpecContext) {
	ShouldNotLeakGoroutines()
	node := testutil.NewNode(ctx)
	db = node.DB
	svc = MustOpenContext(svctestutil.OpenLayer(ctx, node))
	apiSvc := MustSucceed(apicertificate.NewService(apicertificate.ServiceConfig{
		Certificate: svc.Certificate,
	}))
	binder := MustSucceed(bind.NewService(bind.ServiceConfig{
		IdempotencySecret: []byte("secret"),
		Holders:           svc.TaskHolders,
		DB:                node.DB,
		RBAC:              svc.RBAC,
		Held:              apiauth.HeldTables(),
		Owned:             apicertificate.OwnedTables(),
	}))
	create = apitestutil.BindCreate(binder, apiSvc.Create, apiSvc.Replay())
	retrieve = bind.Read(binder, apiSvc.Retrieve)
	del = bind.Write(binder, apiSvc.Delete)
	dispatch = bind.Write(binder, apiSvc.Dispatch)
	refresh = bind.WriteUnchecked(node.DB, apiSvc.Refresh)
})

// createUser creates a user whose role allows nothing.
func createUser(ctx SpecContext) user.User {
	GinkgoHelper()
	return MustSucceed(rbactestutil.CreateUser(ctx, db, svc.RBAC, svc.User, user.User{
		Name: "user-" + uuid.New().String(),
	}))
}

// grant gives the subject the actions on the objects.
func grant(
	ctx SpecContext,
	subject resource.ID,
	actions []access.Action,
	objects ...resource.ID,
) {
	GinkgoHelper()
	key := MustSucceed(user.KeyFromResourceID(subject))
	MustSucceed(
		rbactestutil.Grant(ctx, db, svc.RBAC, svc.User, key, actions, objects...),
	)
}
