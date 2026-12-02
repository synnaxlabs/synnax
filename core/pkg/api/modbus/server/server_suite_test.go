// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package server_test

import (
	"context"
	"testing"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/gorp"
	apiauth "github.com/synnaxlabs/synnax/pkg/api/auth"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	apiserver "github.com/synnaxlabs/synnax/pkg/api/modbus/server"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	rbactestutil "github.com/synnaxlabs/synnax/pkg/service/access/rbac/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/modbus/server"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/net"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

func TestAPIModbusServer(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "API Modbus Server Suite", SuiteConfig())
}

var _ = ShouldNotLeakGoroutinesPerSpec()

var (
	db     *gorp.DB
	svc    *service.Layer
	apiSvc *apiserver.Service
	// These handlers run their routes as the API layer binds them.
	create   freighter.UnaryHandler[apiserver.CreateRequest, apiserver.CreateResponse]
	del      freighter.UnaryHandler[apiserver.DeleteRequest, struct{}]
	dispatch freighter.UnaryHandler[apiserver.DispatchRequest, struct{}]
	retrieve freighter.UnaryHandler[
		apiserver.RetrieveRequest,
		apiserver.RetrieveResponse,
	]
)

var _ = BeforeSuite(func(ctx SpecContext) {
	ShouldNotLeakGoroutines()
	node := testutil.NewNode(ctx)
	db = node.DB
	svc = MustOpenContext(svctestutil.OpenLayer(ctx, node))
	StartRun(svc.Run)
	// The tasks that the Driver starts at boot must run before a spec takes its
	// goroutine baseline.
	Eventually(svc.Driver.Booted()).Should(BeClosed())
	apiSvc = MustSucceed(apiserver.NewService(apiserver.ServiceConfig{
		Server: svc.Modbus.Servers,
		Status: svc.Status,
	}))
	binder := MustSucceed(bind.NewService(bind.ServiceConfig{
		DB:   node.DB,
		RBAC: svc.RBAC,
		Held: apiauth.HeldTables(),
	}))
	create = bind.Write(binder, apiSvc.Create)
	del = bind.Write(binder, apiSvc.Delete)
	dispatch = bind.Write(binder, apiSvc.Dispatch)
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

// tcp returns a TCP connection to host on the Modbus port.
func tcp(host string) server.Connection {
	return server.Connection{Variant: server.TCPConnection{
		Timeout: telem.Second,
		Retries: 1,
		Address: net.Address{Host: host},
		UnitID:  255,
	}}
}

// createChannels creates count virtual float64 channels and returns their keys.
func createChannels(ctx context.Context, count int) channel.Keys {
	GinkgoHelper()
	channels := make([]channel.Channel, count)
	for i := range channels {
		channels[i] = channel.Channel{
			Name:     channeltestutil.UniqueChannelName(),
			DataType: telem.Float64T,
			Virtual:  true,
		}
	}
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return svc.Channel.NewWriter(tx).CreateMany(ctx, &channels)
	})).To(Succeed())
	return channel.KeysFromChannels(channels)
}
