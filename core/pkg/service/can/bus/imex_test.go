// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package bus_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/can/bus"
	"github.com/synnaxlabs/synnax/pkg/service/common/hardware"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	. "github.com/synnaxlabs/synnax/pkg/service/imex/testutil"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/x/defaults"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Imports", func() {
	open := func(ctx SpecContext) Devices {
		GinkgoHelper()
		env := racktestutil.OpenServices(ctx)
		svc := MustOpen(bus.OpenService(ctx, hardware.Config{
			DB: env.DB, Status: env.Status,
		}))
		tx := DeferClose(env.DB.OpenTx())
		d := defaults.Fill(bus.Bus{
			Rack:    env.Rack.EmbeddedKey,
			Name:    "Fridge",
			Adapter: bus.Adapter{Variant: bus.SocketcanAdapter{Interface: "can0"}},
		})
		Expect(svc.NewWriter(tx).Create(ctx, &d)).To(Succeed())
		return Devices{
			Tx:      tx,
			Service: svc,
			Stored:  d.ResourceID(),
			Rack:    env.Rack.EmbeddedKey.ResourceID(),
		}
	}

	ItImportsDevices(open)

	It("Should refuse every group", func(ctx SpecContext) {
		d := open(ctx)
		file := WireRoundTrip(MustSucceed(d.Service.Export(ctx, d.Tx, d.Stored)))
		write := MustSucceed(d.Service.Decode(ctx, file))
		Expect(write(ctx, d.Tx, imex.ImportOptions{
			Tree: true, Record: &d.Stored, Group: new(uuid.New()),
		})).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("a can_bus cannot sit in a group")),
		))
	})
})
