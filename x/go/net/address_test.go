// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package net_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/x/net"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Address", func() {
	DescribeTable(
		"Parse",
		func(s string, expected net.Address) {
			Expect(net.Parse(s)).To(Equal(expected))
		},
		Entry("host and port", "localhost:9090", net.Address{
			Host: "localhost",
			Port: new(uint16(9090)),
		}),
		Entry("IPv4 and port", "10.0.0.5:9090", net.Address{
			Host: "10.0.0.5",
			Port: new(uint16(9090)),
		}),
		Entry("bracketed IPv6 and port", "[::1]:9090", net.Address{
			Host: "::1",
			Port: new(uint16(9090)),
		}),
		Entry(
			"port 0",
			"localhost:0",
			net.Address{Host: "localhost", Port: new(uint16(0))},
		),
		Entry("bare host", "localhost", net.Address{Host: "localhost"}),
		Entry("bare IPv4", "10.0.0.5", net.Address{Host: "10.0.0.5"}),
		Entry("bare IPv6", "::1", net.Address{Host: "::1"}),
		Entry("bracketed IPv6", "[fe80::1]", net.Address{Host: "fe80::1"}),
		Entry(
			"bare IPv6 with a zone",
			"fe80::1%eth0",
			net.Address{Host: "fe80::1%eth0"},
		),
		Entry("bracketed IPv6 with a zone and port", "[fe80::1%eth0]:9090", net.Address{
			Host: "fe80::1%eth0",
			Port: new(uint16(9090)),
		}),
	)

	DescribeTable("Parse errors",
		func(s, msg string) {
			Expect(net.Parse(s)).Error().To(And(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(msg)),
			))
		},
		Entry("non-numeric port", "localhost:abc", `invalid port "abc"`),
		Entry("port out of range", "localhost:65536", `invalid port "65536"`),
		Entry("empty port", "localhost:", `invalid port ""`),
		Entry("negative port", "localhost:-1", `invalid port "-1"`),
		Entry("unbracketed IPv6 and port", "fe80::1::9090", "too many colons"),
	)

	DescribeTable(
		"HostPort",
		func(a net.Address, expected string) {
			Expect(net.HostPort(a, 9092)).To(Equal(expected))
		},
		Entry(
			"port",
			net.Address{Host: "localhost", Port: new(uint16(9090))},
			"localhost:9090",
		),
		Entry("default port", net.Address{Host: "localhost"}, "localhost:9092"),
		Entry("IPv6", net.Address{Host: "::1", Port: new(uint16(9090))}, "[::1]:9090"),
		Entry("IPv6 default port", net.Address{Host: "::1"}, "[::1]:9092"),
	)

	It("Should parse what HostPort returns", func() {
		a := net.Address{Host: "fe80::1", Port: new(uint16(443))}
		Expect(MustSucceed(net.Parse(net.HostPort(a, 0)))).To(Equal(a))
	})
})
