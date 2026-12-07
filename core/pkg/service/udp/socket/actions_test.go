// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package socket_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/udp/socket"
	"github.com/synnaxlabs/x/net"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Actions", func() {
	var base socket.Socket
	BeforeEach(func() {
		base = socket.Socket{
			Key:    uuid.New(),
			Rack:   1,
			Name:   "Telemetry downlink",
			Local:  net.BindAddress{Port: new(uint16(5020))},
			Remote: &net.Endpoint{Host: "10.0.0.5", Port: 6000},
		}
	})
	set := func(path []string, value any) socket.Action {
		return socket.NewSetAction(socket.SetPayload{Path: path, Value: value})
	}

	It("Should reject a create", func() {
		Expect(socket.Reduce(
			base,
			socket.NewCreateAction(socket.CreatePayload{Socket: base}),
		)).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring(
				"only the Core dispatches a UDP socket create",
			)),
		))
	})

	It("Should set the remote port and keep the host", func() {
		res := MustSucceed(socket.Reduce(base, set([]string{"remote", "port"}, 7000)))
		Expect(res.Remote).
			To(Equal(&net.Endpoint{Host: "10.0.0.5", Port: 7000}))
		Expect(res.Local).To(Equal(base.Local))
	})

	It("Should set the local host and keep the local port", func() {
		res := MustSucceed(
			socket.Reduce(base, set([]string{"local", "host"}, "0.0.0.0")),
		)
		Expect(res.Local).
			To(Equal(net.BindAddress{Host: new(net.IP("0.0.0.0")), Port: new(uint16(5020))}))
	})

	It("Should remove the remote", func() {
		res := MustSucceed(socket.Reduce(base, socket.NewRemoveAction(
			socket.RemovePayload{Key: "remote"},
		)))
		Expect(res.Remote).To(BeNil())
		Expect(res.Name).To(Equal(base.Name))
	})

	DescribeTable("Should reject a path that names no editable field",
		func(path []string) {
			Expect(socket.Reduce(base, set(path, "x"))).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("the path names no editable field")),
			))
		},
		Entry("the key", []string{"key"}),
		Entry("the status", []string{"status"}),
	)
})
