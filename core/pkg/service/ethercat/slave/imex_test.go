// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package slave_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/common/hardware"
	"github.com/synnaxlabs/synnax/pkg/service/ethercat/master"
	"github.com/synnaxlabs/synnax/pkg/service/ethercat/slave"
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
		svc := MustOpen(slave.OpenService(ctx, hardware.Config{
			DB: env.DB, Status: env.Status,
		}))
		masters := MustOpen(master.OpenService(ctx, hardware.Config{
			DB: env.DB, Status: env.Status,
		}))
		tx := DeferClose(env.DB.OpenTx())
		m := master.Master{
			Rack: env.Rack.EmbeddedKey, Name: "EtherCAT eth0", Interface: "eth0",
		}
		Expect(masters.NewWriter(tx).Create(ctx, &m)).To(Succeed())
		d := defaults.Fill(slave.Slave{
			Rack:        env.Rack.EmbeddedKey,
			Name:        "Fridge",
			Serial:      1001,
			VendorID:    2,
			ProductCode: 0x0C1E3052,
			Master:      m.Key,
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

	It("Should refuse every group", func(ctx SpecContext) {
		d := open(ctx)
		file := WireRoundTrip(MustSucceed(d.Service.Export(ctx, d.Tx, d.Stored)))
		write := MustSucceed(d.Service.Decode(ctx, file))
		Expect(write(ctx, d.Tx, imex.ImportOptions{
			Tree: true, Record: &d.Stored, Group: new(uuid.New()),
		})).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("a ethercat_slave cannot sit in a group")),
		))
	})
})
