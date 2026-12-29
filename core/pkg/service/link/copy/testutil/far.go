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
	"strconv"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/x/net"
	. "github.com/synnaxlabs/x/testutil"
)

// ServeFar opens a Core as Serve does, on a line where a round trip takes trip.
func ServeFar(ctx context.Context, name string, trip time.Duration) Core {
	GinkgoHelper()
	c := Serve(ctx, name)
	near := MustSucceed(stdnet.Listen("tcp", "127.0.0.1:0"))
	core := stdnet.JoinHostPort(
		c.address.Host, strconv.FormatUint(uint64(c.address.Port), 10),
	)
	c.address = MustSucceed(net.Parse(near.Addr().String()))
	var (
		wg    sync.WaitGroup
		mu    sync.Mutex
		conns []stdnet.Conn
	)
	wg.Go(func() {
		for {
			from, err := near.Accept()
			if err != nil {
				return
			}
			to, err := stdnet.Dial("tcp", core)
			if err != nil {
				from.Close()
				continue
			}
			mu.Lock()
			conns = append(conns, from, to)
			mu.Unlock()
			wg.Go(func() { cross(to, from, trip/2) })
			wg.Go(func() { cross(from, to, trip/2) })
		}
	})
	DeferCleanup(func() {
		Expect(near.Close()).To(Succeed())
		mu.Lock()
		for _, conn := range conns {
			conn.Close()
		}
		mu.Unlock()
		wg.Wait()
	})
	return c
}

// cross moves the bytes of from to to, each after late, and closes both at the end.
func cross(to, from stdnet.Conn, late time.Duration) {
	type chunk struct {
		data []byte
		at   time.Time
	}
	line := make(chan chunk, 1<<14)
	go func() {
		defer close(line)
		for {
			b := make([]byte, 32<<10)
			n, err := from.Read(b)
			if n > 0 {
				line <- chunk{data: b[:n], at: time.Now().Add(late)}
			}
			if err != nil {
				return
			}
		}
	}()
	for c := range line {
		time.Sleep(time.Until(c.at))
		if _, err := to.Write(c.data); err != nil {
			from.Close()
		}
	}
	to.Close()
	from.Close()
}
