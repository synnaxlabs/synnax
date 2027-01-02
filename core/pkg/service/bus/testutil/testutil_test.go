// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package testutil_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/bus"
	"github.com/synnaxlabs/synnax/pkg/service/bus/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/serial"
	"github.com/synnaxlabs/synnax/pkg/service/serial/port"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	"github.com/synnaxlabs/x/patch"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("OpenServices", func() {
	It("Should open each service on the node", func() {
		Expect(services.DB).ToNot(BeNil())
		Expect(services.Status).ToNot(BeNil())
		Expect(services.Channel).ToNot(BeNil())
		Expect(services.Enumeration).ToNot(BeNil())
		Expect(services.ICD).ToNot(BeNil())
		Expect(services.Rack).ToNot(BeNil())
	})
})

var _ = testutil.DescribeService(
	"serial",
	func() testutil.Services { return services },
	func(
		ctx context.Context,
		s testutil.Services,
	) *bus.Service[serial.ReadConfig, serial.WriteConfig, *serial.ReadConfig, *serial.WriteConfig] {
		return MustOpen(serial.OpenService(ctx, serial.ServiceConfig{
			DB:      s.DB,
			Channel: s.Channel,
			ICD:     s.ICD,
			Status:  s.Status,
		})).Service
	},
)

// openDevices opens a serial service on the services of the suite. Its read store comes
// first, then its write store.
func openDevices(ctx context.Context) testutil.Devices {
	GinkgoHelper()
	svc := MustOpen(serial.OpenService(ctx, serial.ServiceConfig{
		DB:      services.DB,
		Channel: services.Channel,
		ICD:     services.ICD,
		Status:  services.Status,
	}))
	return testutil.Devices{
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

var _ = testutil.DescribeDeviceEdits(
	openDevices,
	patch.Set{Path: []string{"line", "baud_rate"}, Value: 115200},
)

var _ = testutil.DescribePoints(openDevices, port.ResourceID)

var _ = testutil.DescribeSlots(openDevices)
