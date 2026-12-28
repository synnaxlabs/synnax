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
		own := make([]netip.Addr, 0, len(networks))
		for _, a := range networks {
			if network, ok := a.(*stdnet.IPNet); ok {
				if address, ok := netip.AddrFromSlice(network.IP); ok {
					own = append(own, address.Unmap())
				}
			}
		}
		if slices.Contains(own, ip) {
			found = append(found, own...)
		}
	}
	return found, nil
}
