// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package signals_test

import (
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	calcgraph "github.com/synnaxlabs/synnax/pkg/service/calculation/graph"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/channel/signals"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	svcsignals "github.com/synnaxlabs/synnax/pkg/service/signals"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/encoding/msgpack"
	. "github.com/synnaxlabs/x/testutil"
)

func TestSignals(t *testing.T) {
	RegisterFailHandler(Fail)
	msgpack.RegisterUUID()
	RunSpecs(t, "Service Channel Signals Suite", SuiteConfig())
}

var (
	db         *gorp.DB
	channelSvc *channel.Service
	framerSvc  *framer.Service
)

var _ = BeforeSuite(func(ctx SpecContext) {
	ShouldNotLeakGoroutines()
	node := testutil.NewNode(ctx)
	db = node.DB
	MustOpen(label.OpenService(ctx, label.ServiceConfig{
		DB: node.DB,
	}))
	statusSvc := MustOpen(status.OpenService(ctx, status.ServiceConfig{
		DB: node.DB,
	}))
	groups := MustOpen(group.OpenService(ctx, group.ServiceConfig{
		DB:        node.DB,
		NameRules: channeltestutil.NameRules(),
	}))
	channelSvc = MustOpen(channel.OpenService(ctx, channel.ServiceConfig{
		Channel: node.Channel,
		TS:      node.Storage.TS,
		Framer:  node.Framer,
		DB:      node.DB,
		HostKey: node.Identity.HostKey,
		Status:  statusSvc,
		Group:   groups,
	}))
	calcSvc := MustOpen(calculation.OpenService(ctx, calculation.ServiceConfig{
		DB:      node.DB,
		Channel: channelSvc,
		Framer:  node.Framer,
		Status:  statusSvc,
	}))
	channelGraph := MustOpen(calcgraph.Open(ctx, calcgraph.Config{
		DB:          node.DB,
		Calculation: calcSvc,
		Channel:     channelSvc,
		Status:      statusSvc,
		Group:       groups,
	}))
	framerSvc = MustOpen(framer.OpenService(ctx, framer.ServiceConfig{
		DB:           node.DB,
		Framer:       node.Framer,
		Channel:      channelSvc,
		Calculation:  calcSvc,
		ChannelGraph: channelGraph,
	}))
	sigs := MustSucceed(svcsignals.New(svcsignals.Config{
		DB:      node.DB,
		Channel: channelSvc,
		Framer:  node.Framer,
	}))
	Expect(sigs.PublishTable(ctx, signals.TableConfig(channelSvc))).To(Succeed())
	StartRun(sigs.Run)
	Eventually(sigs.Ready()).Should(BeClosed())
})

var _ = ShouldNotLeakGoroutinesPerSpec()
