// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package testutil

import (
	"context"
	stdnet "net"
	"sync"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/link"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/net"
	"github.com/synnaxlabs/x/set"
	. "github.com/synnaxlabs/x/testutil"
)

// Proxy is the network between two Cores of one link.
type Proxy struct {
	// delay is the time in ns that each byte takes in one direction.
	delay  atomic.Int64
	mu     sync.Mutex
	target string
	isCut  bool
	open   set.Set[stdnet.Conn]
	ended  sync.WaitGroup
}

// LinkThrough opens a link as LinkTo does, through a Proxy that works until the end of
// the spec.
func (c *Core) LinkThrough(
	ctx context.Context,
	to Core,
	name string,
) (link.Key, *Proxy) {
	GinkgoHelper()
	p := &Proxy{
		target: net.HostPort(to.address, 0),
		open:   make(set.Set[stdnet.Conn]),
	}
	l := MustSucceed(stdnet.Listen("tcp", "127.0.0.1:0"))
	p.ended.Go(func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			p.ended.Go(func() { p.relay(conn) })
		}
	})
	DeferCleanup(func() {
		GinkgoHelper()
		Expect(l.Close()).To(Succeed())
		p.Cut()
		p.ended.Wait()
	})
	through := to
	through.address = MustSucceed(net.Parse(l.Addr().String()))
	return c.LinkTo(ctx, through, name), p
}

// SetRoundTrip sets how long a byte takes to the other Core and back.
func (p *Proxy) SetRoundTrip(d time.Duration) { p.delay.Store(int64(d / 2)) }

// Cut ends each connection and refuses new ones until Restore.
func (p *Proxy) Cut() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.isCut = true
	for conn := range p.open {
		closeConn(conn)
	}
}

// LeadTo makes each new connection go to the Core to, as after a move of its address.
func (p *Proxy) LeadTo(to Core) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.target = net.HostPort(to.address, 0)
}

// Restore accepts connections again.
func (p *Proxy) Restore() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.isCut = false
}

// closeConn closes conn, which another function of the Proxy can have closed first.
func closeConn(conn stdnet.Conn) {
	if err := conn.Close(); err != nil && !errors.Is(err, stdnet.ErrClosed) {
		GinkgoLogr.Error(err, "failed to close a connection of the proxy")
	}
}

func (p *Proxy) relay(near stdnet.Conn) {
	defer closeConn(near)
	p.mu.Lock()
	target := p.target
	p.mu.Unlock()
	far, err := stdnet.Dial("tcp", target)
	if err != nil {
		return
	}
	defer closeConn(far)
	p.mu.Lock()
	if p.isCut {
		p.mu.Unlock()
		return
	}
	p.open.Add(near, far)
	p.mu.Unlock()
	defer func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		p.open.Remove(near, far)
	}()
	var both sync.WaitGroup
	both.Go(func() { p.carry(far, near) })
	both.Go(func() { p.carry(near, far) })
	both.Wait()
}

type chunk struct {
	due  time.Time
	data []byte
}

// carry moves the bytes of src to dst, each after the delay, so that a delay does not
// lower the rate.
func (p *Proxy) carry(dst, src stdnet.Conn) {
	defer closeConn(dst)
	chunks := make(chan chunk, 1<<12)
	var reads sync.WaitGroup
	reads.Go(func() {
		defer close(chunks)
		for {
			data := make([]byte, 32<<10)
			n, err := src.Read(data)
			if n > 0 {
				chunks <- chunk{
					due:  time.Now().Add(time.Duration(p.delay.Load())),
					data: data[:n],
				}
			}
			if err != nil {
				return
			}
		}
	})
	var err error
	for c := range chunks {
		if err != nil {
			continue
		}
		time.Sleep(time.Until(c.due))
		if _, err = dst.Write(c.data); err != nil {
			closeConn(src)
		}
	}
	reads.Wait()
}
