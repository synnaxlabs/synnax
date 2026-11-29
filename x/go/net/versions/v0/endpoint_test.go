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
	v0 "github.com/synnaxlabs/x/net/versions/v0"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
	"github.com/vmihailenco/msgpack/v5"
)

var _ = Describe("Endpoint", func() {
	DescribeTable(
		"Should accept a valid endpoint",
		func(e v0.Endpoint) { Expect(e.Validate()).To(Succeed()) },
		Entry("a hostname", v0.Endpoint{Host: "plc.example.com", Port: 502}),
		Entry("an IPv4 address", v0.Endpoint{Host: "10.0.0.1", Port: 1}),
		Entry(
			"an IPv6 address with a zone",
			v0.Endpoint{Host: "fe80::1%eth0", Port: 65535},
		),
	)

	DescribeTable("Should reject an invalid endpoint",
		func(e v0.Endpoint, path string) {
			Expect(e.Validate()).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(path)),
			))
		},
		Entry("no host", v0.Endpoint{Port: 502}, "host"),
		Entry("a host with a port", v0.Endpoint{Host: "plc:502", Port: 502}, "host"),
		Entry("a bracketed host", v0.Endpoint{Host: "[::1]", Port: 502}, "host"),
		Entry("no port", v0.Endpoint{Host: "plc"}, "port"),
		Entry(
			"a host over 253 characters",
			v0.Endpoint{Host: strings.Repeat("a", 254), Port: 502},
			"host",
		),
	)
})

var _ = Describe("BindAddress", func() {
	DescribeTable("Should round trip a bind address",
		func(b v0.BindAddress) {
			var fromJSON, fromMsgpack v0.BindAddress
			Expect(json.Unmarshal(MustSucceed(json.Marshal(b)), &fromJSON)).
				To(Succeed())
			Expect(fromJSON).To(Equal(b))
			Expect(msgpack.Unmarshal(MustSucceed(msgpack.Marshal(b)), &fromMsgpack)).
				To(Succeed())
			Expect(fromMsgpack).To(Equal(b))
		},
		Entry("with nothing", v0.BindAddress{}),
		Entry("with a host and a port", v0.BindAddress{
			Host: new("::1"),
			Port: new(uint16(5000)),
		}),
	)

	DescribeTable("Should accept a valid bind address",
		func(b v0.BindAddress) { Expect(b.Validate()).To(Succeed()) },
		Entry("nothing, for every interface and any port", v0.BindAddress{}),
		Entry("an IPv4 address", v0.BindAddress{Host: new("10.0.0.1")}),
		Entry("the IPv6 any address", v0.BindAddress{Host: new("::")}),
		Entry("an IPv6 address with a zone", v0.BindAddress{Host: new("fe80::1%eth0")}),
		Entry("a port", v0.BindAddress{Port: new(uint16(5000))}),
	)

	DescribeTable(
		"Should reject an invalid bind address",
		func(b v0.BindAddress, path string) {
			Expect(b.Validate()).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(path)),
			))
		},
		Entry("a hostname", v0.BindAddress{Host: new("localhost")}, "host"),
		Entry("a bracketed IPv6 address", v0.BindAddress{Host: new("[::1]")}, "host"),
		Entry(
			"an IPv4 octet over 255",
			v0.BindAddress{Host: new("10.0.0.256")},
			"host",
		),
		Entry("an empty host", v0.BindAddress{Host: new("")}, "host"),
		Entry("port 0", v0.BindAddress{Port: new(uint16(0))}, "port"),
	)
})
