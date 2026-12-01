// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v0_test

import (
	"encoding/json/v2"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/x/encoding/msgpack"
	v0 "github.com/synnaxlabs/x/net/versions/v0"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Address", func() {
	It("Should leave an absent port absent", func() {
		var a v0.Address
		Expect(json.Unmarshal([]byte(`{"host":"kafka.example.com"}`), &a)).
			To(Succeed())
		Expect(a).To(Equal(v0.Address{Host: "kafka.example.com"}))
		Expect(a.Validate()).To(Succeed())
	})

	DescribeTable("Should round trip an address",
		func(a v0.Address) {
			var fromJSON, fromMsgpack v0.Address
			Expect(json.Unmarshal(MustSucceed(json.Marshal(a)), &fromJSON)).
				To(Succeed())
			Expect(fromJSON).To(Equal(a))
			Expect(msgpack.Unmarshal(MustSucceed(msgpack.Marshal(a)), &fromMsgpack)).
				To(Succeed())
			Expect(fromMsgpack).To(Equal(a))
		},
		Entry("with no port", v0.Address{Host: "plc.example.com"}),
		Entry("with a port", v0.Address{Host: "10.0.0.2", Port: new(uint16(502))}),
	)

	DescribeTable("Should accept a valid host",
		func(host string) {
			Expect(v0.Address{Host: host}.Validate()).To(Succeed())
		},
		Entry("a hostname", "kafka.example.com"),
		Entry("a single label", "localhost"),
		Entry("a trailing dot", "example.com."),
		Entry("an underscore label", "_srv.example.com"),
		Entry("an IPv4 address", "192.168.1.10"),
		Entry("the IPv4 any address", "0.0.0.0"),
		Entry("the top IPv4 address", "255.255.255.255"),
		Entry("an IPv6 address", "fe80::1"),
		Entry("a full IPv6 address", "2001:0db8:0000:0000:0000:ff00:0042:8329"),
		Entry("the IPv6 loopback", "::1"),
		Entry("the IPv6 any address", "::"),
		Entry("an IPv6 zone", "fe80::1%eth0"),
		Entry("an IPv4-mapped IPv6 address", "::ffff:10.0.0.1"),
		Entry("an IPv6 address with an IPv4 tail", "64:ff9b::192.0.2.33"),
		Entry("a group between :: and an IPv4 tail", "64:ff9b::1:192.0.2.33"),
		Entry("five groups before :: and an IPv4 tail", "1:2:3:4:5::1.2.3.4"),
		Entry("a single label that starts with a digit", "3dprinter"),
		Entry("a last label with digits and a hyphen", "plc.1756-enbt"),
	)

	DescribeTable("Should reject an invalid host",
		func(host string) {
			Expect(v0.Address{Host: host}.Validate()).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("host")),
			))
		},
		Entry("a scheme", "tcp://plc.example.com"),
		Entry("a port", "plc.example.com:502"),
		Entry("a path", "plc.example.com/a"),
		Entry("a blank", "  "),
		Entry("an IPv4 octet over 255", "999.999.999.999"),
		Entry("too few IPv4 octets", "1.2.3"),
		Entry("two IPv6 gaps", "1::2::3"),
		Entry("nine IPv6 groups", "1:2:3:4:5:6:7:8:9"),
		Entry("brackets", "[::1]"),
		Entry("an empty label", "a..b"),
		Entry("a leading dot", ".example.com"),
		Entry("a leading hyphen", "-plc.example.com"),
		Entry("a trailing hyphen", "plc-.example.com"),
		Entry("a label over 63 characters", strings.Repeat("a", 64)+".com"),
		Entry("an all-digit last label", "plc.123"),
		Entry("an all-digit single label", "123"),
		Entry("six groups and :: before an IPv4 tail", "1:2:3:4:5:6::1.2.3.4"),
		Entry("an empty zone", "fe80::1%"),
		Entry("a zone on IPv4", "10.0.0.1%eth0"),
	)

	DescribeTable(
		"Should reject an invalid address",
		func(a v0.Address, path string) {
			Expect(a.Validate()).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(path)),
			))
		},
		Entry("no host", v0.Address{}, "host"),
		Entry(
			"a host over 253 characters",
			v0.Address{Host: strings.Repeat("a", 254)},
			"host",
		),
		Entry("port 0", v0.Address{Host: "plc", Port: new(uint16(0))}, "port"),
	)

	It("Should report only that an empty host is required", func() {
		Expect(v0.Address{}.Validate()).To(SatisfyAll(
			MatchError(ContainSubstring("required")),
			Not(MatchError(ContainSubstring("Host must be"))),
		))
	})
})
