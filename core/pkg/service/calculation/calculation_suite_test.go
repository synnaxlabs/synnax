// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package calculation_test

import (
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	disttestutil "github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/encoding/msgpack"
	. "github.com/synnaxlabs/x/testutil"
)

func TestCalculation(t *testing.T) {
	RegisterFailHandler(Fail)
	msgpack.RegisterUUID()
	RunSpecs(t, "Service Calculation Suite", SuiteConfig())
}

var _ = ShouldNotLeakGoroutinesPerSpec()

// openNode opens a node and a running channel service on it. Both close when the spec
// ends.
func openNode(ctx SpecContext) (disttestutil.Node, *channel.Service) {
	GinkgoHelper()
	node := disttestutil.NewNode(ctx)
	statuses := MustOpen(status.OpenService(ctx, status.ServiceConfig{DB: node.DB}))
	groups := channeltestutil.OpenGroups(ctx, node.DB)
	return node, channeltestutil.OpenService(ctx, node, statuses, groups)
}

// openService opens a node, a running channel service, and a calculation service on
// them. All close when the spec ends.
func openService(
	ctx SpecContext,
) (disttestutil.Node, *channel.Service, *calculation.Service) {
	GinkgoHelper()
	node, channels := openNode(ctx)
	return node, channels, openCalculations(ctx, node, channels)
}

// openChannels opens a channel service on node that does not run. It closes when the
// spec ends.
func openChannels(ctx SpecContext, node disttestutil.Node) *channel.Service {
	GinkgoHelper()
	statuses := MustOpen(status.OpenService(ctx, status.ServiceConfig{DB: node.DB}))
	return MustOpen(channel.OpenService(ctx, channel.ServiceConfig{
		Channel: node.Channel,
		TS:      node.Storage.TS,
		Framer:  node.Framer,
		DB:      node.DB,
		HostKey: node.Identity.HostKey,
		Status:  statuses,
		Group:   channeltestutil.OpenGroups(ctx, node.DB),
	}))
}

// openCalculations opens a calculation service on node and channels. It closes when the
// spec ends.
func openCalculations(
	ctx SpecContext,
	node disttestutil.Node,
	channels *channel.Service,
) *calculation.Service {
	GinkgoHelper()
	return MustOpen(calculation.OpenService(ctx, calculation.ServiceConfig{
		DB:      node.DB,
		Channel: channels,
		Framer:  node.Framer,
	}))
}
