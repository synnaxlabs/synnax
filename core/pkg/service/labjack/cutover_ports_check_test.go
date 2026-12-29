// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package labjack_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/labjack"
	"github.com/synnaxlabs/synnax/pkg/service/labjack/device"
	legacy "github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/scale"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// The Console of v0.62.1 stored the port of a task in the device before the Driver
// checked it, also a port that the model does not have.
var _ = DescribeTable(
	"Check: the move keeps a LabJack device with a port of another model",
	func(ctx SpecContext, model, kind, port string) {
		node := testutil.NewNode(ctx)
		env := racktestutil.OpenServicesOn(ctx, node.DB, node.Identity.HostKey)
		channels := channeltestutil.OpenService(ctx, node, env.Status, env.Group)
		devices := MustOpen(legacy.OpenService(ctx, legacy.ServiceConfig{
			DB:     node.DB,
			Status: env.Status,
		}))
		chs := make([]channel.Channel, 2)
		for i := range chs {
			chs[i] = channel.Channel{
				Name:     channeltestutil.UniqueChannelName(),
				DataType: telem.Float64T,
				Virtual:  true,
			}
		}
		props := map[string]any{}
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			if err := channels.NewWriter(tx).CreateMany(ctx, &chs); err != nil {
				return err
			}
			ports := map[string]map[string]channel.Key{"AI": {}, "DI": {}}
			ports["AI"]["AIN0"] = chs[0].Key()
			ports[kind][port] = chs[1].Key()
			for k, v := range ports {
				props[k] = map[string]any{"channels": v}
			}
			return gorp.WrapWriter[legacy.Key, *legacy.Device](
				tx,
			).Set(ctx, &legacy.Device{
				Key:        "470010001",
				Rack:       env.Rack.EmbeddedKey,
				Make:       "LabJack",
				Model:      model,
				Location:   "LJM_ctUSB",
				Name:       "Stand",
				Properties: props,
			})
		})).To(Succeed())
		svc := MustOpen(labjack.OpenService(ctx, labjack.ServiceConfig{
			DB:      node.DB,
			Status:  env.Status,
			Legacy:  devices,
			Channel: channels,
			Scale:   MustOpen(scale.OpenService(ctx, scale.ServiceConfig{DB: node.DB})),
		}))
		var moved []device.Device
		Expect(
			svc.Devices.NewRetrieve().Entries(&moved).Exec(ctx, node.DB),
		).To(Succeed())
		Expect(moved).To(HaveLen(1))
		ports := device.PortChannels(moved[0].Ports.Variant)
		Expect(ports).To(ContainElement(HaveField("Port", "AIN0")))
		Expect(ports).ToNot(ContainElement(HaveField("Port", port)))
	},
	Entry("DIO0 on a T4", "LJM_dtT4", "DI", "DIO0"),
	Entry("AIN20 on a T4", "LJM_dtT4", "AI", "AIN20"),
	Entry("DIO21 on a T8", "LJM_dtT8", "DI", "DIO21"),
)
