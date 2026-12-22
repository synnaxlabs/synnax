// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package camera_test

import (
	"context"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	apicamera "github.com/synnaxlabs/synnax/pkg/api/rtsp/camera"
	apitestutil "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

func TestAPIRTSPCamera(t *testing.T) {
	RegisterFailHandler(Fail)
	msgpack.RegisterUUID()
	RunSpecs(t, "API RTSP Camera Suite", SuiteConfig())
}

var _ = ShouldNotLeakGoroutinesPerSpec()

var (
	db     *gorp.DB
	svc    *service.Layer
	apiSvc *apicamera.Service
	// These handlers run their routes as the API layer binds them.
	create   freighter.UnaryHandler[apicamera.CreateRequest, apicamera.CreateResponse]
	dispatch freighter.UnaryHandler[apicamera.DispatchRequest, struct{}]
	del      freighter.UnaryHandler[apicamera.DeleteRequest, struct{}]
	retrieve freighter.UnaryHandler[
		apicamera.RetrieveRequest,
		apicamera.RetrieveResponse,
	]
)

var _ = BeforeSuite(func(ctx SpecContext) {
	ShouldNotLeakGoroutines()
	node := testutil.NewNode(ctx)
	db = node.DB
	svc = layer.Start(ctx, node)
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return svc.Rack.NewWriter(tx).Apply(
			ctx,
			svc.Rack.EmbeddedKey,
			rack.NewSetAction(rack.SetPayload{
				Path:  []string{"integrations"},
				Value: []string{"rtsp"},
			}),
		)
	})).To(Succeed())
	apiSvc = MustSucceed(apicamera.NewService(apicamera.ServiceConfig{
		Camera: svc.RTSP.Cameras,
		Status: svc.Status,
	}))
	binder := apitestutil.NewBinder(node.DB, svc)
	create = apitestutil.BindCreate(binder, apiSvc.Create, apiSvc.Replay())
	dispatch = bind.Write(binder, apiSvc.Dispatch)
	del = bind.Write(binder, apiSvc.Delete)
	retrieve = bind.Read(binder, apiSvc.Retrieve)
})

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
