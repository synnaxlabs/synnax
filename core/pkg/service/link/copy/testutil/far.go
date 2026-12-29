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
	"io"
	stdnet "net"
	"time"

	. "github.com/onsi/ginkgo/v2"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
)

// ServeFar opens a Core as Serve does, on a line where a round trip takes trip.
func ServeFar(ctx context.Context, name string, trip time.Duration) Core {
	GinkgoHelper()
	return serve(ctx, testutil.NewNode(ctx), name, &line{trip: trip})
}

type crossing struct {
	data []byte
	at   time.Time
	err  error
}

// farConn gives each byte half a round trip in each direction.
type farConn struct {
	stdnet.Conn
	half    time.Duration
	in, out chan crossing
	rest    []byte
	err     error
	done    chan struct{}
}

func newFarConn(c stdnet.Conn, trip time.Duration) *farConn {
	f := &farConn{
		Conn: c, half: trip / 2, done: make(chan struct{}),
		in: make(chan crossing, 1<<14), out: make(chan crossing, 1<<14),
	}
	go func() {
		for {
			b := make([]byte, 32<<10)
			n, err := c.Read(b)
			select {
			case f.in <- crossing{data: b[:n], at: time.Now().Add(f.half), err: err}:
			case <-f.done:
				return
			}
			if err != nil {
				return
			}
		}
	}()
	go func() {
		for {
			select {
			case w := <-f.out:
				time.Sleep(time.Until(w.at))
				if _, err := c.Write(w.data); err != nil {
					return
				}
			case <-f.done:
				return
			}
		}
	}()
	return f
}

func (f *farConn) Read(b []byte) (int, error) {
	for len(f.rest) == 0 {
		if f.err != nil {
			return 0, f.err
		}
		select {
		case r := <-f.in:
			time.Sleep(time.Until(r.at))
			f.rest, f.err = r.data, r.err
		case <-f.done:
			return 0, io.ErrClosedPipe
		}
	}
	n := copy(b, f.rest)
	f.rest = f.rest[n:]
	return n, nil
}

func (f *farConn) Write(b []byte) (int, error) {
	data := append([]byte(nil), b...)
	select {
	case f.out <- crossing{data: data, at: time.Now().Add(f.half)}:
		return len(b), nil
	case <-f.done:
		return 0, io.ErrClosedPipe
	}
}

func (f *farConn) Close() error {
	select {
	case <-f.done:
	default:
		close(f.done)
	}
	return f.Conn.Close()
}
