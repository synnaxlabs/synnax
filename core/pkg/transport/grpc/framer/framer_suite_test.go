// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package framer_test

import (
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	fgrpc "github.com/synnaxlabs/freighter/grpc"
	. "github.com/synnaxlabs/freighter/grpc/testutil"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api"
	"github.com/synnaxlabs/synnax/pkg/api/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	svcchannel "github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	grpcframer "github.com/synnaxlabs/synnax/pkg/transport/grpc/framer"
	"github.com/synnaxlabs/x/encoding/msgpack"
	. "github.com/synnaxlabs/x/testutil"
	"google.golang.org/grpc"
)

var (
	db            *gorp.DB
	channelSvc    *svcchannel.Service
	apiChannelSvc *channel.Service
	transport     api.Transport
	bindable      fgrpc.BindableTransport
	conn          *grpc.ClientConn
)

// decodeLimit is the decode limit of the frame codecs that the suite binds.
const decodeLimit = 1 << 20

func TestFramer(t *testing.T) {
	RegisterFailHandler(Fail)
	msgpack.RegisterUUID()
	RunSpecs(t, "Transport gRPC Framer Suite", SuiteConfig())
}

var _ = BeforeSuite(func(ctx SpecContext) {
	ShouldNotLeakGoroutines()
	node := testutil.NewNode(ctx)
	db = node.DB
	svc := MustOpenContext(layer.Open(ctx, node))
	channelSvc = svc.Channel
	apiChannelSvc = MustSucceed(channel.NewService(channel.ServiceConfig{
		DB:          db,
		RBAC:        svc.RBAC,
		Channel:     svc.Channel,
		Calculation: svc.Calculation,
		Holders:     svc.TaskHolders,
		TaskPoints:  svc.TaskPoints,
		Impact:      svc.Impact,
		Tree:        svc.Tree,
	}))
	bindable = grpcframer.New(
		&transport,
		apiChannelSvc,
		decodeLimit,
		api.NewErrorCodec(),
	)
	conn = Connect(bindable.BindTo)
})

var _ = ShouldNotLeakGoroutinesPerSpec()
