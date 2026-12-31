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
	"fmt"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

var _ = Describe("Renames", func() {
	server := func(key string) resource.ID {
		return resource.ID{Type: resource.TypeModbusServer, Key: key}
	}

	Describe("Add", func() {
		It("Should add only a record whose name changed", func() {
			var renames device.Renames
			renames.Add(server("1"), "PLC", "PLC")
			renames.Add(server("2"), "PLC", "PLC (1)")
			Expect(renames).To(Equal(device.Renames{
				group.Rename{ID: server("2"), From: "PLC", To: "PLC (1)"},
			}))
		})
	})

	Describe("Report", func() {
		// report returns the statuses that the report of count renames sends.
		report := func(ctx SpecContext, count int) []status.Status[any] {
			GinkgoHelper()
			rdb := DeferClose(gorp.Wrap(memkv.New()))
			StartRun(rdb.Run)
			statuses := MustOpen(status.OpenService(
				ctx, status.ServiceConfig{DB: rdb},
			))
			var renames device.Renames
			for i := range count {
				renames.Add(server("1"), "PLC", fmt.Sprintf("PLC (%d)", i+1))
			}
			Expect(rdb.WithTx(ctx, func(tx gorp.Tx) error {
				return renames.Report(ctx, tx, alamos.Instrumentation{}, statuses)
			})).To(Succeed())
			var sent []status.Status[any]
			Expect(statuses.NewRetrieve[any]().Entries(&sent).Exec(ctx, rdb)).
				To(Succeed())
			return sent
		}

		It("Should send no status with no renames", func(ctx SpecContext) {
			Expect(report(ctx, 0)).To(BeEmpty())
		})

		It("Should list each rename in one warning", func(ctx SpecContext) {
			Expect(report(ctx, 2)).To(ConsistOf(SatisfyAll(
				HaveField("Variant", status.VariantWarning),
				HaveField("Message", "Renamed records with taken names"),
				HaveField("Description", HaveSuffix(
					"\n- Modbus server `PLC` is now `PLC (1)`"+
						"\n- Modbus server `PLC` is now `PLC (2)`",
				)),
			)))
		})

		It("Should list the first 100 renames and count the rest", func(
			ctx SpecContext,
		) {
			sent := report(ctx, 103)
			Expect(sent).To(HaveLen(1))
			Expect(strings.Count(sent[0].Description, "\n- ")).To(Equal(100))
			Expect(sent[0].Description).
				To(HaveSuffix("The log of the Core lists 3 more."))
		})
	})
})
