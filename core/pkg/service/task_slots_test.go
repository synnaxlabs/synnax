// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package service_test

import (
	"github.com/google/uuid"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/ethercat/master"
	"github.com/synnaxlabs/synnax/pkg/service/ethercat/slave"
	"github.com/synnaxlabs/synnax/pkg/service/logix/controller"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/rtsp/camera"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	svclayer "github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/net"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Task entries that are not ready", Ordered, ContinueOnFailure, func() {
	var (
		layer *service.Layer
		db    *gorp.DB
		// The records that name the channels of the tasks.
		slaveKey, controllerKey, cameraKey string
	)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		node := testutil.NewNode(ctx)
		db = node.DB
		layer = MustOpenContext(svclayer.Open(ctx, node))
		stand := rack.Rack{Name: "Stand", Integrations: []rack.Integration{
			rack.IntegrationNI, rack.IntegrationEtherCAT, rack.IntegrationLogix,
			rack.IntegrationRTSP,
		}}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Rack.NewWriter(tx).Create(ctx, &stand)
		})).To(Succeed())
		plc := controller.Controller{
			Rack:    stand.Key,
			Name:    "Press",
			Address: net.Address{Host: "localhost"},
			Path:    "1,0",
		}
		drive := slave.Slave{
			Rack: stand.Key, Name: "Drive", Serial: 7, VendorID: 2,
			Identifier: "drive",
		}
		bus := master.Master{
			Rack: stand.Key, Name: "Bus", Interface: "eth0",
		}
		cam := camera.Camera{Rack: stand.Key, Name: "Pad"}
		cam.SetDefaults()
		cam.Address.Host, cam.Address.Port = "127.0.0.1", new(uint16(554))
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			if err := layer.Logix.Controllers.NewWriter(tx).
				Create(ctx, &plc); err != nil {
				return err
			}
			if err := layer.EtherCAT.Masters.NewWriter(tx).
				Create(ctx, &bus); err != nil {
				return err
			}
			drive.Master = bus.Key
			if err := layer.EtherCAT.Slaves.NewWriter(tx).
				Create(ctx, &drive); err != nil {
				return err
			}
			return layer.RTSP.Cameras.NewWriter(tx).Create(ctx, &cam)
		})).To(Succeed())
		slaveKey, controllerKey = drive.Key.String(), plc.Key.String()
		cameraKey = cam.Key.String()
	})

	deploy := func(ctx SpecContext, taskType string, cfg msgpack.EncodedJSON) error {
		return db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.TaskProvision.NewWriter(tx).Create(ctx, &task.Task{
				Name: uuid.New().String(), Type: taskType, Config: cfg,
			})
		})
	}

	list := func(entry map[string]any) msgpack.EncodedJSON {
		entry["key"] = "a"
		return msgpack.EncodedJSON{"channels": []any{entry}}
	}

	// Each config has one entry, which holds held at field.
	DescribeTable("Should refuse the deploy of an enabled one",
		func(
			ctx SpecContext,
			taskType, field string,
			dataType telem.DataType,
			config func() msgpack.EncodedJSON,
			message string,
		) {
			refused := SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(message)),
			)
			Expect(deploy(ctx, taskType, config())).To(refused)
			By("Holding a channel that fits")
			ch := channel.Channel{
				Name: channeltestutil.UniqueChannelName(), DataType: dataType,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return layer.Channel.NewWriter(tx).Create(ctx, &ch)
			})).To(Succeed())
			held := config()
			if channels, ok := held["channels"].([]any); ok {
				entry, ok := channels[0].(map[string]any)
				Expect(ok).To(BeTrue())
				entry[field] = ch.Key()
			} else {
				held[field] = ch.Key()
			}
			Expect(deploy(ctx, taskType, held)).To(refused)
		},
		Entry("an NI input with no device", "ni_digital_read", "channel", telem.Uint8T,
			func() msgpack.EncodedJSON { return list(map[string]any{"line": 1}) },
			"config.channels.0.device: choose a device"),
		Entry("an NI output with no device", "ni_digital_write", "cmd_channel",
			telem.Uint8T,
			func() msgpack.EncodedJSON { return list(map[string]any{"line": 1}) },
			"config.channels.0.device: choose a device"),
		Entry("an EtherCAT input with no slave", "ethercat_read", "channel",
			telem.Int16T,
			func() msgpack.EncodedJSON {
				return list(map[string]any{
					"type": "entry", "index": 0x6000, "data_type": "int16",
				})
			},
			"config.channels.0.device: choose a slave"),
		Entry("an EtherCAT output with no PDO entry", "ethercat_write", "cmd_channel",
			telem.Int16T,
			func() msgpack.EncodedJSON {
				return list(map[string]any{"type": "entry", "device": slaveKey})
			},
			"config.channels.0.index: choose a PDO entry"),
		Entry("a Logix input with no tag", "logix_read", "channel", telem.Float32T,
			func() msgpack.EncodedJSON {
				cfg := list(map[string]any{})
				cfg["device"] = controllerKey
				return cfg
			},
			"config.channels.0.tag: choose a tag"),
		Entry("a Logix output with no tag", "logix_write", "cmd_channel",
			telem.Float32T,
			func() msgpack.EncodedJSON {
				cfg := list(map[string]any{})
				cfg["device"] = controllerKey
				return cfg
			},
			"config.channels.0.tag: choose a tag"),
		Entry("a camera with no path", "rtsp_read", "channel", telem.VideoT,
			func() msgpack.EncodedJSON {
				return msgpack.EncodedJSON{"device": cameraKey}
			},
			"config.path: enter the path of a stream"),
	)

	// The update from 0.62 clears the device of an entry when it drops that device, and
	// an import leaves it out on a Core that has no such device.
	DescribeTable("Should deploy a disabled one with no device and create no channel",
		func(ctx SpecContext, taskType string, entry map[string]any) {
			entry["device"], entry["disabled"] = nil, true
			t := task.Task{
				Name: uuid.New().String(), Type: taskType, Config: list(entry),
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				if err := layer.TaskProvision.NewWriter(tx).
					Create(ctx, &t); err != nil {
					return err
				}
				slots := MustSucceed(layer.TaskProvision.Plan(ctx, tx, t))
				Expect(slots).To(HaveLen(2))
				for _, s := range slots {
					Expect(s.Channel).To(BeZero())
					Expect(s.Slot.Name).To(BeEmpty())
					Expect(s.Slot.DataType).To(BeNil())
				}
				return nil
			})).To(Succeed())
		},
		Entry("an NI input that saves raw readings", "ni_analog_read", map[string]any{
			"type": "ai_voltage", "raw": map[string]any{"channel": 0},
		}),
		Entry("an NI output", "ni_digital_write", map[string]any{"line": 1}),
		Entry("an EtherCAT input that saves raw readings", "ethercat_read",
			map[string]any{
				"type": "entry", "index": 0x6000, "data_type": "int16",
				"raw": map[string]any{"channel": 0},
			},
		),
		Entry("an EtherCAT output", "ethercat_write", map[string]any{
			"type": "entry", "index": 0x7000, "data_type": "int16",
		}),
	)
})
