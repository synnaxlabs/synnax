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
	"github.com/synnaxlabs/synnax/pkg/service/opcua/server"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Unresolved", func() {
	var (
		e  env
		tx gorp.Tx
	)
	BeforeEach(func(ctx SpecContext) {
		e = openEnv(ctx, db)
		tx = DeferClose(db.OpenTx())
	})
	read := func(node string) server.Unresolved {
		return server.Unresolved{Variant: server.ReadUnresolved{
			Read: server.Read{Node: node, Index: 1, Channel: 2},
		}}
	}
	write := func(node string) server.Unresolved {
		return server.Unresolved{Variant: server.WriteUnresolved{
			Write: server.Write{Node: node, Channel: 3},
		}}
	}
	newServer := func(unresolved ...server.Unresolved) server.Server {
		return server.Server{
			Rack:       e.racks.EmbeddedKey,
			Name:       "Boiler PLC",
			Connection: newConnection("opc.tcp://boiler:4840"),
			Unresolved: unresolved,
		}
	}

	It("Should store the bindings whose namespace is an index", func(
		ctx SpecContext,
	) {
		s := newServer(read("ns=2;s=Temp"), write("NS=3;i=7"))
		Expect(e.svc.NewWriter(tx).Create(ctx, &s)).To(Succeed())
		var got server.Server
		Expect(e.svc.NewRetrieve().
			Where(server.MatchKeys(s.Key)).
			Entry(&got).
			Exec(ctx, tx)).To(Succeed())
		Expect(got.Unresolved).To(Equal(s.Unresolved))
	})

	It("Should keep the unresolved bindings on a configuration update", func(
		ctx SpecContext,
	) {
		s := newServer(read("ns=2;s=Temp"), write("ns=3;s=Valve"))
		Expect(e.svc.NewWriter(tx).Create(ctx, &s)).To(Succeed())
		Expect(e.svc.NewWriter(tx).ApplyUpdate(ctx, s.Key, server.Update{
			Variant: server.ConfigurationUpdate{Configuration: server.Configuration{
				Reads: []server.Read{{Node: "i=2258", Index: 1, Channel: 5}},
			}},
		})).To(Succeed())
		var got server.Server
		Expect(e.svc.NewRetrieve().
			Where(server.MatchKeys(s.Key)).
			Entry(&got).
			Exec(ctx, tx)).To(Succeed())
		Expect(got.Reads).
			To(Equal([]server.Read{{Node: "i=2258", Index: 1, Channel: 5}}))
		Expect(got.Unresolved).To(Equal(s.Unresolved))
	})

	DescribeTable("Should refuse a node ID that does not name its namespace by index",
		func(ctx SpecContext, node string) {
			s := newServer(read("ns=2;s=Temp"), write(node))
			Expect(e.svc.NewWriter(tx).Create(ctx, &s)).
				To(And(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring("unresolved.1.node")),
				))
		},
		Entry("a namespace URI", "nsu=urn:plc;s=Valve"),
		Entry("namespace 0", "ns=0;i=7"),
		Entry("no namespace", "i=7"),
		Entry("a malformed index", "ns=x;i=7"),
		Entry("a malformed identifier", "ns=2;q=7"),
	)

	DescribeTable("Should refuse a binding that would collide once resolved",
		func(ctx SpecContext, s server.Server, path string) {
			s.Rack = e.racks.EmbeddedKey
			Expect(e.svc.NewWriter(tx).Create(ctx, &s)).
				To(And(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(path)),
				))
		},
		Entry("a read of another spelling of one node", server.Server{
			Name:       "PLC",
			Connection: newConnection("opc.tcp://plc:4840"),
			Unresolved: []server.Unresolved{
				{Variant: server.ReadUnresolved{
					Read: server.Read{Node: "ns=2;i=7", Index: 1, Channel: 2},
				}},
				{Variant: server.ReadUnresolved{
					Read: server.Read{Node: "NS=02;I=07", Index: 1, Channel: 4},
				}},
			},
		}, "unresolved.1"),
		Entry("a write to the channel of another write", server.Server{
			Name:       "PLC",
			Connection: newConnection("opc.tcp://plc:4840"),
			Unresolved: []server.Unresolved{
				{Variant: server.WriteUnresolved{
					Write: server.Write{Node: "ns=2;s=A", Channel: 3},
				}},
				{Variant: server.WriteUnresolved{
					Write: server.Write{Node: "ns=2;s=B", Channel: 3},
				}},
			},
		}, "unresolved.1.channel"),
		Entry("a write to the node of another write", server.Server{
			Name:       "PLC",
			Connection: newConnection("opc.tcp://plc:4840"),
			Unresolved: []server.Unresolved{
				{Variant: server.WriteUnresolved{
					Write: server.Write{Node: "ns=2;s=A", Channel: 3},
				}},
				{Variant: server.WriteUnresolved{
					Write: server.Write{Node: "NS=02;s=A", Channel: 4},
				}},
			},
		}, "unresolved.1"),
		Entry("a write to the channel of a resolved write", server.Server{
			Name:       "PLC",
			Connection: newConnection("opc.tcp://plc:4840"),
			Writes:     []server.Write{{Node: "i=2258", Channel: 3}},
			Unresolved: []server.Unresolved{
				{Variant: server.WriteUnresolved{
					Write: server.Write{Node: "ns=2;s=A", Channel: 3},
				}},
			},
		}, "unresolved.0.channel"),
		Entry("a read to the channel of a resolved read", server.Server{
			Name:       "PLC",
			Connection: newConnection("opc.tcp://plc:4840"),
			Reads:      []server.Read{{Node: "i=2258", Index: 1, Channel: 2}},
			Unresolved: []server.Unresolved{
				{Variant: server.ReadUnresolved{
					Read: server.Read{Node: "ns=2;s=Temp", Index: 1, Channel: 2},
				}},
			},
		}, "unresolved.0.channel"),
		Entry("a read with a malformed field path", server.Server{
			Name:       "PLC",
			Connection: newConnection("opc.tcp://plc:4840"),
			Unresolved: []server.Unresolved{
				{Variant: server.ReadUnresolved{
					Read: server.Read{
						Node:    "ns=2;s=T",
						Field:   "a.",
						Index:   1,
						Channel: 2,
					},
				}},
			},
		}, "unresolved.0.field"),
	)

	It("Should move a resolved binding onto the server in one dispatch", func(
		ctx SpecContext,
	) {
		s := newServer(read("ns=2;s=Temp"), write("ns=3;s=Valve"))
		Expect(e.svc.NewWriter(tx).Create(ctx, &s)).To(Succeed())
		set := func(path string, value any) server.Action {
			return server.NewSetAction(
				server.SetPayload{Path: []string{path}, Value: value},
			)
		}
		MustSucceed(e.svc.NewWriter(tx).Apply(
			ctx,
			s.Key,
			set(
				"reads",
				[]server.Read{{Node: "nsu=urn:plc;s=Temp", Index: 1, Channel: 2}},
			),
			set("unresolved", []server.Unresolved{write("ns=3;s=Valve")}),
		),
		)
		var got server.Server
		Expect(e.svc.NewRetrieve().
			Where(server.MatchKeys(s.Key)).
			Entry(&got).
			Exec(ctx, tx)).To(Succeed())
		Expect(got.Reads).To(HaveLen(1))
		Expect(got.Unresolved).To(Equal([]server.Unresolved{write("ns=3;s=Valve")}))
	})
})
