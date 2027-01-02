// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package text_test

import (
	"context"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	apitestutil "github.com/synnaxlabs/synnax/pkg/api/testutil"
	apitext "github.com/synnaxlabs/synnax/pkg/api/text"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/synnax/pkg/service/text"
	"github.com/synnaxlabs/x/encoding/msgpack"
	. "github.com/synnaxlabs/x/testutil"
)

func TestAPIText(t *testing.T) {
	RegisterFailHandler(Fail)
	msgpack.RegisterUUID()
	RunSpecs(t, "API Text Suite", SuiteConfig())
}

var _ = ShouldNotLeakGoroutinesPerSpec()

var (
	db  *gorp.DB
	svc *service.Layer
	// create, del, dispatch, and retrieve run their routes as the API layer binds them.
	create freighter.UnaryHandler[
		apitext.CreateRequest,
		apitext.CreateResponse,
	]
	del      freighter.UnaryHandler[apitext.DeleteRequest, struct{}]
	dispatch freighter.UnaryHandler[apitext.DispatchRequest, apitext.DispatchResponse]
	retrieve freighter.UnaryHandler[
		apitext.RetrieveRequest,
		apitext.RetrieveResponse,
	]
	apiSvc *apitext.Service
	proj   project.Project
)

var _ = BeforeSuite(func(ctx SpecContext) {
	ShouldNotLeakGoroutines()
	node := testutil.NewNode(ctx)
	db = node.DB
	svc = MustOpenContext(layer.Open(ctx, node))
	grant = apitestutil.NewGrant(db, svc)
	apiSvc = MustSucceed(apitext.NewService(apitext.ServiceConfig{
		Text: svc.Text,
	}))
	binder := apitestutil.NewBinder(node.DB, svc)
	create = apitestutil.BindCreate(binder, apiSvc.Create, apiSvc.Replay())
	del = bind.Write(binder, apiSvc.Delete)
	dispatch = bind.Write(binder, apiSvc.Dispatch)
	retrieve = bind.Read(binder, apiSvc.Retrieve)
	proj = project.Project{Name: "test-project"}
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return svc.Project.NewWriter(tx).Create(ctx, &proj)
	})).To(Succeed())
})

// grant grants the action on the objects to the subject.
var grant apitestutil.GrantFunc

// createOne creates s through CreateMany and writes the stored text style back to s.
func createOne(
	ctx context.Context,
	w text.Writer,
	s *text.Style,
) error {
	created := []text.Style{*s}
	if err := w.CreateMany(ctx, created); err != nil {
		return err
	}
	*s = created[0]
	return nil
}
