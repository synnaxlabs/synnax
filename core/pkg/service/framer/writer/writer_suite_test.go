// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package writer_test

import (
	"context"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/distribution"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/framer/writer"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/storage"
	storagetestutil "github.com/synnaxlabs/synnax/pkg/storage/testutil"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/encoding/msgpack"
	. "github.com/synnaxlabs/x/testutil"
)

func TestWriter(t *testing.T) {
	RegisterFailHandler(Fail)
	msgpack.RegisterUUID()
	RunSpecs(t, "Service Framer Writer Suite", SuiteConfig())
}

var testSubject = control.Subject{Name: "test_writer"}

var (
	mockNode   testutil.Node
	channelSvc *channel.Service
	writerSvc  *writer.Service
)

var _ = BeforeSuite(func(ctx SpecContext) {
	ShouldNotLeakGoroutines()
	mockNode, channelSvc, writerSvc = openServices(ctx, false)
})

// freeClock is the first clock key that storage picks on a node of openServices, which
// names no channel.
const freeClock = cesium.ChannelKey(1<<20 | 1<<19)

// openServices opens a node, on the pointer log when pointerLog is true, with the
// channel and writer services on it. Their teardown runs at the end of the calling
// Ginkgo node.
func openServices(
	ctx context.Context,
	pointerLog bool,
) (testutil.Node, *channel.Service, *writer.Service) {
	GinkgoHelper()
	var overrides []distribution.LayerConfig
	if pointerLog {
		next := freeClock
		layer := DeferClose(storagetestutil.OpenLayer(
			GinkgoT().Context(),
			storage.LayerConfig{
				PointerLogEnabled: new(true),
				ClockKeys: func(_ context.Context, n int) ([]cesium.ChannelKey, error) {
					keys := make([]cesium.ChannelKey, n)
					for i := range keys {
						keys[i], next = next, next+1
					}
					return keys, nil
				},
			},
		))
		overrides = append(overrides, distribution.LayerConfig{Storage: layer.Layer})
	}
	n := testutil.NewNode(ctx, overrides...)
	MustOpen(label.OpenService(ctx, label.ServiceConfig{DB: n.DB}))
	statusSvc := MustOpen(status.OpenService(ctx, status.ServiceConfig{DB: n.DB}))
	groupSvc := channeltestutil.OpenGroups(ctx, n.DB)
	channels := channeltestutil.OpenService(ctx, n, statusSvc, groupSvc)
	writers := MustSucceed(writer.NewService(writer.ServiceConfig{
		DB:                n.DB,
		Framer:            n.Framer,
		Channel:           channels,
		PointerLogEnabled: new(pointerLog),
	}))
	return n, channels, writers
}

var _ = ShouldNotLeakGoroutinesPerSpec()
