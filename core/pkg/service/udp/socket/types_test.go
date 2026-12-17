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
	"encoding/json/v2"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/udp/socket"
	"github.com/synnaxlabs/x/net"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Socket", func() {
	valid := socket.Socket{
		Key:    uuid.New(),
		Rack:   1,
		Name:   "Telemetry downlink",
		Local:  net.BindAddress{Host: new(net.IP("0.0.0.0")), Port: new(uint16(5020))},
		Remote: &net.Endpoint{Host: "10.0.0.5", Port: 6000},
		Reads: map[string]socket.ReadChannels{
			"entry#message": {Index: 1, Channels: map[string]channel.Key{"/lat": 2}},
		},
		Writes: map[string]socket.WriteChannel{"target#cmd": {Channel: 3}},
	}
	with := func(change func(*socket.Socket)) socket.Socket {
		s := valid
		change(&s)
		return s
	}

	It("Should keep the socket through JSON", func() {
		var got socket.Socket
		Expect(json.Unmarshal(MustSucceed(json.Marshal(valid)), &got)).To(Succeed())
		Expect(got).To(Equal(valid))
	})

	It("Should default to no reads and no writes", func() {
		var got socket.Socket
		Expect(json.Unmarshal(
			[]byte(`{"rack":1,"name":"Downlink","local":{}}`),
			&got,
		)).To(Succeed())
		Expect(got.Reads).To(BeEmpty())
		Expect(got.Writes).To(BeEmpty())
	})

	It("Should accept a valid socket", func() {
		Expect(valid.Validate()).To(Succeed())
		Expect(valid.ValidateLocal()).To(Succeed())
	})

	DescribeTable("Should reject an invalid socket",
		func(s socket.Socket, field string) {
			Expect(s.Validate()).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(field)),
			))
		},
		Entry("with no rack", with(func(s *socket.Socket) { s.Rack = 0 }), "rack"),
		Entry("with no name", with(func(s *socket.Socket) { s.Name = "" }), "name"),
		Entry("with a host name as the local host", with(func(s *socket.Socket) {
			s.Local.Host = new("localhost")
		}), "Host must be an IP address"),
		Entry("with an empty local host", with(func(s *socket.Socket) {
			s.Local.Host = new("")
		}), "Host must be an IP address"),
		Entry("with local port zero", with(func(s *socket.Socket) {
			s.Local.Port = new(uint16(0))
		}), "local.port"),
		Entry("with a remote with no host", with(func(s *socket.Socket) {
			s.Remote = &net.Endpoint{Port: 6000}
		}), "host"),
		Entry("with a remote with no port", with(func(s *socket.Socket) {
			s.Remote = &net.Endpoint{Host: "10.0.0.5"}
		}), "remote.port"),
	)

	It("Should refuse a socket with no local port and no remote", func() {
		s := with(func(s *socket.Socket) {
			s.Local.Port = nil
			s.Remote = nil
		})
		Expect(s.ValidateLocal()).To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("local.port")),
		))
	})

	It("Should accept a socket that only sends", func() {
		s := with(func(s *socket.Socket) {
			s.Local = net.BindAddress{}
		})
		Expect(s.ValidateLocal()).To(Succeed())
	})

	It("Should accept a socket that only receives", func() {
		s := with(func(s *socket.Socket) { s.Remote = nil })
		Expect(s.ValidateLocal()).To(Succeed())
	})
})
