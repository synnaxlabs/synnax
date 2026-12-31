// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package replication_test

import (
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	apireplication "github.com/synnaxlabs/synnax/pkg/api/link/replication"
	apitestutil "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/x/encoding/msgpack"
	. "github.com/synnaxlabs/x/testutil"
)

func TestAPIReplication(t *testing.T) {
	RegisterFailHandler(Fail)
	msgpack.RegisterUUID()
	RunSpecs(t, "API Replication Suite", SuiteConfig())
}

var _ = ShouldNotLeakGoroutinesPerSpec()

var (
	db    *gorp.DB
	svc   *service.Layer
	grant apitestutil.GrantFunc
	// apiKey is a secret that every link of the suite names.
	apiKey secret.Key
	// apiSvc serves the routes that the API layer binds with no wrapper.
	apiSvc *apireplication.Service
	// The rest run their routes as the API layer binds them.
	create freighter.UnaryHandler[
		apireplication.CreateRequest,
		apireplication.CreateResponse,
	]
	del      freighter.UnaryHandler[apireplication.DeleteRequest, struct{}]
	dispatch freighter.UnaryHandler[apireplication.DispatchRequest, struct{}]
	retrieve freighter.UnaryHandler[
		apireplication.RetrieveRequest,
		apireplication.RetrieveResponse,
	]
	applied freighter.UnaryHandler[
		apireplication.AppliedRequest,
		apireplication.AppliedResponse,
	]
	retrieveDestinations freighter.UnaryHandler[
		apireplication.RetrieveDestinationsRequest,
		apireplication.RetrieveDestinationsResponse,
	]
	setDestination freighter.UnaryHandler[
		apireplication.SetDestinationRequest,
		struct{},
	]
)

var _ = BeforeSuite(func(ctx SpecContext) {
	ShouldNotLeakGoroutines()
	node := testutil.NewNode(ctx)
	db = node.DB
	svc = MustOpenContext(layer.Open(ctx, node))
	grant = apitestutil.NewGrant(db, svc)
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		s := secret.Secret{Variant: secret.StoredSecret{
			Base: secret.Base{Name: "API key"},
		}}
		if err := svc.Secret.NewWriter(tx).Create(ctx, &s, []byte("key")); err != nil {
			return err
		}
		apiKey = s.Base().Key
		return svc.Core.NewWriter(tx).Rename(ctx, "Core A")
	})).To(Succeed())
	apiSvc = MustSucceed(apireplication.NewService(fullConfig()))
	binder := apitestutil.NewBinder(db, svc)
	create = apitestutil.BindCreate(binder, apiSvc.Create, apiSvc.Replay())
	del = bind.Write(binder, apiSvc.Delete)
	dispatch = bind.Write(binder, apiSvc.Dispatch)
	retrieve = bind.Read(binder, apiSvc.Retrieve)
	applied = bind.Read(binder, apiSvc.Applied)
	retrieveDestinations = bind.Read(binder, apiSvc.RetrieveDestinations)
	setDestination = bind.Write(binder, apiSvc.SetDestination)
})

func fullConfig() apireplication.ServiceConfig {
	return apireplication.ServiceConfig{
		Replication: svc.Replication,
		Runtime:     svc.ReplicationRuntime,
		Link:        svc.Link,
		Status:      svc.Status,
		DB:          db,
		RBAC:        svc.RBAC,
	}
}
