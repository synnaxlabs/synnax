// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package metrics_test

import (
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

var (
	statusSvc  *status.Service
	dist       testutil.Node
	groupSvc   *group.Service
	framerSvc  *framer.Service
	channelSvc *channel.Service
	calcSvc    *calculation.Service
)

func TestMetrics(t *testing.T) {
	RegisterFailHandler(Fail)
	msgpack.RegisterUUID()
	RunSpecs(t, "Service Metrics Suite", SuiteConfig())
}

var _ = ShouldNotLeakGoroutinesPerSpec()

var _ = BeforeSuite(func(ctx SpecContext) {
	ShouldNotLeakGoroutines()
	dist = testutil.NewNode(ctx)
	groupSvc = MustOpen(group.OpenService(ctx, group.ServiceConfig{
		NameRules: channeltestutil.NameRules(),
		DB:        dist.DB,
	}))
	MustOpen(label.OpenService(ctx, label.ServiceConfig{
		DB: dist.DB,
	}))
	statusSvc = MustOpen(status.OpenService(ctx, status.ServiceConfig{
		DB: dist.DB,
	}))
	channelSvc = MustOpen(channel.OpenService(ctx, channel.ServiceConfig{
		Channel: dist.Channel,
		TS:      dist.Storage.TS,
		Framer:  dist.Framer,
		DB:      dist.DB,
		HostKey: dist.Identity.HostKey,
		Status:  statusSvc,
		Group:   groupSvc,
	}))
	calcSvc = MustOpen(calculation.OpenService(ctx, calculation.ServiceConfig{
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
		Group:       groupSvc,
	}))
	framerSvc = MustOpen(framer.OpenService(ctx, framer.ServiceConfig{
		DB:           dist.DB,
		Framer:       dist.Framer,
		Channel:      channelSvc,
		Calculation:  calcSvc,
		ChannelGraph: channelGraph,
	}))
	StartRun(framerSvc.Run)
})

var testSubject = control.Subject{Name: "test_writer"}
