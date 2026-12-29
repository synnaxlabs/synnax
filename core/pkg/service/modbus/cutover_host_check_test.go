// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package modbus_test

import (
	"strings"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/role"
	svcchannel "github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	"github.com/synnaxlabs/synnax/pkg/service/modbus"
	"github.com/synnaxlabs/synnax/pkg/service/modbus/server"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/scale"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

var _ = Describe("Check: the host of a v0.62.1 Modbus device", func() {
	// upgrade opens the service on a store with a device at host. It returns the
	// servers of the device and the text of its statuses.
	upgrade := func(ctx SpecContext, host string) ([]server.Server, string) {
		GinkgoHelper()
		db := DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		statuses := MustOpen(status.OpenService(ctx, status.ServiceConfig{DB: db}))
		roles := MustOpen(role.OpenService(ctx, role.ServiceConfig{DB: db}))
		racks := MustOpen(rack.OpenService(ctx, rack.ServiceConfig{
			DB:      db,
			HostKey: 1,
			Status:  statuses,
			DriverRole: MustSucceed(
				racktestutil.CreateDriverRole(ctx, db, roles),
			),
			HealthCheckInterval: telem.Hour,
		}))
		channels := MustOpen(svcchannel.OpenService(ctx, svcchannel.ServiceConfig{
			Channel: node.Channel,
			TS:      node.Storage.TS,
			DB:      db,
			HostKey: node.Identity.HostKey,
			Status:  statuses,
			Group:   channeltestutil.OpenGroups(ctx, db),
			Framer:  node.Framer,
		}))
		devices := MustOpen(device.OpenService(ctx, device.ServiceConfig{
			DB:     db,
			Status: statuses,
		}))
		dev := device.Device{
			Key:      uuid.New().String(),
			Rack:     racks.EmbeddedKey,
			Location: host + ":502",
			Make:     "Modbus",
			Model:    "Modbus",
			Name:     "Pump PLC",
			Properties: map[string]any{
				"connection": map[string]any{"host": host, "port": 502},
			},
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return gorp.WrapWriter[device.Key, *device.Device](tx).Set(ctx, &dev)
		})).To(Succeed())
		svc := MustOpen(modbus.OpenService(ctx, modbus.ServiceConfig{
			DB:      db,
			Status:  statuses,
			Legacy:  devices,
			Channel: channels,
			Scale:   MustOpen(scale.OpenService(ctx, scale.ServiceConfig{DB: db})),
		}))
		var (
			moved []server.Server
			all   []status.Status[any]
			text  strings.Builder
		)
		Expect(svc.Servers.NewRetrieve().Entries(&moved).Exec(ctx, db)).To(Succeed())
		Expect(statuses.NewRetrieve[any]().Entries(&all).Exec(ctx, db)).To(Succeed())
		for _, s := range all {
			text.WriteString(s.Message + ": " + s.Description + "\n")
		}
		return moved, text.String()
	}

	// The Driver of v0.62.1 gave the host to getaddrinfo, which takes each of these.
	DescribeTable("Should keep a host that getaddrinfo takes",
		func(ctx SpecContext, host, want string) {
			moved, _ := upgrade(ctx, host)
			Expect(moved).To(HaveLen(1))
			tcp := variant[server.TCPConnection](moved[0].Connection.Variant)
			Expect(tcp.Address.Host).To(BeEquivalentTo(want))
		},
		Entry("a plain address", "192.168.1.5", "192.168.1.5"),
		Entry("an address with leading zeros", "192.168.001.005", "192.168.1.5"),
		Entry("a name with an underscore", "pump_plc", "pump_plc"),
		Entry("a name with a final dot", "plc.local.", "plc.local."),
		Entry("a link-local address with a zone", "fe80::1%eth0", "fe80::1%eth0"),
	)

	// Linux reads 010 as 8 and macOS reads it as 10, so no one address is right.
	DescribeTable("Should drop a host that can mean two addresses",
		func(ctx SpecContext, host string) {
			moved, text := upgrade(ctx, host)
			Expect(moved).To(BeEmpty())
			Expect(text).To(ContainSubstring("Deleted device"))
			Expect(text).To(ContainSubstring("starts with a zero"))
		},
		Entry("an octal last part", "192.168.1.010"),
		Entry("an octal first part", "010.0.0.5"),
		Entry("a part with no octal reading", "192.168.1.08"),
	)
})
