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
	"context"
	"fmt"
	"net"
	"time"

	psnet "github.com/shirou/gopsutil/v4/net"
	"github.com/shirou/gopsutil/v4/process"
	"github.com/synnaxlabs/x/errors"
	xnet "github.com/synnaxlabs/x/net"
)

// PortInUseError is the error of a Serve that cannot bind a port because another
// program holds it.
type PortInUseError struct {
	cause error
	// Program is the name of the program that holds the port. It is empty when the Core
	// cannot read the name.
	Program string
	// Port is the port that the program holds.
	Port uint16
}

// Error implements error.
func (e *PortInUseError) Error() string {
	program := e.Program
	if program == "" {
		program = "another program"
	}
	message := fmt.Sprintf("port %d is in use by %s", e.Port, program)
	if e.cause != nil {
		message += ": " + e.cause.Error()
	}
	return message
}

// Unwrap returns the error of the operating system.
func (e *PortInUseError) Unwrap() error { return e.cause }

// holderTimeout bounds the search for the program that holds a port.
const holderTimeout = 5 * time.Second

// answerTimeout bounds the wait for a program that already listens on a port.
const answerTimeout = time.Second

// listen binds the port of l with bind, a Config.Listen. It returns a *PortInUseError
// when another program holds the port.
func listen(
	ctx context.Context,
	bind func(ctx context.Context, network, address string) (net.Listener, error),
	l Listener,
) (net.Listener, error) {
	if err := l.checkIPv6Loopback(ctx, bind); err != nil {
		return nil, err
	}
	answered, dialErr := l.answered(ctx)
	lis, err := bind(ctx, "tcp", l.bindAddress())
	if err == nil {
		if !answered {
			return lis, nil
		}
		err = lis.Close()
	} else if !isPortInUse(err) {
		return nil, errors.Combine(err, dialErr)
	}
	return nil, l.portInUse(errors.Combine(err, dialErr))
}

// portInUse returns the *PortInUseError of a port that l cannot use because of cause.
// It returns cause when the system keeps the port for itself, so no program holds it.
func (l Listener) portInUse(cause error) error {
	program, found, err := portHolder(*l.Address.Port)
	if !found && canBeReserved(cause) {
		return errors.Combine(cause, err)
	}
	return &PortInUseError{
		Port:    *l.Address.Port,
		Program: program,
		cause:   errors.Combine(cause, err),
	}
}

// checkIPv6Loopback returns a *PortInUseError when another program holds the port of l
// on the IPv6 loopback interface, and l binds that interface too. It ignores any other
// failure, because l then serves IPv4 only.
//
// Call it before the Core binds the port, or the program that it finds is the Core.
func (l Listener) checkIPv6Loopback(
	ctx context.Context,
	bind func(ctx context.Context, network, address string) (net.Listener, error),
) error {
	if !l.bindsIPv6Loopback() || *l.Address.Port == 0 {
		return nil
	}
	lis, err := bind(ctx, "tcp", ipv6LoopbackAddress(int(*l.Address.Port)))
	if err == nil {
		return lis.Close()
	}
	var inUse *PortInUseError
	if isPortInUse(err) && errors.As(l.portInUse(err), &inUse) {
		return inUse
	}
	return nil
}

func isLoopbackHost(host string) bool {
	return host == "localhost" || net.ParseIP(host).IsLoopback()
}

// answered reports whether a program already accepts the connections of this computer
// to the address of l. macOS and Windows bind a port on every interface while another
// program holds it on one of them, and that program keeps its connections.
//
// It checks only a loopback host, because another computer can answer at any other.
func (l Listener) answered(ctx context.Context) (bool, error) {
	if l.Loopback || *l.Address.Port == 0 || !isLoopbackHost(l.Address.Host) {
		return false, nil
	}
	dialer := net.Dialer{Timeout: answerTimeout}
	conn, err := dialer.DialContext(ctx, "tcp", xnet.HostPort(l.Address, 0))
	if err == nil {
		return true, conn.Close()
	}
	// No program answers, so the bind decides whether the port is free.
	return false, nil
}

// CheckPort binds the port of the Listener and lets it go, to tell whether Serve can
// bind it now. It returns a *PortInUseError when another program holds the port.
func (l Listener) CheckPort(ctx context.Context) error {
	bound, err := listen(ctx, (&net.ListenConfig{}).Listen, l)
	if err != nil {
		return err
	}
	return bound.Close()
}

// portHolder returns the name of the program that listens on port, and whether there is
// one.
func portHolder(port uint16) (name string, found bool, err error) {
	ctx, cancel := context.WithTimeout(context.Background(), holderTimeout)
	defer cancel()
	conns, err := psnet.ConnectionsWithContext(ctx, "tcp")
	if err != nil {
		return "", false, err
	}
	for _, c := range conns {
		if c.Status != "LISTEN" || c.Laddr.Port != uint32(port) || c.Pid <= 0 {
			continue
		}
		p, err := process.NewProcessWithContext(ctx, c.Pid)
		if err != nil {
			return "", true, err
		}
		name, err = p.NameWithContext(ctx)
		return name, true, err
	}
	return "", false, nil
}
