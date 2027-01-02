// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package serial_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/bus"
	bustestutil "github.com/synnaxlabs/synnax/pkg/service/bus/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/serial"
	"github.com/synnaxlabs/synnax/pkg/service/serial/port"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	tasktestutil "github.com/synnaxlabs/synnax/pkg/service/task/testutil"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/patch"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = bustestutil.DescribeService(
	"serial",
	func() bustestutil.Services { return services },
	func(
		ctx context.Context,
		s bustestutil.Services,
	) *bus.Service[serial.ReadConfig, serial.WriteConfig, *serial.ReadConfig, *serial.WriteConfig] {
		return MustOpen(serial.OpenService(ctx, serial.ServiceConfig{
			DB:      s.DB,
			Channel: s.Channel,
			ICD:     s.ICD,
			Status:  s.Status,
		})).Service
	},
)

var _ = Describe("Service", func() {
	It("Should store the configs of serial read, write, and scan tasks", func(
		ctx SpecContext,
	) {
		svc := MustOpen(serial.OpenService(ctx, serial.ServiceConfig{
			DB:      services.DB,
			Channel: services.Channel,
			ICD:     services.ICD,
			Status:  services.Status,
		}))
		Expect(svc.Read.Type()).To(Equal("serial_read"))
		Expect(svc.Write.Type()).To(Equal("serial_write"))
		Expect(svc.Scan.Type()).To(Equal("serial_scan"))
		Expect(svc.Stores()).To(HaveExactElements(svc.Read, svc.Write, svc.Scan))
	})

	It("Should name a new channel after the port, the entry, and the field", func(
		ctx SpecContext,
	) {
		devices := openDevices(ctx)
		tasks := MustOpen(tasktestutil.OpenTasks(ctx, tasktestutil.TasksConfig{
			DB:     services.DB,
			Status: services.Status,
			Rack:   services.Rack,
			Stores: devices.Stores,
		}))
		weight := icd.UnsignedBinaryField{
			Key:       uuid.New(),
			Name:      "weight",
			Scale:     1,
			BitLength: 8,
			ByteOrder: icd.ByteOrderLittleEndian,
		}
		reading := icd.Message{
			Key:  uuid.New(),
			Name: "Reading",
			Payload: icd.Payload{Variant: icd.BinaryPayload{
				Fields: []icd.BinaryField{{Variant: weight}},
			}},
		}
		ic := icd.ICD{Name: uuid.New().String(), Messages: []icd.Message{reading}}
		key := uuid.New()
		Expect(services.DB.WithTx(ctx, func(tx gorp.Tx) error {
			if err := services.ICD.NewWriter(tx).Create(ctx, &ic); err != nil {
				return err
			}
			return devices.Create(ctx, tx, key, services.Rack.EmbeddedKey)
		})).To(Succeed())
		read := devices.Stores[0]
		task := MustSucceed(tasks.Create(ctx, read, msgpack.EncodedJSON{
			"device": key,
			// A read that a task does not skip needs a framing.
			"entries": []any{map[string]any{
				"icd":      ic.Key,
				"disabled": true,
				"messages": []any{map[string]any{
					"message":  reading.Key,
					"bindings": []any{map[string]any{"field": weight.Key}},
				}},
			}},
		}))
		Expect(read.Slots(ctx, services.DB, task)).To(HaveExactElements(
			HaveField("Default", channel.EscapeName("Scale "+key.String())+"_1_weight"),
		))
	})
})

// openDevices opens a service on the services of the suite. Its read store comes first,
// then its write store.
func openDevices(ctx context.Context) bustestutil.Devices {
	GinkgoHelper()
	svc := MustOpen(serial.OpenService(ctx, serial.ServiceConfig{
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
			d := port.Port{
				Key:  key,
				Rack: rack,
				Name: "Scale " + key.String(),
				Path: "/dev/ttyUSB0",
			}
			d.Line.SetDefaults()
			return svc.Ports.NewWriter(tx).Create(ctx, &d)
		},
		Set: func(
			ctx context.Context,
			tx gorp.Tx,
			key uuid.UUID,
			set patch.Set,
		) error {
			act := port.NewSetAction(port.SetPayload(set))
			return svc.Ports.NewWriter(tx).Apply(ctx, key, act)
		},
	}
}

var _ = bustestutil.DescribeDeviceEdits(
	openDevices,
	patch.Set{Path: []string{"line", "baud_rate"}, Value: 115200},
)

var _ = bustestutil.DescribePoints(openDevices, port.ResourceID)

var _ = bustestutil.DescribeSlots(openDevices)
