// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package server_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/common/wiring"
	"github.com/synnaxlabs/synnax/pkg/service/opcua/server"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Wiring", func() {
	DescribeTable(
		"ReadPlace",
		func(node, field, expected string) {
			Expect(MustBeOK(server.ReadPlace(node, field))).To(Equal(expected))
		},
		Entry(
			"Should name a node",
			"nsu=urn:plc;s=Temp",
			"",
			"read of nsu=urn:plc;s=Temp",
		),
		Entry("Should name a field of a node",
			"nsu=urn:plc;s=Pump", "speed", "read of speed of nsu=urn:plc;s=Pump"),
		Entry("Should give two spellings of a node one name",
			"NSU=urn:plc;s=Temp", "", "read of nsu=urn:plc;s=Temp"),
	)

	Describe("WritePlace", func() {
		It("Should not give a write the name of a read", func() {
			write := MustBeOK(server.WritePlace("nsu=urn:plc;s=Valve"))
			Expect(write).To(Equal("write of nsu=urn:plc;s=Valve"))
			read := MustBeOK(server.ReadPlace("nsu=urn:plc;s=Valve", ""))
			Expect(write).ToNot(Equal(read))
		})
	})

	DescribeTable("Should name no place at a node that cannot be bound",
		func(node string) {
			_, ok := server.ReadPlace(node, "")
			Expect(ok).To(BeFalse())
			_, ok = server.WritePlace(node)
			Expect(ok).To(BeFalse())
		},
		Entry("an index of a namespace", "ns=2;s=Temp"),
		Entry("no identifier", "nsu=urn:plc"),
	)

	Describe("Places", func() {
		var e env
		BeforeEach(func(ctx SpecContext) { e = openEnv(ctx, db) })

		It("Should return the channel of each bound node", func(ctx SpecContext) {
			tx := DeferClose(db.OpenTx())
			s := server.Server{
				Rack:       e.racks.EmbeddedKey,
				Name:       "Glycol PLC",
				Connection: newConnection("opc.tcp://glycol:4840"),
				Reads: []server.Read{
					{Key: "1", Node: "nsu=urn:plc;s=Temp", Channel: 1},
					{Key: "2", Node: "nsu=urn:plc;s=Pump", Field: "speed", Channel: 2},
				},
				Writes: []server.Write{
					{Key: "3", Node: "nsu=urn:plc;s=Valve", Channel: 3},
				},
				Unresolved: []server.Unresolved{{Variant: server.ReadUnresolved{
					Read: server.Read{Key: "4", Node: "ns=2;s=Level", Channel: 4},
				}}},
			}
			Expect(e.svc.NewWriter(tx).Create(ctx, &s)).To(Succeed())
			Expect(e.svc.Places(ctx, tx, s.Key)).To(Equal(wiring.Places{
				"read of nsu=urn:plc;s=Temp":          []channel.Key{1},
				"read of speed of nsu=urn:plc;s=Pump": []channel.Key{2},
				"write of nsu=urn:plc;s=Valve":        []channel.Key{3},
			}))
		})

		It("Should return an error for a server that does not exist", func(
			ctx SpecContext,
		) {
			Expect(e.svc.Places(ctx, db, uuid.New())).Error().
				To(MatchError(query.ErrNotFound))
		})
	})
})
