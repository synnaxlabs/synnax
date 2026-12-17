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
	"slices"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/modbus/server"
	"github.com/synnaxlabs/x/net"
	"github.com/synnaxlabs/x/patch"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Actions", func() {
	var base server.Server
	BeforeEach(func() {
		base = server.Server{
			Key:           uuid.New(),
			Rack:          1,
			Name:          "Boiler PLC",
			Connection:    tcp("boiler"),
			RequestPolicy: requestPolicy(),
		}
	})
	address := func(s server.Server) net.Address {
		GinkgoHelper()
		tcp, ok := s.Connection.Variant.(server.TCPConnection)
		Expect(ok).To(BeTrue())
		return tcp.Address
	}
	set := func(path []string, value any) server.Action {
		return server.NewSetAction(server.SetPayload{Path: path, Value: value})
	}

	It("Should reject a create", func() {
		Expect(server.Reduce(
			base,
			server.NewCreateAction(server.CreatePayload{Server: base}),
		)).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(
				ContainSubstring("only the Core dispatches a Modbus server create"),
			),
		))
	})

	It("Should set the name and keep the other fields", func() {
		res := MustSucceed(server.Reduce(base, set([]string{"name"}, "Mixer PLC")))
		Expect(res.Name).To(Equal("Mixer PLC"))
		Expect(res.Connection).To(Equal(base.Connection))
		Expect(res.RequestPolicy).To(Equal(base.RequestPolicy))
	})

	It("Should set one connection field and keep the others", func() {
		res := MustSucceed(server.Reduce(
			base,
			set([]string{"connection", "timeout"}, 5*telem.Second),
		))
		tcp, ok := res.Connection.Variant.(server.TCPConnection)
		Expect(ok).To(BeTrue())
		Expect(tcp.Timeout).To(Equal(5 * telem.Second))
		Expect(tcp.Address.Host).To(Equal("boiler"))
	})

	It("Should set the host and keep the port", func() {
		res := MustSucceed(server.Reduce(
			base,
			set([]string{"connection", "address", "port"}, 1502),
			set([]string{"connection", "address", "host"}, "mixer"),
		))
		Expect(address(res).Host).To(Equal("mixer"))
		Expect(address(res).Port).To(HaveValue(BeEquivalentTo(1502)))
	})

	It("Should set and then remove the port", func() {
		res := MustSucceed(server.Reduce(
			base,
			set([]string{"connection", "address", "port"}, 1502),
		))
		Expect(address(res).Port).To(HaveValue(BeEquivalentTo(1502)))
		res = MustSucceed(server.Reduce(res, server.NewRemoveAction(
			server.RemovePayload{Path: []string{"connection", "address"}, Key: "port"},
		)))
		Expect(address(res)).To(Equal(net.Address{Host: "boiler"}))
	})

	It("Should change the transport by its type", func() {
		res := MustSucceed(server.Reduce(base, set(
			[]string{"connection"},
			rtu(server.BaudRateB9600),
		)))
		Expect(res.Connection).To(Equal(rtu(server.BaudRateB9600)))
	})

	It("Should ignore a set guarded for another transport", func() {
		res := MustSucceed(server.Reduce(base, server.NewSetAction(server.SetPayload{
			Path:  []string{"connection", "serial_port"},
			Value: "/dev/ttyUSB1",
			Guards: []patch.Guard{
				{Path: []string{"connection", "transport"}, Value: "rtu"},
			},
		})))
		Expect(res).To(Equal(base))
	})

	It("Should set one request policy field and keep the others", func() {
		res := MustSucceed(server.Reduce(
			base,
			set([]string{"request_policy", "max_gap"}, 4),
		))
		Expect(res.RequestPolicy.MaxGap).To(BeEquivalentTo(4))
		Expect(res.RequestPolicy.MaxReadRegisters).
			To(Equal(base.RequestPolicy.MaxReadRegisters))
	})

	It("Should reject a remove of the required name", func() {
		Expect(server.Reduce(base, server.NewRemoveAction(
			server.RemovePayload{Path: []string{}, Key: "name"},
		))).Error().To(MatchError(validate.ErrValidation))
	})

	Describe("Bindings", func() {
		insert := func(list string, binding any) server.Action {
			return server.NewInsertAction(server.InsertPayload{
				Path:  []string{list},
				Value: binding,
				After: new(""),
			})
		}
		remove := func(list, key string) server.Action {
			return server.NewRemoveAction(server.RemovePayload{
				Path: []string{list},
				Key:  key,
			})
		}
		BeforeEach(func() {
			base.Reads = []server.Read{read(5, 1, 2), read(7, 1, 3)}
			base.Writes = []server.Write{write(1, 4), write(2, 5)}
		})

		It("Should insert a read last and keep the others", func() {
			added := read(9, 1, 6)
			res := MustSucceed(server.Reduce(base, insert("reads", added)))
			Expect(res.Reads).To(Equal(append(slices.Clone(base.Reads), added)))
			Expect(res.Writes).To(Equal(base.Writes))
		})

		It("Should insert a write last and keep the others", func() {
			added := write(3, 6)
			res := MustSucceed(server.Reduce(base, insert("writes", added)))
			Expect(res.Writes).To(Equal(append(slices.Clone(base.Writes), added)))
			Expect(res.Reads).To(Equal(base.Reads))
		})

		It("Should remove one read by its key", func() {
			res := MustSucceed(server.Reduce(base, remove("reads", "2")))
			Expect(res.Reads).To(Equal(base.Reads[1:]))
			Expect(res.Writes).To(Equal(base.Writes))
		})

		It("Should remove one write by its key", func() {
			res := MustSucceed(server.Reduce(base, remove("writes", "4")))
			Expect(res.Writes).To(Equal(base.Writes[1:]))
			Expect(res.Reads).To(Equal(base.Reads))
		})

		DescribeTable("Should reject an insert with no key",
			func(list string, binding any) {
				Expect(server.Reduce(base, insert(list, binding))).Error().
					To(MatchError(validate.ErrValidation))
			},
			Entry("a read", "reads", map[string]any{"index": 1, "channel": 6}),
			Entry("a write", "writes", map[string]any{"channel": 6}),
		)
	})

	It("Should reject a path past the rack", func() {
		Expect(server.Reduce(base, set([]string{"rack", "key"}, 2))).Error().
			To(MatchError(validate.ErrValidation))
	})

	DescribeTable("Should reject a path that names no editable field",
		func(path []string) {
			Expect(server.Reduce(base, set(path, "x"))).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("the path names no editable field")),
			))
		},
		Entry("the key", []string{"key"}),
		Entry("the status", []string{"status"}),
	)
})
