// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package tcp_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/bus"
	bustestutil "github.com/synnaxlabs/synnax/pkg/service/bus/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	"github.com/synnaxlabs/synnax/pkg/service/tcp"
	"github.com/synnaxlabs/synnax/pkg/service/tcp/server"
	"github.com/synnaxlabs/x/net"
	"github.com/synnaxlabs/x/patch"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = bustestutil.DescribeService(
	"tcp",
	func() bustestutil.Services { return services },
	func(
		ctx context.Context,
		s bustestutil.Services,
	) *bus.Service[tcp.ReadConfig, tcp.WriteConfig, *tcp.ReadConfig, *tcp.WriteConfig] {
		return MustOpen(tcp.OpenService(ctx, tcp.ServiceConfig{
			DB:      s.DB,
			Channel: s.Channel,
			ICD:     s.ICD,
			Status:  s.Status,
		})).Service
	},
)

var _ = Describe("Service", func() {
	It("Should store the configs of TCP read, write, and scan tasks", func(
		ctx SpecContext,
	) {
		svc := MustOpen(tcp.OpenService(ctx, tcp.ServiceConfig{
			DB:      services.DB,
			Channel: services.Channel,
			ICD:     services.ICD,
			Status:  services.Status,
		}))
		Expect(svc.Read.Type()).To(Equal("tcp_read"))
		Expect(svc.Write.Type()).To(Equal("tcp_write"))
		Expect(svc.Scan.Type()).To(Equal("tcp_scan"))
		Expect(svc.Stores()).To(HaveExactElements(svc.Read, svc.Write, svc.Scan))
	})
})

// openDevices opens a service on the services of the suite. Its read store comes first,
// then its write store.
func openDevices(ctx context.Context) bustestutil.Devices {
	GinkgoHelper()
	svc := MustOpen(tcp.OpenService(ctx, tcp.ServiceConfig{
		DB:      services.DB,
		Channel: services.Channel,
		ICD:     services.ICD,
		Status:  services.Status,
	}))
	return bustestutil.Devices{
		Services: services,
		Stores:   []config.Store{svc.Read, svc.Write},
		Create: func(
			ctx context.Context,
			tx gorp.Tx,
			key uuid.UUID,
			rack rack.Key,
		) error {
			d := server.Server{
				Key:     key,
				Rack:    rack,
				Name:    "PLC " + key.String(),
				Address: net.Endpoint{Host: "10.0.0.5", Port: 502},
			}
			return svc.Servers.NewWriter(tx).Create(ctx, &d)
		},
		Set: func(
			ctx context.Context,
			tx gorp.Tx,
			key uuid.UUID,
			set patch.Set,
		) error {
			act := server.NewSetAction(server.SetPayload(set))
			return svc.Servers.NewWriter(tx).Apply(ctx, key, act)
		},
	}
}

var _ = bustestutil.DescribeDeviceEdits(
	openDevices,
	patch.Set{Path: []string{"address", "port"}, Value: 503},
)

var _ = bustestutil.DescribePoints(openDevices, server.ResourceID)

var _ = bustestutil.DescribeSlots(openDevices)
