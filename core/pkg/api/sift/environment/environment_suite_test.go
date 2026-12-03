// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package environment_test

import (
	"testing"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/gorp"
	apiauth "github.com/synnaxlabs/synnax/pkg/api/auth"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	apienvironment "github.com/synnaxlabs/synnax/pkg/api/sift/environment"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	rbactestutil "github.com/synnaxlabs/synnax/pkg/service/access/rbac/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/synnax/pkg/service/sift/environment"
	taskconfig "github.com/synnaxlabs/synnax/pkg/service/task/config"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/encoding/msgpack"
	. "github.com/synnaxlabs/x/testutil"
)

func TestAPISiftEnvironment(t *testing.T) {
	RegisterFailHandler(Fail)
	msgpack.RegisterUUID()
	RunSpecs(t, "API Sift Environment Suite", SuiteConfig())
}

var _ = ShouldNotLeakGoroutinesPerSpec()

var (
	db     *gorp.DB
	svc    *service.Layer
	apiSvc *apienvironment.Service
	// apiKey is a secret that every environment of the suite names.
	apiKey secret.Key
	// These handlers run their routes as the API layer binds them.
	create freighter.UnaryHandler[
		apienvironment.CreateRequest,
		apienvironment.CreateResponse,
	]
	retrieve freighter.UnaryHandler[
		apienvironment.RetrieveRequest,
		apienvironment.RetrieveResponse,
	]
	dispatch freighter.UnaryHandler[apienvironment.DispatchRequest, struct{}]
	del      freighter.UnaryHandler[apienvironment.DeleteRequest, struct{}]
)

var _ = BeforeSuite(func(ctx SpecContext) {
	ShouldNotLeakGoroutines()
	node := testutil.NewNode(ctx)
	db = node.DB
	svc = MustOpenContext(svctestutil.OpenLayer(ctx, node))
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		s := secret.Secret{Variant: secret.StoredSecret{
			Base: secret.Base{Name: "Sift API key"},
		}}
		if err := svc.Secret.NewWriter(tx).Create(ctx, &s, []byte("key")); err != nil {
			return err
		}
		apiKey = s.Base().Key
		return svc.Rack.NewWriter(tx).Apply(
			ctx,
			svc.Rack.EmbeddedKey,
			rack.NewSetAction(rack.SetPayload{
				Path:  []string{"integrations"},
				Value: []string{environment.Integration},
			}),
		)
	})).To(Succeed())
	apiSvc = MustSucceed(apienvironment.NewService(apienvironment.ServiceConfig{
		Environment: svc.Sift.Environments,
		Status:      svc.Status,
	}))
	binder := MustSucceed(bind.NewService(bind.ServiceConfig{
		Holders: taskconfig.NewHolders(),
		DB:      node.DB,
		RBAC:    svc.RBAC,
		Held:    apiauth.HeldTables(),
	}))
	create = bind.Write(binder, apiSvc.Create)
	dispatch = bind.Write(binder, apiSvc.Dispatch)
	del = bind.Write(binder, apiSvc.Delete)
	retrieve = bind.Read(binder, apiSvc.Retrieve)
})

// createUser creates a user that can do nothing.
func createUser(ctx SpecContext) user.User {
	GinkgoHelper()
	return MustSucceed(rbactestutil.CreateUser(ctx, db, svc.RBAC, svc.User, user.User{
		Name: "user-" + uuid.New().String(),
	}))
}

// grant grants the actions on the objects to u.
func grant(
	ctx SpecContext,
	u user.User,
	actions []access.Action,
	objects ...resource.ID,
) {
	GinkgoHelper()
	MustSucceed(
		rbactestutil.Grant(ctx, db, svc.RBAC, svc.User, u.Key, actions, objects...),
	)
}
