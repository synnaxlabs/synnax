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
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/labjack/device"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Retrieve", func() {
	var (
		retrieveDB *gorp.DB
		svc        *device.Service
		breaker    device.Device
	)
	BeforeEach(func(ctx SpecContext) {
		env := racktestutil.OpenServices(ctx)
		retrieveDB = env.DB
		svc = MustOpen(device.OpenService(ctx, device.ServiceConfig{
			DB:     retrieveDB,
			Status: env.Status,
		}))
		var serial uint32
		created := lo.Map([]string{"Valve", "amber", "Breaker"}, func(
			name string,
			_ int,
		) device.Device {
			serial++
			return device.Device{
				Key:        uuid.New(),
				Rack:       env.Rack.EmbeddedKey,
				Name:       name,
				Serial:     serial,
				Connection: device.ConnectionUSB,
				Model:      device.ModelT7,
				Ports:      device.Ports{Variant: device.T7Ports{}},
			}
		})
		Expect(retrieveDB.WithTx(ctx, func(tx gorp.Tx) error {
			return gorp.NewCreate[device.Key, device.Device]().
				Entries(&created).
				Exec(ctx, tx)
		})).To(Succeed())
		breaker = created[2]
	})
	names := func(ctx SpecContext, q device.Retrieve) []string {
		GinkgoHelper()
		var res []device.Device
		Expect(q.Entries(&res).Exec(ctx, retrieveDB)).To(Succeed())
		return lo.Map(res, func(d device.Device, _ int) string { return d.Name })
	}

	DescribeTable(
		"Should walk the devices by name, ignoring case",
		func(ctx SpecContext, dir gorp.Direction, expected []string) {
			q := svc.NewRetrieve().OrderBy(device.OrderByName(dir))
			Expect(names(ctx, q)).To(Equal(expected))
		},
		Entry("ascending", gorp.DirectionAsc, []string{"amber", "Breaker", "Valve"}),
		Entry("descending", gorp.DirectionDesc, []string{"Valve", "Breaker", "amber"}),
	)

	DescribeTable(
		"Should start strictly past the name and key",
		func(ctx SpecContext, dir gorp.Direction, expected []string) {
			o := device.OrderByNameAfter(dir, breaker.Name, breaker.Key)
			Expect(names(ctx, svc.NewRetrieve().OrderBy(o))).To(Equal(expected))
		},
		Entry("ascending", gorp.DirectionAsc, []string{"Valve"}),
		Entry("descending", gorp.DirectionDesc, []string{"amber"}),
	)
})
