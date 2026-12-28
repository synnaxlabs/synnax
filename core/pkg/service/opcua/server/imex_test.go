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
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	. "github.com/synnaxlabs/synnax/pkg/service/imex/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/opcua/server"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Imports", func() {
	ItImportsDevices(func(ctx SpecContext) Devices {
		GinkgoHelper()
		e := openEnv(ctx, db)
		tx := DeferClose(db.OpenTx())
		s := server.Server{
			Rack:       e.racks.EmbeddedKey,
			Name:       "Fridge",
			Connection: newConnection("opc.tcp://fridge:4840"),
		}
		Expect(e.svc.NewWriter(tx).Create(ctx, &s)).To(Succeed())
		return Devices{
			Tx:      tx,
			Service: e.svc,
			Stored:  s.ResourceID(),
			Rack:    e.racks.EmbeddedKey.ResourceID(),
		}
	})

	var (
		e  env
		tx gorp.Tx
	)
	BeforeEach(func(ctx SpecContext) {
		e = openEnv(ctx, db)
		tx = DeferClose(db.OpenTx())
	})
	create := func(ctx SpecContext, name string, s server.Server) server.Server {
		GinkgoHelper()
		s.Rack, s.Name = e.racks.EmbeddedKey, name
		s.Connection = newConnection("opc.tcp://boiler:4840")
		Expect(e.svc.NewWriter(tx).Create(ctx, &s)).To(Succeed())
		return s
	}
	// importOver imports the file of a server that holds unresolved over a server that
	// holds stored, and returns the result. As an apply does, it keeps the fields that
	// the file leaves out, such as the rack.
	importOver := func(
		ctx SpecContext, unresolved server.Unresolved, stored server.Server,
	) server.Server {
		GinkgoHelper()
		from := create(
			ctx, "PLC", server.Server{Unresolved: []server.Unresolved{unresolved}},
		)
		to := create(ctx, "Boiler PLC", stored)
		file := WireRoundTrip(MustSucceed(e.svc.Export(ctx, tx, from.ResourceID())))
		file.Name = to.Name
		held := MustSucceed(e.svc.Export(ctx, tx, to.ResourceID()))
		file = MustSucceed(file.Keep(held, nil, nil))
		write := MustSucceed(e.svc.Decode(ctx, file))
		Expect(write(ctx, tx, imex.ImportOptions{
			Tree: true, Record: new(to.ResourceID()),
		})).To(Equal(to.ResourceID()))
		var got server.Server
		Expect(e.svc.NewRetrieve().
			Where(server.MatchKeys(to.Key)).
			Entry(&got).
			Exec(ctx, tx)).To(Succeed())
		return got
	}
	read := func(node, field string) server.Read {
		return server.Read{Key: "2", Node: node, Field: field, Channel: 2}
	}
	write := func(node string) server.Write {
		return server.Write{Key: "3", Node: node, Channel: 3}
	}

	DescribeTable("Should keep the binding that the Driver resolved",
		func(ctx SpecContext, unresolved server.Unresolved, stored server.Server) {
			got := importOver(ctx, unresolved, stored)
			Expect(got.Unresolved).To(BeEmpty())
			Expect(got.Reads).To(ConsistOf(stored.Reads))
			Expect(got.Writes).To(ConsistOf(stored.Writes))
		},
		Entry("a read",
			server.Unresolved{Variant: server.ReadUnresolved{
				Read: read("ns=2;s=Temp", "Value"),
			}},
			server.Server{Reads: []server.Read{read("nsu=urn:plc;s=Temp", "Value")}},
		),
		Entry("a read whose file spells the node another way",
			server.Unresolved{Variant: server.ReadUnresolved{
				Read: read("NS=02;I=07", ""),
			}},
			server.Server{Reads: []server.Read{read("nsu=urn:plc;i=7", "")}},
		),
		Entry("a write",
			server.Unresolved{Variant: server.WriteUnresolved{
				Write: write("ns=2;s=Valve"),
			}},
			server.Server{Writes: []server.Write{write("nsu=urn:plc;s=Valve")}},
		),
	)

	DescribeTable("Should take a binding that differs from the resolved one",
		func(ctx SpecContext, unresolved server.Unresolved, stored server.Server) {
			got := importOver(ctx, unresolved, stored)
			Expect(got.Unresolved).To(Equal([]server.Unresolved{unresolved}))
			Expect(got.Reads).To(BeEmpty())
			Expect(got.Writes).To(BeEmpty())
		},
		Entry("a read of another node",
			server.Unresolved{Variant: server.ReadUnresolved{
				Read: read("ns=2;s=Pressure", ""),
			}},
			server.Server{Reads: []server.Read{read("nsu=urn:plc;s=Temp", "")}},
		),
		Entry("a read of another kind of identifier",
			server.Unresolved{Variant: server.ReadUnresolved{
				Read: read("ns=2;s=7", ""),
			}},
			server.Server{Reads: []server.Read{read("nsu=urn:plc;i=7", "")}},
		),
		Entry("a read of another field",
			server.Unresolved{Variant: server.ReadUnresolved{
				Read: read("ns=2;s=Temp", "Raw"),
			}},
			server.Server{Reads: []server.Read{read("nsu=urn:plc;s=Temp", "Value")}},
		),
		Entry("a write to another node",
			server.Unresolved{Variant: server.WriteUnresolved{
				Write: write("ns=2;s=Pump"),
			}},
			server.Server{Writes: []server.Write{write("nsu=urn:plc;s=Valve")}},
		),
	)
})
