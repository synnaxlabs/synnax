// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package net

import (
	stdnet "net"
	"net/netip"
	"slices"
	"strconv"
)

// IsLocal reports whether ip is an address of this computer: a loopback address, or an
// address of one of its network interfaces. It ignores the zone of an IPv6 address.
func IsLocal(ip netip.Addr) (bool, error) {
	if ip = ip.Unmap(); ip.IsLoopback() {
		return true, nil
	}
	own, err := stdnet.InterfaceAddrs()
	if err != nil {
		return false, err
	}
	return slices.ContainsFunc(own, func(a stdnet.Addr) bool {
		network, ok := a.(*stdnet.IPNet)
		return ok && network.IP.Equal(ip.AsSlice())
	}), nil
}

// InterfaceAddresses returns every address of the network interface of this computer
// that has the address ip, and none when no interface has it. The zone of an IPv6
// address picks one of several interfaces with the same address.
func InterfaceAddresses(ip netip.Addr) ([]netip.Addr, error) {
	return addressesWhere(ip, func(own netip.Prefix, ip netip.Addr) bool {
		return own.Addr() == ip
	})
}

// NeighborAddresses returns every address of each network interface of this computer
// that reaches ip with no router, and none when a router is between them. The zone of
// an
// IPv6 address picks one interface.
func NeighborAddresses(ip netip.Addr) ([]netip.Addr, error) {
	return addressesWhere(ip, netip.Prefix.Contains)
}

// addressesWhere returns every address of each network interface with an address for
// which matches returns true.
func addressesWhere(
	ip netip.Addr,
	matches func(own netip.Prefix, ip netip.Addr) bool,
) ([]netip.Addr, error) {
	interfaces, err := stdnet.Interfaces()
	if err != nil {
		return nil, err
	}
	zone := ip.Zone()
	ip = ip.Unmap().WithZone("")
	var found []netip.Addr
	for _, i := range interfaces {
		if zone != "" && zone != i.Name && zone != strconv.Itoa(i.Index) {
			continue
		}
		networks, err := i.Addrs()
		if err != nil {
			return nil, err
		}
		own, matched := make([]netip.Addr, 0, len(networks)), false
		for _, a := range networks {
			network, ok := a.(*stdnet.IPNet)
			if !ok {
				continue
			}
			address, ok := netip.AddrFromSlice(network.IP)
			if !ok {
				continue
			}
			address = address.Unmap()
			own = append(own, address)
			bits, _ := network.Mask.Size()
			matched = matched || matches(netip.PrefixFrom(address, bits), ip)
		}
		if matched {
			found = append(found, own...)
		}
	}
	return found, nil
}
