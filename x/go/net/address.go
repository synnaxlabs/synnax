// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package net parses and formats network addresses.
package net

import (
	stdnet "net"
	"net/netip"
	"strconv"
	"strings"

	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
)

// Parse parses s as host:port, a bare host, or a bracketed or bare IPv6 host. It strips
// the brackets from an IPv6 host. It returns an error wrapping validate.ErrValidation
// if s does not split into a host and a port, or if the port is not a number from 0 to
// 65535. It does not check the host; call Validate for that.
func Parse(s string) (Address, error) {
	if _, err := netip.ParseAddr(s); err == nil {
		return Address{Host: s}, nil
	}
	if host, ok := strings.CutPrefix(s, "["); ok {
		if host, ok = strings.CutSuffix(host, "]"); ok {
			return Address{Host: host}, nil
		}
	}
	if !strings.Contains(s, ":") {
		return Address{Host: s}, nil
	}
	host, portStr, err := stdnet.SplitHostPort(s)
	if err != nil {
		return Address{}, errors.Wrapf(validate.ErrValidation, "%s", err)
	}
	port, err := strconv.ParseUint(portStr, 10, 16)
	if err != nil {
		return Address{}, errors.Wrapf(
			validate.ErrValidation,
			"invalid port %q in address %q",
			portStr,
			s,
		)
	}
	return Address{Host: host, Port: new(uint16(port))}, nil
}

// HostPort returns a as host:port, with an IPv6 host in brackets. It uses defaultPort
// when a has no port.
func HostPort(a Address, defaultPort uint16) string {
	port := defaultPort
	if a.Port != nil {
		port = *a.Port
	}
	return stdnet.JoinHostPort(a.Host, strconv.FormatUint(uint64(port), 10))
}
