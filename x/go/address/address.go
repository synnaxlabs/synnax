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
	"strings"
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
// of the address.
// For example, Address("localhost:9090").PortString() would return ":9090".
func (a Address) PortString() string {
	_, port, err := net.SplitHostPort(string(a))
	if err != nil {
		return ""
	}
	return ":" + port
}

// Port returns the port portion of the address.
// For example, Address("localhost:9090").Port() would return 9090.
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

// Host returns the host portion of the address, without the brackets of an IPv6 host.
// For example, Address("localhost:9090").Host() would return "localhost".
func (a Address) Host() string {
	if host, _, err := net.SplitHostPort(string(a)); err == nil {
		return host
	}
	host, _, _ := strings.Cut(string(a), ":")
	return host
}

// Rand returns a random address.
func Rand() Address {
	return Address(uuid.New().String())
}
