// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package ni_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	legacy "github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	"github.com/synnaxlabs/synnax/pkg/service/ni"
	"github.com/synnaxlabs/synnax/pkg/service/ni/device"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/scale"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// The Console of v0.62.1 took each uint32 as a port, and stored the channel of the port
// in the device before the Driver checked it.
var _ = DescribeTable("Check: the move keeps an NI device with one port out of range",
	func(ctx SpecContext, kind, key string, pair bool) {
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
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			if err := channels.NewWriter(tx).CreateMany(ctx, &chs); err != nil {
				return err
			}
			var bad any = chs[1].Key()
			if pair {
				bad = map[string]any{"command": chs[1].Key(), "state": 0}
			}
			ports := map[string]map[string]any{
				"analog_input": {},
				kind:           {},
			}
			ports["analog_input"]["0"] = chs[0].Key()
			ports[kind][key] = bad
			props := map[string]any{"resource_name": "Dev1"}
			for k, v := range ports {
				props[k] = map[string]any{"channels": v}
			}
			return gorp.WrapWriter[legacy.Key, *legacy.Device](
				tx,
			).Set(ctx, &legacy.Device{
				Key:        "01BB4F2A",
				Rack:       env.Rack.EmbeddedKey,
				Make:       "NI",
				Model:      "NI 9205",
				Location:   "Dev1",
				Name:       "Stand",
				Properties: props,
			})
		})).To(Succeed())
		svc := MustOpen(ni.OpenService(ctx, ni.ServiceConfig{
			DB:      node.DB,
			Status:  env.Status,
			Legacy:  devices,
			Channel: channels,
			Scale: MustOpen(
				scale.OpenService(ctx, scale.ServiceConfig{DB: node.DB}),
			),
		}))
		var moved []device.Device
		Expect(
			svc.Devices.NewRetrieve().Entries(&moved).Exec(ctx, node.DB),
		).To(Succeed())
		Expect(moved).To(HaveLen(1))
		Expect(moved[0].AnalogInput.Channels).To(Equal(
			map[uint16]channel.Key{0: chs[0].Key()},
		))
	},
	Entry("an analog input", "analog_input", "70000", false),
	Entry("an analog output", "analog_output", "70000", true),
	Entry("a counter input", "counter_input", "70000", false),
	Entry("a digital input", "digital_input", "70000l0", false),
	Entry("a digital output", "digital_output", "70000l0", true),
)
