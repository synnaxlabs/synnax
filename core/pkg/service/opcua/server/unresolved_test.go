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
		e = openEnv(ctx, db, nil)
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

	DescribeTable("Should refuse a node ID that does not name its namespace by index",
		func(ctx SpecContext, node string) {
			s := newServer(read("ns=2;s=Temp"), write(node))
			Expect(e.svc.NewWriter(tx).Create(ctx, &s)).
				To(MatchError(And(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring("unresolved.1.node")),
				)))
		},
		Entry("a namespace URI", "nsu=urn:plc;s=Valve"),
		Entry("namespace 0", "ns=0;i=7"),
		Entry("no namespace", "i=7"),
		Entry("a malformed index", "ns=x;i=7"),
		Entry("a malformed identifier", "ns=2;q=7"),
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
