// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package grpc_test

import (
	"context"
	"net"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	fgrpc "github.com/synnaxlabs/freighter/grpc"
	"github.com/synnaxlabs/synnax/pkg/api"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/synnax/pkg/transport/grpc"
	"github.com/synnaxlabs/x/encoding/msgpack"
	. "github.com/synnaxlabs/x/testutil"
	ggrpc "google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
)

var (
	apiLayer  *api.Layer
	rootToken string
)

func TestGRPC(t *testing.T) {
	RegisterFailHandler(Fail)
	msgpack.RegisterUUID()
	RunSpecs(t, "Transport gRPC Suite", SuiteConfig())
}

var _ = BeforeSuite(func(ctx SpecContext) {
	ShouldNotLeakGoroutines()
	node := testutil.NewNode(ctx)
	rootCreds := auth.Credentials{Username: "root", Password: "synnax-password"}
	svc := MustOpenContext(layer.Open(
		ctx,
		node,
		service.LayerConfig{RootCredentials: rootCreds},
	))
	apiLayer = MustSucceed(api.NewLayer(api.LayerConfig{
		Service:      svc,
		Distribution: node.Layer,
		Errors:       api.NewErrorCodec(),
	}))
	_, rootToken = MustSucceed2(svc.Auth.LogIn(
		ctx,
		auth.Proof{Variant: auth.PasswordProof{Credentials: rootCreds}},
		auth.Origin{},
	))
})

var _ = ShouldNotLeakGoroutinesPerSpec()

// connect serves the transports of apiLayer until the spec ends, and returns a
// connection to them.
func connect(ctx context.Context, opts ...ggrpc.ServerOption) *ggrpc.ClientConn {
	GinkgoHelper()
	lis := MustSucceed(new(net.ListenConfig).Listen(ctx, "tcp", "127.0.0.1:0"))
	server := ggrpc.NewServer(opts...)
	fgrpc.CompoundBindableTransport(grpc.Bind(apiLayer)).BindTo(server)
	served := make(chan error, 1)
	go func() { served <- server.Serve(lis) }()
	DeferCleanup(func() {
		server.Stop()
		Eventually(served).Should(Receive(BeNil()))
	})
	conn := MustSucceed(ggrpc.NewClient(
		lis.Addr().String(),
		ggrpc.WithTransportCredentials(insecure.NewCredentials()),
	))
	DeferCleanup(conn.Close)
	return conn
}
