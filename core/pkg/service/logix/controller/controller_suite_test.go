// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package controller_test

import (
	"context"
	"testing"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/logix/controller"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/x/net"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var (
	node testutil.Node
	db   *gorp.DB
)

var _ = BeforeSuite(func(ctx SpecContext) {
	ShouldNotLeakGoroutines()
	node = testutil.NewNode(ctx)
	db = node.DB
})

func TestController(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Service Logix Controller Suite", SuiteConfig())
}

var _ = ShouldNotLeakGoroutinesPerSpec()

// enableLogix makes the embedded rack of racks run Logix.
func enableLogix(ctx context.Context, tx gorp.Tx, racks *rack.Service) error {
	return racks.NewWriter(tx).Apply(
		ctx,
		racks.EmbeddedKey,
		rack.NewSetAction(rack.SetPayload{
			Path:  []string{"integrations"},
			Value: []rack.Integration{rack.IntegrationLogix},
		}),
	)
}

// newController returns a valid controller on rack r with no key.
func newController(r rack.Key) controller.Controller {
	return controller.Controller{
		Rack:    r,
		Name:    uuid.New().String(),
		Address: net.Address{Host: "boiler"},
		Path:    "1,0",
	}
}

// read binds tag to channel.
func read(tag string, ch channel.Key) controller.Read {
	return controller.Read{Key: ch.String(), Tag: tag, Channel: ch}
}

// write binds tag to channel.
func write(tag string, ch channel.Key) controller.Write {
	return controller.Write{Key: ch.String(), Tag: tag, Channel: ch}
}

// createChannels creates count virtual float64 channels in tx and returns their keys.
func createChannels(
	ctx context.Context,
	svc *channel.Service,
	tx gorp.Tx,
	count int,
) channel.Keys {
	GinkgoHelper()
	channels := make([]channel.Channel, count)
	for i := range channels {
		channels[i] = channel.Channel{
			Name:     channeltestutil.UniqueChannelName(),
			DataType: telem.Float64T,
			Virtual:  true,
		}
	}
	Expect(svc.NewWriter(tx).CreateMany(ctx, &channels)).To(Succeed())
	return channel.KeysFromChannels(channels)
}
