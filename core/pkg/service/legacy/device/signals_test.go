// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package device_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/role"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/signals"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Signals", func() {
	It(
		"Should publish device changes when a provider is configured",
		func(ctx SpecContext) {
			node := testutil.NewNode(ctx)
			MustOpen(label.OpenService(ctx, label.ServiceConfig{DB: node.DB}))
			statusSvc := MustOpen(status.OpenService(ctx, status.ServiceConfig{
				DB: node.DB,
			}))
			groups := MustOpen(group.OpenService(ctx, group.ServiceConfig{
				DB:        node.DB,
				NameRules: channeltestutil.NameRules(),
			}))
			channelSvc := MustOpen(channel.OpenService(ctx, channel.ServiceConfig{
				Channel: node.Channel,
				TS:      node.Storage.TS,
				Framer:  node.Framer,
				DB:      node.DB,
				HostKey: node.Identity.HostKey,
				Status:  statusSvc,
				Group:   groups,
			}))
			sigs := MustSucceed(signals.New(signals.Config{
				DB:      node.DB,
				Channel: channelSvc,
				Framer:  node.Framer,
			}))
			roleSvc := MustOpen(role.OpenService(ctx, role.ServiceConfig{DB: node.DB}))
			rackSvc := MustOpen(rack.OpenService(ctx, rack.ServiceConfig{
				DB:      node.DB,
				HostKey: node.Identity.HostKey,
				Status:  statusSvc,
				DriverRole: MustSucceed(
					racktestutil.CreateDriverRole(ctx, node.DB, roleSvc),
				),
			}))
			MustOpen(device.OpenService(ctx, device.ServiceConfig{
				DB:      node.DB,
				Status:  statusSvc,
				Rack:    rackSvc,
				Signals: sigs,
			}))
			for _, name := range []string{"sy_device_set", "sy_device_delete"} {
				var ch channel.Channel
				Expect(channelSvc.NewRetrieve().Where(channel.MatchNames(name)).
					Entry(&ch).Exec(ctx, node.DB)).To(Succeed())
				Expect(ch.Virtual).To(BeTrue())
			}
		},
	)
})
