// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package testutil opens the framer service and the services that it and its
// calculations read from.
package testutil

import (
	"context"

	"github.com/onsi/ginkgo/v2"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	calcgraph "github.com/synnaxlabs/synnax/pkg/service/calculation/graph"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	xtestutil "github.com/synnaxlabs/x/testutil"
)

// Services are the services that the framer service and its calculations read from.
type Services struct {
	Label        *label.Service
	Status       *status.Service
	Group        *group.Service
	Channel      *channel.Service
	Calculation  *calculation.Service
	ChannelGraph *calcgraph.Graph
}

// OpenServices opens the label, status, group, channel, calculation, and channel graph
// services on node. They close when the spec or the container that opens them ends.
func OpenServices(ctx context.Context, node testutil.Node) Services {
	ginkgo.GinkgoHelper()
	s := Services{
		Label: xtestutil.MustOpen(label.OpenService(ctx, label.ServiceConfig{
			DB: node.DB,
		})),
		Status: xtestutil.MustOpen(status.OpenService(ctx, status.ServiceConfig{
			DB: node.DB,
		})),
		Group: channeltestutil.OpenGroups(ctx, node.DB),
	}
	s.Channel = channeltestutil.OpenService(ctx, node, s.Status, s.Group)
	s.Calculation = xtestutil.MustOpen(calculation.OpenService(
		ctx,
		calculation.ServiceConfig{
			DB:      node.DB,
			Channel: s.Channel,
		},
	))
	s.ChannelGraph = xtestutil.MustOpen(calcgraph.Open(ctx, calcgraph.Config{
		DB:          node.DB,
		Calculation: s.Calculation,
		Channel:     s.Channel,
		Status:      s.Status,
		Group:       s.Group,
	}))
	xtestutil.StartRun(s.ChannelGraph.Run)
	return s
}

// OpenFramer opens a framer service on node that computes calculations with s. It
// closes when the spec or the container that opens it ends.
func (s Services) OpenFramer(ctx context.Context, node testutil.Node) *framer.Service {
	ginkgo.GinkgoHelper()
	return xtestutil.MustOpen(framer.OpenService(ctx, framer.ServiceConfig{
		DB:           node.DB,
		Framer:       node.Framer,
		Channel:      s.Channel,
		Calculation:  s.Calculation,
		ChannelGraph: s.ChannelGraph,
	}))
}
