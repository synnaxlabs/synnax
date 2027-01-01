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
	"net/netip"
	"runtime"
	"sync"
	"time"

	psnet "github.com/shirou/gopsutil/v4/net"
	"github.com/shirou/gopsutil/v4/process"
	"github.com/synnaxlabs/x/errors"
	xnet "github.com/synnaxlabs/x/net"
)

// PortInUseError is the error of an Open that cannot bind a port because another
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

// answerTimeout bounds the search for programs that already listen on a port.
const answerTimeout = time.Second

// bindFunc binds a socket: see Config.Listen.
type bindFunc = func(ctx context.Context, network, address string) (net.Listener, error)

// listen binds the port of l with bind, and then returns that socket and the ones that
// it binds on addresses, some of the keptAddresses of l. It returns a *PortInUseError
// when another program holds the port. taken is what findTaken returned for l.
func listen(
	ctx context.Context,
	bind bindFunc,
	l Listener,
	addresses []string,
	taken bool,
) (bound net.Listener, kept []net.Listener, err error) {
	if taken {
		return nil, nil, l.portInUse(ctx, nil)
	}
	if err = l.checkIPv6Loopback(ctx, bind); err != nil {
		return nil, nil, err
	}
	// They come before the port on every interface, so the Core never serves while
	// another program can still take one of them.
	if kept, err = keep(ctx, bind, addresses); err == nil {
		if bound, err = bind(ctx, "tcp", l.bindAddress()); err == nil {
			return bound, kept, nil
		}
	}
	// The search for the program that holds the port must not find these.
	if closeErr := closeAll(kept); closeErr != nil {
		return nil, nil, errors.Combine(err, closeErr)
	}
	if !isPortInUse(err) {
		return nil, nil, err
	}
	return nil, nil, l.portInUse(ctx, err)
}

// keep binds each of addresses with bind. It returns an error, and the sockets that it
// did bind, when another program holds one, also a program that does not listen on it.
// It leaves out an address that this computer does not have, such as ::1 without IPv6.
func keep(
	ctx context.Context,
	bind bindFunc,
	addresses []string,
) (kept []net.Listener, err error) {
	for _, address := range addresses {
		lis, err := bind(ctx, "tcp", address)
		if err == nil {
			kept = append(kept, lis)
		} else if isPortInUse(err) {
			return kept, err
		}
	}
	return kept, nil
}

func closeAll(listeners []net.Listener) (err error) {
	for _, l := range listeners {
		err = errors.Combine(err, l.Close())
	}
	return err
}

// portInUse returns the *PortInUseError of a port that l cannot use because of cause.
// It returns cause when the system keeps the port for itself, so no program holds it.
func (l Listener) portInUse(ctx context.Context, cause error) error {
	program, found, err := portHolder(ctx, *l.Address.Port)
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
	bind bindFunc,
) error {
	if !l.bindsIPv6Loopback() || *l.Address.Port == 0 {
		return nil
	}
	lis, err := bind(ctx, "tcp", ipv6LoopbackAddress(int(*l.Address.Port)))
	if err == nil {
		return lis.Close()
	}
	var inUse *PortInUseError
	if isPortInUse(err) && errors.As(l.portInUse(ctx, err), &inUse) {
		return inUse
	}
	return nil
}

// localAddresses returns the addresses at which programs on this computer connect to l,
// and at which another program can already accept them. There are none for the name of
// this computer on a network, or for an IP address that a router has for it, because
// another computer can answer there.
func (l Listener) localAddresses() ([]string, error) {
	if *l.Address.Port == 0 {
		return nil, nil
	}
	if l.Loopback || l.includesLoopback() {
		addresses := []string{
			xnet.HostPort(xnet.Address{Host: loopbackHost, Port: l.Address.Port}, 0),
		}
		if !l.Loopback || l.bindsIPv6Loopback() {
			addresses = append(addresses, ipv6LoopbackAddress(int(*l.Address.Port)))
		}
		return addresses, nil
	}
	ip, ok := l.hostIP()
	if !ok {
		return nil, nil
	}
	if local, err := xnet.IsLocal(ip); err != nil || !local {
		return nil, err
	}
	return []string{xnet.HostPort(l.Address, 0)}, nil
}

// includesLoopback reports whether the host of l stands for 127.0.0.1, because it is
// localhost or every interface.
func (l Listener) includesLoopback() bool {
	if l.Address.Host == "" || l.Address.Host == "localhost" {
		return true
	}
	ip, ok := l.hostIP()
	return ok && ip.IsUnspecified()
}

// hostIP returns the host of l as an IP address, and an IPv4 address in IPv6 form as
// IPv4. ok is false when the host is a name or empty.
func (l Listener) hostIP() (ip netip.Addr, ok bool) {
	ip, err := netip.ParseAddr(l.Address.Host)
	return ip.Unmap(), err == nil
}

// sharesPorts is true on a system that binds a port on every interface while another
// program holds it on one of them. That program then gets the connections to its
// interface.
const sharesPorts = runtime.GOOS == "darwin" || runtime.GOOS == "windows"

// keptAddresses returns the localAddresses of l where the Core binds them beside the
// port of l on every interface, so no other program can take the connections of this
// computer. There are none for a Listener with Loopback set, which binds only these
// addresses, and none where the system refuses such a program itself.
func (l Listener) keptAddresses() ([]string, error) {
	if !sharesPorts || l.Loopback {
		return nil, nil
	}
	return l.localAddresses()
}

// findTaken returns, for each of listeners, whether another program already accepts the
// connections of this computer to it. It finds the program that holds the port on every
// IPv4 or IPv6 interface, which macOS and Windows let the Core bind beside it. The Core
// would then take the connections of that program. A bind finds only a program on the
// same address.
//
// Call it before the Core binds a port, or the program that it finds is the Core.
func findTaken(ctx context.Context, listeners ...Listener) ([]bool, error) {
	var (
		dialer    = net.Dialer{Timeout: answerTimeout}
		addresses = make([][]string, len(listeners))
		taken     = make([]bool, len(listeners))
		wg        sync.WaitGroup
		mu        sync.Mutex
		closeErr  error
	)
	for i, l := range listeners {
		var err error
		if addresses[i], err = l.localAddresses(); err != nil {
			return nil, err
		}
	}
	for i := range listeners {
		for _, address := range addresses[i] {
			wg.Go(func() {
				conn, err := dialer.DialContext(ctx, "tcp", address)
				if err != nil {
					// No program answers, so the bind decides whether the port is free.
					return
				}
				mu.Lock()
				defer mu.Unlock()
				taken[i] = true
				closeErr = errors.Combine(closeErr, conn.Close())
			})
		}
	}
	wg.Wait()
	if closeErr != nil {
		return nil, closeErr
	}
	return taken, nil
}

// CheckPort binds the port of the Listener and lets it go, to tell whether Open can
// bind it now. It returns a *PortInUseError when another program holds the port.
func (l Listener) CheckPort(ctx context.Context) error {
	taken, err := findTaken(ctx, l)
	if err != nil {
		return err
	}
	addresses, err := l.keptAddresses()
	if err != nil {
		return err
	}
	bound, kept, err := listen(
		ctx,
		(&net.ListenConfig{}).Listen,
		l,
		addresses,
		taken[0],
	)
	if err != nil {
		return err
	}
	return errors.Combine(bound.Close(), closeAll(kept))
}

// portHolder returns the name of the program that listens on port, and whether there is
// one.
func portHolder(
	ctx context.Context,
	port uint16,
) (name string, found bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, holderTimeout)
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
