// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package hardware_test

import (
	"slices"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/common/hardware"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/x/net"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

var _ = Describe("Handles", func() {
	DescribeTable("ScannedName", func(name, expected string) {
		Expect(hardware.ScannedName(name)).To(Equal(expected))
	},
		Entry("Should drop the number of a taken name", "T7-1234 (1)", "T7-1234"),
		Entry("Should keep a name with no number", "T7-1234", "T7-1234"),
		Entry("Should keep other text in parentheses", "Pump (spare)", "Pump (spare)"),
		Entry("Should keep a number inside a name", "Pump (1) B", "Pump (1) B"),
	)

	Describe("HandleSource", func() {
		var tx gorp.Tx
		BeforeEach(func() {
			db := DeferClose(gorp.Wrap(memkv.New()))
			StartRun(db.Run)
			tx = DeferClose(db.OpenTx())
		})

		It("Should add the name of the rack for a taken handle", func(
			ctx SpecContext,
		) {
			w := gorp.WrapWriter[rack.Key, *rack.Rack](tx)
			Expect(w.Set(ctx, &rack.Rack{Key: 65537, Name: "Stand B PC"})).
				To(Succeed())
			Expect(hardware.HandleSource(ctx, tx, 65537, "cDAQ1")).
				To(Equal(group.HandleSource{Text: "cDAQ1", IfTaken: "Stand B PC"}))
		})

		It("Should hold only the text when the rack does not exist", func(
			ctx SpecContext,
		) {
			Expect(hardware.HandleSource(ctx, tx, 65537, "cDAQ1")).
				To(Equal(group.HandleSource{Text: "cDAQ1"}))
		})
	})

	DescribeTable("AddressText", func(a net.Address, expected string) {
		Expect(hardware.AddressText(a)).To(Equal(expected))
	},
		Entry("Should be the host", net.Address{Host: "plc"}, "plc"),
		Entry(
			"Should order ports by their number",
			net.Address{Host: "plc", Port: new(uint16(502))}, "plc:00502",
		),
	)

	Describe("HandleOrder", func() {
		It("Should order by the number of the rack, then by place", func() {
			ordered := []string{
				hardware.HandleOrder(2, "b"),
				hardware.HandleOrder(10, "a"),
				hardware.HandleOrder(10, "b"),
			}
			Expect(slices.IsSorted(ordered)).To(BeTrue())
		})
	})
})
