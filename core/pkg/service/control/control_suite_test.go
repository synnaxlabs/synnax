// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package control_test

import (
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	calcgraph "github.com/synnaxlabs/synnax/pkg/service/calculation/graph"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/control"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/signals"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/encoding/msgpack"
	. "github.com/synnaxlabs/x/testutil"
)

func TestControl(t *testing.T) {
	RegisterFailHandler(Fail)
	msgpack.RegisterUUID()
	RunSpecs(t, "Service Control Suite", SuiteConfig())
}

var (
	dist       testutil.Node
	channelSvc *channel.Service
	framerSvc  *framer.Service
	controlSvc *control.Service
)

var _ = BeforeSuite(func(ctx SpecContext) {
	ShouldNotLeakGoroutines()
	dist = testutil.NewNode(ctx)
	MustOpen(label.OpenService(ctx, label.ServiceConfig{
		DB: dist.DB,
	}))
	statusSvc := MustOpen(status.OpenService(ctx, status.ServiceConfig{
		DB: dist.DB,
	}))
	groups := MustOpen(group.OpenService(ctx, group.ServiceConfig{
		DB:        dist.DB,
		NameRules: channeltestutil.NameRules(),
	}))
	channelSvc = MustOpen(channel.OpenService(ctx, channel.ServiceConfig{
		Channel: dist.Channel,
		TS:      dist.Storage.TS,
		Framer:  dist.Framer,
		DB:      dist.DB,
		HostKey: dist.Identity.HostKey,
		Status:  statusSvc,
		Group:   groups,
	}))
	calcSvc := MustOpen(calculation.OpenService(ctx, calculation.ServiceConfig{
		DB:      dist.DB,
		Channel: channelSvc,
		Framer:  dist.Framer,
		Status:  statusSvc,
	}))
	channelGraph := MustOpen(calcgraph.Open(ctx, calcgraph.Config{
		DB:          dist.DB,
		Calculation: calcSvc,
		Channel:     channelSvc,
		Status:      statusSvc,
		Group:       groups,
	}))
	framerSvc = MustOpen(framer.OpenService(ctx, framer.ServiceConfig{
		DB:           dist.DB,
		Framer:       dist.Framer,
		Channel:      channelSvc,
		Calculation:  calcSvc,
		ChannelGraph: channelGraph,
	}))
	sigs := MustSucceed(signals.New(signals.Config{
		DB:      dist.DB,
		Channel: channelSvc,
		Framer:  dist.Framer,
	}))
	controlSvc = MustOpen(control.OpenService(ctx, control.ServiceConfig{
		Control: dist.Control,
		Signals: sigs,
	}))
})

var _ = ShouldNotLeakGoroutinesPerSpec()
