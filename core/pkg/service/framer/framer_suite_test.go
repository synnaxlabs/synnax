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
	"context"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	calcgraph "github.com/synnaxlabs/synnax/pkg/service/calculation/graph"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/encoding/msgpack"
	. "github.com/synnaxlabs/x/testutil"
)

func TestFramer(t *testing.T) {
	RegisterFailHandler(Fail)
	msgpack.RegisterUUID()
	RunSpecs(t, "Service Framer Suite", SuiteConfig())
}

var (
	node         testutil.Node
	channelSvc   *channel.Service
	channelGraph *calcgraph.Graph
	framerSvc    *framer.Service
	validCfg     framer.ServiceConfig
)

// newFramerConfig opens the label, status, and channel services backing a framer
// Service on n and returns a valid framer.ServiceConfig. It is used both to build the
// shared suite-level service and to spin up isolated services within individual specs
// (e.g. to exercise Close without conflicting with the shared service's control update
// channel).
func newFramerConfig(ctx context.Context, n testutil.Node) framer.ServiceConfig {
	GinkgoHelper()
	MustOpen(label.OpenService(ctx, label.ServiceConfig{
		DB: n.DB,
	}))
	statusSvc := MustOpen(status.OpenService(ctx, status.ServiceConfig{
		DB: n.DB,
	}))
	groups := MustOpen(group.OpenService(ctx, group.ServiceConfig{
		DB:        n.DB,
		NameRules: channeltestutil.NameRules(),
	}))
	channelSvc := MustOpen(channel.OpenService(ctx, channel.ServiceConfig{
		Channel: n.Channel,
		TS:      n.Storage.TS,
		Framer:  n.Framer,
		DB:      n.DB,
		HostKey: n.Identity.HostKey,
		Status:  statusSvc,
		Group:   groups,
	}))
	calcSvc := MustOpen(calculation.OpenService(ctx, calculation.ServiceConfig{
		DB:      n.DB,
		Channel: channelSvc,
		Framer:  n.Framer,
		Status:  statusSvc,
	}))
	graph := MustOpen(calcgraph.Open(ctx, calcgraph.Config{
		DB:          n.DB,
		Calculation: calcSvc,
		Channel:     channelSvc,
		Status:      statusSvc,
		Group:       groups,
	}))
	return framer.ServiceConfig{
		DB:           n.DB,
		Framer:       n.Framer,
		Channel:      channelSvc,
		Calculation:  calcSvc,
		ChannelGraph: graph,
	}
}

var _ = BeforeSuite(func(ctx SpecContext) {
	ShouldNotLeakGoroutines()
	node = testutil.NewNode(ctx)
	validCfg = newFramerConfig(ctx, node)
	channelSvc = validCfg.Channel
	channelGraph = validCfg.ChannelGraph
	framerSvc = MustOpen(framer.OpenService(ctx, validCfg))
})

var _ = ShouldNotLeakGoroutinesPerSpec()

var testSubject = control.Subject{Name: "test_writer"}
