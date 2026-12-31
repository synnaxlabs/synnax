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
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/common/hardware"
	"github.com/synnaxlabs/synnax/pkg/service/ni/chassis"
	"github.com/synnaxlabs/synnax/pkg/service/ni/device"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Replace", func() {
	var (
		env       *racktestutil.Services
		svc       *device.Service
		tx        gorp.Tx
		old, next device.Device
	)
	BeforeEach(func(ctx SpecContext) {
		env = racktestutil.OpenServicesOn(ctx, db, node.Identity.HostKey)
		cfg := hardware.Config{DB: db, Status: env.Status}
		chassisSvc := MustOpen(chassis.OpenService(ctx, cfg))
		svc = MustOpen(device.OpenService(ctx, cfg))
		tx = DeferClose(db.OpenTx())
		cage := chassis.Chassis{
			Rack:         env.Rack.EmbeddedKey,
			Name:         "cDAQ-9178",
			ResourceName: uuid.New().String(),
			Model:        "cDAQ-9178",
		}
		Expect(chassisSvc.NewWriter(tx).Create(ctx, &cage)).To(Succeed())
		old = device.Device{
			Rack:         env.Rack.EmbeddedKey,
			Name:         "Pressures",
			Serial:       new("01A2"),
			ResourceName: uuid.New().String(),
			Alias:        "Dev1",
			Model:        "NI 9205",
			Identifier:   new("pressures"),
			Hardware:     &device.Hardware{},
		}
		next = device.Device{
			Rack:         env.Rack.EmbeddedKey,
			Name:         "NI 9205",
			Serial:       new("03B4"),
			ResourceName: uuid.New().String(),
			Alias:        "cDAQ1Mod3",
			Model:        "NI 9205",
			Chassis:      &cage.Key,
		}
	})
	create := func(ctx context.Context) {
		GinkgoHelper()
		w := svc.NewWriter(tx)
		Expect(w.Create(ctx, &old)).To(Succeed())
		Expect(w.Create(ctx, &next)).To(Succeed())
	}
	retrieve := func(ctx context.Context) []device.Device {
		GinkgoHelper()
		var devices []device.Device
		Expect(svc.NewRetrieve().
			Where(device.MatchKeys(old.Key, next.Key)).
			Entries(&devices).
			Exec(ctx, tx)).To(Or(Succeed(), MatchError(query.ErrNotFound)))
		return devices
	}

	It("Should give the device the hardware of the replacement and delete it", func(
		ctx SpecContext,
	) {
		create(ctx)
		Expect(svc.NewWriter(tx).Replace(ctx, old.Key, next.Key)).To(Succeed())
		want := old
		want.Serial = next.Serial
		want.ResourceName = next.ResourceName
		want.Alias = next.Alias
		want.Chassis = next.Chassis
		Expect(retrieve(ctx)).To(Equal([]device.Device{want}))
	})

	It("Should clear the serial number and chassis that the replacement lacks", func(
		ctx SpecContext,
	) {
		old.Chassis, next.Chassis, next.Serial = next.Chassis, nil, nil
		create(ctx)
		Expect(svc.NewWriter(tx).Replace(ctx, old.Key, next.Key)).To(Succeed())
		devices := retrieve(ctx)
		Expect(devices).To(HaveLen(1))
		Expect(devices[0].Serial).To(BeNil())
		Expect(devices[0].Chassis).To(BeNil())
	})

	It("Should give the device the model and the ports of the replacement", func(
		ctx SpecContext,
	) {
		next.Model = "NI 9201"
		next.Hardware = &device.Hardware{
			AnalogInputs: []device.AnalogInputPort{{Port: 0}},
		}
		create(ctx)
		Expect(svc.NewWriter(tx).Replace(ctx, old.Key, next.Key)).To(Succeed())
		devices := retrieve(ctx)
		Expect(devices).To(HaveLen(1))
		Expect(devices[0].Model).To(Equal("NI 9201"))
		Expect(devices[0].Hardware.AnalogInputs).To(HaveLen(1))
	})

	DescribeTable("Should keep the ports only when the replacement has the same model",
		func(ctx SpecContext, model string, matcher OmegaMatcher) {
			next.Model = model
			create(ctx)
			Expect(svc.NewWriter(tx).Replace(ctx, old.Key, next.Key)).To(Succeed())
			Expect(retrieve(ctx)).To(HaveExactElements(HaveField("Hardware", matcher)))
		},
		Entry("the same model", "NI 9205", Not(BeNil())),
		Entry("another model", "NI 9201", BeNil()),
	)

	It("Should refuse a replacement on another rack and change nothing", func(
		ctx SpecContext,
	) {
		other := rack.Rack{Name: "Other"}
		Expect(env.Rack.NewWriter(tx).Create(ctx, &other)).To(Succeed())
		next.Rack, next.Chassis = other.Key, nil
		create(ctx)
		Expect(svc.NewWriter(tx).Replace(ctx, old.Key, next.Key)).To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring(
				"NI 9205 must be on the same rack as Pressures",
			)),
		))
		Expect(retrieve(ctx)).To(ConsistOf(old, next))
	})

	It("Should refuse to replace a device with itself", func(ctx SpecContext) {
		create(ctx)
		Expect(svc.NewWriter(tx).Replace(ctx, old.Key, old.Key)).To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("must be another device")),
		))
		Expect(retrieve(ctx)).To(ConsistOf(old, next))
	})

	DescribeTable("Should return a not found error for a device that does not exist",
		func(ctx SpecContext, keys func() (device.Key, device.Key)) {
			create(ctx)
			key, replacement := keys()
			Expect(svc.NewWriter(tx).Replace(ctx, key, replacement)).
				To(MatchError(query.ErrNotFound))
			Expect(retrieve(ctx)).To(ConsistOf(old, next))
		},
		Entry("the device", func() (device.Key, device.Key) {
			return uuid.New(), next.Key
		}),
		Entry("the replacement", func() (device.Key, device.Key) {
			return old.Key, uuid.New()
		}),
	)
})
