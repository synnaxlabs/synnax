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
	read := server.Unresolved{Variant: server.ReadUnresolved{
		Read: server.Read{Key: "2", Node: "ns=2;s=Temp", Index: 1, Channel: 2},
	}}
	write := func(node string) server.Unresolved {
		return server.Unresolved{Variant: server.WriteUnresolved{
			Write: server.Write{Key: "3", Node: node, Channel: 3},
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
		s := newServer(read, write("NS=3;i=7"))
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
		s := newServer(read, write("ns=3;s=Valve"))
		Expect(e.svc.NewWriter(tx).Create(ctx, &s)).To(Succeed())
		Expect(e.svc.NewWriter(tx).ApplyUpdate(ctx, s.Key, server.Update{
			Variant: server.ConfigurationUpdate{Configuration: server.Configuration{
				Reads: []server.Read{{Key: "5", Node: "i=2258", Index: 1, Channel: 5}},
			}},
		})).To(Succeed())
		var got server.Server
		Expect(e.svc.NewRetrieve().
			Where(server.MatchKeys(s.Key)).
			Entry(&got).
			Exec(ctx, tx)).To(Succeed())
		Expect(got.Reads).
			To(Equal([]server.Read{{Key: "5", Node: "i=2258", Index: 1, Channel: 5}}))
		Expect(got.Unresolved).To(Equal(s.Unresolved))
	})

	DescribeTable("Should refuse a node ID that does not name its namespace by index",
		func(ctx SpecContext, node string) {
			s := newServer(read, write(node))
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
					Read: server.Read{Key: "2", Node: "ns=2;i=7", Index: 1, Channel: 2},
				}},
				{Variant: server.ReadUnresolved{
					Read: server.Read{
						Key:     "4",
						Node:    "NS=02;I=07",
						Index:   1,
						Channel: 4,
					},
				}},
			},
		}, "unresolved.1"),
		Entry("a write to the channel of another write", server.Server{
			Name:       "PLC",
			Connection: newConnection("opc.tcp://plc:4840"),
			Unresolved: []server.Unresolved{
				{Variant: server.WriteUnresolved{
					Write: server.Write{Key: "3", Node: "ns=2;s=A", Channel: 3},
				}},
				{Variant: server.WriteUnresolved{
					Write: server.Write{Key: "3", Node: "ns=2;s=B", Channel: 3},
				}},
			},
		}, "unresolved.1.channel"),
		Entry("a write to the node of another write", server.Server{
			Name:       "PLC",
			Connection: newConnection("opc.tcp://plc:4840"),
			Unresolved: []server.Unresolved{
				{Variant: server.WriteUnresolved{
					Write: server.Write{Key: "3", Node: "ns=2;s=A", Channel: 3},
				}},
				{Variant: server.WriteUnresolved{
					Write: server.Write{Key: "4", Node: "NS=02;s=A", Channel: 4},
				}},
			},
		}, "unresolved.1"),
		Entry("a write to the channel of a resolved write", server.Server{
			Name:       "PLC",
			Connection: newConnection("opc.tcp://plc:4840"),
			Writes:     []server.Write{{Key: "3", Node: "i=2258", Channel: 3}},
			Unresolved: []server.Unresolved{
				{Variant: server.WriteUnresolved{
					Write: server.Write{Key: "3", Node: "ns=2;s=A", Channel: 3},
				}},
			},
		}, "unresolved.0.channel"),
		Entry("a read to the channel of a resolved read", server.Server{
			Name:       "PLC",
			Connection: newConnection("opc.tcp://plc:4840"),
			Reads:      []server.Read{{Key: "2", Node: "i=2258", Index: 1, Channel: 2}},
			Unresolved: []server.Unresolved{
				{Variant: server.ReadUnresolved{
					Read: server.Read{
						Key:     "2",
						Node:    "ns=2;s=Temp",
						Index:   1,
						Channel: 2,
					},
				}},
			},
		}, "unresolved.0.channel"),
		Entry("a read and a write on one channel", server.Server{
			Name:       "PLC",
			Connection: newConnection("opc.tcp://plc:4840"),
			Unresolved: []server.Unresolved{
				{Variant: server.ReadUnresolved{
					Read: server.Read{Key: "2", Node: "ns=2;s=A", Index: 1, Channel: 2},
				}},
				{Variant: server.WriteUnresolved{
					Write: server.Write{Key: "2", Node: "ns=2;s=B", Channel: 2},
				}},
			},
		}, "unresolved.1.key"),
		Entry("a write whose key is not its channel", server.Server{
			Name:       "PLC",
			Connection: newConnection("opc.tcp://plc:4840"),
			Unresolved: []server.Unresolved{
				{Variant: server.WriteUnresolved{
					Write: server.Write{Key: "4", Node: "ns=2;s=A", Channel: 3},
				}},
			},
		}, "unresolved.0.key"),
		Entry("a read whose key is not its channel", server.Server{
			Name:       "PLC",
			Connection: newConnection("opc.tcp://plc:4840"),
			Unresolved: []server.Unresolved{
				{Variant: server.ReadUnresolved{
					Read: server.Read{Key: "4", Node: "ns=2;s=A", Index: 1, Channel: 2},
				}},
			},
		}, "unresolved.0.key"),
		Entry("a read with a malformed field path", server.Server{
			Name:       "PLC",
			Connection: newConnection("opc.tcp://plc:4840"),
			Unresolved: []server.Unresolved{
				{Variant: server.ReadUnresolved{
					Read: server.Read{
						Key:     "2",
						Node:    "ns=2;s=T",
						Field:   "a.",
						Index:   1,
						Channel: 2,
					},
				}},
			},
		}, "unresolved.0.field"),
	)

	It("Should move a resolved binding by key and keep a concurrent edit", func(
		ctx SpecContext,
	) {
		s := newServer(read, write("ns=3;s=Valve"))
		Expect(e.svc.NewWriter(tx).Create(ctx, &s)).To(Succeed())
		insert := func(key, node string, ch int) server.Action {
			return server.NewInsertAction(server.InsertPayload{
				Path: []string{"reads"},
				Value: map[string]any{
					"key": key, "node": node, "field": "", "index": 1, "channel": ch,
				},
			})
		}
		MustSucceed(e.svc.NewWriter(tx).Apply(ctx, s.Key, insert("5", "i=2258", 5)))
		MustSucceed(e.svc.NewWriter(tx).Apply(
			ctx,
			s.Key,
			insert("2", "nsu=urn:plc;s=Temp", 2),
			server.NewRemoveAction(
				server.RemovePayload{Path: []string{"unresolved"}, Key: "2"},
			),
		))
		var got server.Server
		Expect(e.svc.NewRetrieve().
			Where(server.MatchKeys(s.Key)).
			Entry(&got).
			Exec(ctx, tx)).To(Succeed())
		Expect(got.Reads).To(ConsistOf(
			server.Read{Key: "5", Node: "i=2258", Index: 1, Channel: 5},
			server.Read{Key: "2", Node: "nsu=urn:plc;s=Temp", Index: 1, Channel: 2},
		))
		Expect(got.Unresolved).To(Equal([]server.Unresolved{write("ns=3;s=Valve")}))
	})
})
