// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package net_test

import (
	stdnet "net"
	"net/netip"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/x/net"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("IsLocal", func() {
	It("Should find each address of a network interface", func() {
		for _, a := range MustSucceed(stdnet.InterfaceAddrs()) {
			network, ok := a.(*stdnet.IPNet)
			Expect(ok).To(BeTrue())
			ip := MustBeOK(netip.AddrFromSlice(network.IP))
			Expect(net.IsLocal(ip)).To(BeTrue(), ip.String())
			By("Ignoring the form of an IPv4 address and the zone of an IPv6 one")
			mapped := netip.AddrFrom16(ip.As16())
			Expect(net.IsLocal(mapped)).To(BeTrue(), mapped.String())
			zoned := ip.WithZone("eth0")
			Expect(net.IsLocal(zoned)).To(BeTrue(), zoned.String())
		}
	})

	DescribeTable("Should find a loopback address",
		func(ip string) { Expect(net.IsLocal(netip.MustParseAddr(ip))).To(BeTrue()) },
		Entry("of IPv4", "127.0.0.1"),
		Entry("of IPv4 that no interface lists", "127.8.9.10"),
		Entry("of IPv4 in the form of IPv6", "::ffff:127.0.0.1"),
		Entry("of IPv6", "::1"),
	)

	DescribeTable("Should not find an address of another computer",
		func(ip netip.Addr) { Expect(net.IsLocal(ip)).To(BeFalse()) },
		// RFC 5737 and RFC 3849 keep these addresses for documents.
		Entry("of IPv4", netip.MustParseAddr("192.0.2.1")),
		Entry("of IPv6", netip.MustParseAddr("2001:db8::1")),
		Entry("that stands for every interface", netip.IPv4Unspecified()),
		Entry("that is no address", netip.Addr{}),
	)
})

var _ = Describe("InterfaceAddresses", func() {
	It("Should give each address of the interface that has the address", func() {
		for _, i := range MustSucceed(stdnet.Interfaces()) {
			addresses := MustSucceed(i.Addrs())
			own := make([]netip.Addr, 0, len(addresses))
			for _, a := range addresses {
				network, ok := a.(*stdnet.IPNet)
				Expect(ok).To(BeTrue())
				own = append(own, MustBeOK(netip.AddrFromSlice(network.IP)).Unmap())
			}
			for _, ip := range own {
				Expect(net.InterfaceAddresses(ip.WithZone(i.Name))).
					To(ContainElements(own), ip.String())
				By("Ignoring the form of an IPv4 address")
				Expect(net.InterfaceAddresses(netip.AddrFrom16(ip.As16()))).
					To(ContainElements(own), ip.String())
			}
		}
	})

	It("Should give nothing for the zone of another interface", func() {
		Expect(net.InterfaceAddresses(netip.MustParseAddr("::1%none"))).To(BeEmpty())
	})

	It("Should give nothing for an address of another computer", func() {
		Expect(net.InterfaceAddresses(netip.MustParseAddr("192.0.2.1"))).To(BeEmpty())
	})
})

var _ = Describe("NeighborAddresses", func() {
	It("Should give each address of the interface on the network", func() {
		for _, i := range MustSucceed(stdnet.Interfaces()) {
			for _, a := range MustSucceed(i.Addrs()) {
				network, ok := a.(*stdnet.IPNet)
				Expect(ok).To(BeTrue())
				own := MustBeOK(netip.AddrFromSlice(network.IP)).Unmap()
				first := MustBeOK(
					netip.AddrFromSlice(network.IP.Mask(network.Mask)),
				).Unmap()
				for _, ip := range []netip.Addr{
					first,
					first.WithZone(i.Name),
					netip.AddrFrom16(first.As16()),
				} {
					Expect(net.NeighborAddresses(ip)).
						To(ContainElement(own), "%s of %s", ip, network)
				}
			}
		}
	})

	It("Should give nothing for the zone of another interface", func() {
		Expect(net.NeighborAddresses(netip.MustParseAddr("::1%none"))).To(BeEmpty())
	})

	It("Should give nothing for an address behind a router", func() {
		Expect(net.NeighborAddresses(netip.MustParseAddr("192.0.2.1"))).To(BeEmpty())
	})
})
