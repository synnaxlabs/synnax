// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package server

import (
	"net"
	"net/netip"
	"slices"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/x/errors"
	xnet "github.com/synnaxlabs/x/net"
	"go.uber.org/zap"
)

// networkListener accepts only the connections that Networks of a Listener allows. It
// closes each other one before the Server reads from it.
type networkListener struct {
	net.Listener
	ins      alamos.Instrumentation
	networks []netip.Prefix
}

// Accept implements net.Listener.
func (l *networkListener) Accept() (net.Conn, error) {
	for {
		conn, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		allowed, err := l.allows(conn.LocalAddr(), conn.RemoteAddr())
		if allowed && err == nil {
			return conn, nil
		}
		l.ins.L.Debug(
			"closed a connection from a network that the listener does not serve",
			zap.Stringer("client", conn.RemoteAddr()),
			zap.Stringer("address", conn.LocalAddr()),
			zap.Error(errors.Combine(err, conn.Close())),
		)
	}
}

// allows reports whether the client at remote can connect to the address local. Both
// ends must be on a network that the listener serves: macOS and Linux also take a
// packet for one network from another, so a computer on another network can reach the
// address local. A client behind a router has only its router on a network, so then
// local decides. The network interfaces are read for each connection from another
// computer, so a new cable or a new address counts at once.
func (l *networkListener) allows(local, remote net.Addr) (bool, error) {
	to, ok := address(local)
	if !ok {
		return false, nil
	}
	from, ok := address(remote)
	if !ok {
		return false, nil
	}
	if from == to || from.IsLoopback() {
		return true, nil
	}
	if own, err := xnet.IsLocal(from); own || err != nil {
		return own, err
	}
	near, err := xnet.NeighborAddresses(from)
	if err != nil || (len(near) > 0 && !slices.ContainsFunc(near, l.serves)) {
		return false, err
	}
	if l.serves(to) {
		return true, nil
	}
	own, err := xnet.InterfaceAddresses(to)
	return slices.ContainsFunc(own, l.serves), err
}

func (l *networkListener) serves(ip netip.Addr) bool {
	return slices.ContainsFunc(l.networks, func(network netip.Prefix) bool {
		return network.Contains(ip)
	})
}

// address returns the IP address in addr, and an IPv4 address in IPv6 form as IPv4.
func address(addr net.Addr) (ip netip.Addr, ok bool) {
	tcp, ok := addr.(*net.TCPAddr)
	if !ok {
		return netip.Addr{}, false
	}
	ip = tcp.AddrPort().Addr().Unmap()
	return ip, ip.IsValid()
}
