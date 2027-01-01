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
	"github.com/synnaxlabs/synnax/pkg/service/labjack/device"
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
		svc = MustOpen(device.OpenService(ctx, hardware.Config{
			DB:     db,
			Status: env.Status,
		}))
		tx = DeferClose(db.OpenTx())
		old = device.Device{
			Rack:       env.Rack.EmbeddedKey,
			Name:       "DAQ left",
			Serial:     101,
			Connection: device.ConnectionUSB,
			Model:      device.ModelT7,
			Identifier: "daq_left",
		}
		next = device.Device{
			Rack:       env.Rack.EmbeddedKey,
			Name:       "T7 202",
			Serial:     202,
			Connection: device.ConnectionEthernet,
			Model:      device.ModelT7,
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
		want.Serial, want.Connection = next.Serial, next.Connection
		Expect(retrieve(ctx)).To(Equal([]device.Device{want}))
	})

	It("Should refuse a replacement on another rack and change nothing", func(
		ctx SpecContext,
	) {
		other := rack.Rack{Name: "Other"}
		Expect(env.Rack.NewWriter(tx).Create(ctx, &other)).To(Succeed())
		next.Rack = other.Key
		create(ctx)
		Expect(svc.NewWriter(tx).Replace(ctx, old.Key, next.Key)).To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring(
				"T7 202 must be on the same rack as DAQ left",
			)),
		))
		Expect(retrieve(ctx)).To(ConsistOf(old, next))
	})

	It("Should give the device the model of the replacement", func(ctx SpecContext) {
		next.Model = device.ModelT4
		create(ctx)
		Expect(svc.NewWriter(tx).Replace(ctx, old.Key, next.Key)).To(Succeed())
		Expect(retrieve(ctx)).To(HaveExactElements(SatisfyAll(
			HaveField("Key", old.Key), HaveField("Model", device.ModelT4),
		)))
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
