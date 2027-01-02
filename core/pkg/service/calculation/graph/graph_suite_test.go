// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package graph_test

import (
	"context"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	graph "github.com/synnaxlabs/synnax/pkg/service/calculation/graph"
	calctestutil "github.com/synnaxlabs/synnax/pkg/service/calculation/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/encoding/msgpack"
	. "github.com/synnaxlabs/x/testutil"
)

func TestGraph(t *testing.T) {
	RegisterFailHandler(Fail)
	msgpack.RegisterUUID()
	RunSpecs(t, "Service Calculation Graph Suite", SuiteConfig())
}

var _ = ShouldNotLeakGoroutinesPerSpec()

// services are the services of one test Core that a calculation graph reads.
type services struct {
	db      *gorp.DB
	channel *channel.Service
	status  *status.Service
	groups  *group.Service
	calcs   calctestutil.Creator
}

// openServices opens the services of a new test Core. They close at the end of the
// current Ginkgo scope.
func openServices(ctx context.Context) services {
	GinkgoHelper()
	node := testutil.NewNode(ctx)
	s := services{db: node.DB, groups: channeltestutil.OpenGroups(ctx, node.DB)}
	MustOpen(label.OpenService(ctx, label.ServiceConfig{DB: s.db}))
	s.status = MustOpen(status.OpenService(ctx, status.ServiceConfig{DB: s.db}))
	s.channel = MustOpen(channel.OpenService(ctx, channel.ServiceConfig{
		Channel: node.Channel,
		Framer:  node.Framer,
		TS:      node.Storage.TS,
		DB:      s.db,
		HostKey: node.Identity.HostKey,
		Status:  s.status,
		Group:   s.groups,
	}))
	s.calcs = calctestutil.Creator{
		DB:      s.db,
		Channel: s.channel,
		Calculation: MustOpen(calculation.OpenService(ctx, calculation.ServiceConfig{
			DB:      s.db,
			Channel: s.channel,
		})),
	}
	return s
}

// openGraph opens a graph on s and runs it until the end of the current Ginkgo scope.
func (s services) openGraph(ctx context.Context) *graph.Graph {
	GinkgoHelper()
	g := MustOpen(graph.Open(ctx, graph.Config{
		DB:          s.db,
		Channel:     s.channel,
		Calculation: s.calcs.Calculation,
		Status:      s.status,
		Group:       s.groups,
	}))
	StartRun(g.Run)
	return g
}
