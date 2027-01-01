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
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/common/hardware"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	. "github.com/synnaxlabs/synnax/pkg/service/imex/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/ni/device"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/x/defaults"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Imports", func() {
	open := func(ctx SpecContext) Devices {
		GinkgoHelper()
		env := racktestutil.OpenServices(ctx)
		svc := MustOpen(device.OpenService(ctx, hardware.Config{
			DB: env.DB, Status: env.Status,
		}))
		tx := DeferClose(env.DB.OpenTx())
		d := defaults.Fill(device.Device{
			Rack:         env.Rack.EmbeddedKey,
			Name:         "Fridge",
			Serial:       new("01A2B3C4"),
			ResourceName: "PXI1Slot2",
			Model:        "PXI-6255",
		})
		Expect(svc.NewWriter(tx).Create(ctx, &d)).To(Succeed())
		return Devices{
			Tx:      tx,
			Service: svc,
			Stored:  d.ResourceID(),
			Rack:    env.Rack.EmbeddedKey.ResourceID(),
		}
	}

	ItImportsFoundDevices(open)

	It("Should keep the handle under a new name", func(ctx SpecContext) {
		d := open(ctx)
		svc, ok := d.Service.(*device.Service)
		Expect(ok).To(BeTrue())
		stored := MustSucceed(svc.Export(ctx, d.Tx, d.Stored))
		env := WireRoundTrip(stored)
		env.Name = "Cryostat"
		write := MustSucceed(svc.Decode(ctx, MustSucceed(env.Keep(stored, nil, nil))))
		Expect(write(ctx, d.Tx, imex.ImportOptions{Tree: true, Record: &d.Stored})).
			To(Equal(d.Stored))
		var got device.Device
		Expect(svc.NewRetrieve().Entry(&got).Exec(ctx, d.Tx)).To(Succeed())
		Expect(got).To(SatisfyAll(
			HaveField("Name", "Cryostat"), HaveField("Handle", "fridge"),
		))
	})
})
