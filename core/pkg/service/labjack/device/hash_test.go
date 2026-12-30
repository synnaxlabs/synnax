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
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/common/hardware"
	"github.com/synnaxlabs/synnax/pkg/service/labjack/device"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/x/content"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Hash", func() {
	var (
		svc *device.Service
		tx  gorp.Tx
		d   device.Device
	)
	BeforeEach(func(ctx SpecContext) {
		env := racktestutil.OpenServicesOn(ctx, db, node.Identity.HostKey)
		svc = MustOpen(device.OpenService(ctx, hardware.Config{
			DB:     db,
			Status: env.Status,
		}))
		tx = DeferClose(db.OpenTx())
		d = device.Device{
			Rack:       env.Rack.EmbeddedKey,
			Name:       "DAQ left",
			Serial:     101,
			Connection: device.ConnectionUSB,
			Model:      device.ModelT7,
		}
		Expect(svc.NewWriter(tx).Create(ctx, &d)).To(Succeed())
	})
	sum := func(ctx SpecContext, key device.Key) string {
		GinkgoHelper()
		h := content.NewHash()
		Expect(svc.Hash(ctx, tx, &h, key)).To(Succeed())
		return h.Sum()
	}
	set := func(ctx SpecContext, field string, value any) {
		GinkgoHelper()
		Expect(svc.NewWriter(tx).Apply(ctx, d.Key, device.NewSetAction(
			device.SetPayload{Path: []string{field}, Value: value},
		))).To(Succeed())
	}

	It("Should change with the serial number", func(ctx SpecContext) {
		before := sum(ctx, d.Key)
		set(ctx, "serial", 202)
		Expect(sum(ctx, d.Key)).ToNot(Equal(before))
	})

	DescribeTable("Should keep the hash when a task does not read the field",
		func(ctx SpecContext, field string, value any) {
			before := sum(ctx, d.Key)
			set(ctx, field, value)
			Expect(sum(ctx, d.Key)).To(Equal(before))
		},
		Entry("When the name changes", "name", "DAQ right"),
		Entry("When the connection changes", "connection", device.ConnectionEthernet),
	)

	It("Should hash a device that does not exist as absent", func(ctx SpecContext) {
		missing := uuid.New()
		Expect(sum(ctx, missing)).To(Equal(sum(ctx, missing)))
		Expect(sum(ctx, missing)).ToNot(Equal(sum(ctx, d.Key)))
	})

	It("Should name the table that it reads", func() {
		Expect(device.HashedTables()).To(ConsistOf("labjack_device"))
	})
})
