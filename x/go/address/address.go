// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package address provides utilities for working with address types of the format
// host:port.
package address

import (
	"fmt"
	"net"
	"strconv"
	"uuid"
)

// Address represents an addressable item in a network.
type Address string

// Newf creates a new address with the given format.
func Newf(format string, args ...any) Address {
	return Address(fmt.Sprintf(format, args...))
}

// String implements fmt.Stringer.
func (a Address) String() string { return string(a) }

// PortString returns a string in the format ":port" where port is the port portion
// of the address, or an empty string if the address has no port. For example,
// Address("localhost:9090").PortString() and Address("[::1]:9090").PortString() both
// return ":9090".
func (a Address) PortString() string {
	_, port, err := net.SplitHostPort(string(a))
	if err != nil {
		return ""
	}
	return ":" + port
}

// Port returns the port portion of the address, or 0 if the address has no valid port.
// For example, Address("[::1]:9090").Port() would return 9090.
func (a Address) Port() int {
	_, port, err := net.SplitHostPort(string(a))
	if err != nil {
		return 0
	}
	p, err := strconv.Atoi(port)
	if err != nil {
		return 0
	}
	return p
}

// Host returns the host portion of the address, without the brackets of an IPv6
// literal. An address with no port is all host. For example,
// Address("localhost:9090").Host() would return "localhost", and
// Address("[::1]:9090").Host() would return "::1".
func (a Address) Host() string {
	host, _, err := net.SplitHostPort(string(a))
	if err != nil {
		s := string(a)
		if len(s) >= 2 && s[0] == '[' && s[len(s)-1] == ']' {
			return s[1 : len(s)-1]
		}
		return s
	}
	return host
}

// Rand returns a random address.
func Rand() Address {
	return Address(uuid.New().String())
}
