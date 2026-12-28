// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package scale_test

import (
	"context"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	apiscale "github.com/synnaxlabs/synnax/pkg/api/scale"
	apitestutil "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/scale"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/x/encoding/msgpack"
	. "github.com/synnaxlabs/x/testutil"
)

func TestAPIScale(t *testing.T) {
	RegisterFailHandler(Fail)
	msgpack.RegisterUUID()
	RunSpecs(t, "API Scale Suite", SuiteConfig())
}

var _ = ShouldNotLeakGoroutinesPerSpec()

var (
	db  *gorp.DB
	svc *service.Layer
	// create, del, dispatch, and retrieve run their routes as the API layer
	// binds them.
	create freighter.UnaryHandler[
		apiscale.CreateRequest,
		apiscale.CreateResponse,
	]
	del      freighter.UnaryHandler[apiscale.DeleteRequest, struct{}]
	dispatch freighter.UnaryHandler[apiscale.DispatchRequest, apiscale.DispatchResponse]
	retrieve freighter.UnaryHandler[
		apiscale.RetrieveRequest,
		apiscale.RetrieveResponse,
	]
)

var _ = BeforeSuite(func(ctx SpecContext) {
	ShouldNotLeakGoroutines()
	node := testutil.NewNode(ctx)
	db = node.DB
	svc = MustOpenContext(layer.Open(ctx, node))
	grant = apitestutil.NewGrant(db, svc)
	apiSvc := MustSucceed(apiscale.NewService(apiscale.ServiceConfig{
		Scale: svc.Scale,
	}))
	binder := apitestutil.NewBinder(node.DB, svc)
	create = apitestutil.BindCreate(binder, apiSvc.Create, apiSvc.Replay())
	del = bind.Write(binder, apiSvc.Delete)
	dispatch = bind.Write(binder, apiSvc.Dispatch)
	retrieve = bind.Read(binder, apiSvc.Retrieve)
})

// grant grants the action on the objects to the subject.
var grant apitestutil.GrantFunc

// createOne creates s through CreateMany and writes the stored scale back to s.
func createOne(
	ctx context.Context,
	w scale.Writer,
	s *scale.Scale,
) error {
	created := []scale.Scale{*s}
	if err := w.CreateMany(ctx, created); err != nil {
		return err
	}
	*s = created[0]
	return nil
}
