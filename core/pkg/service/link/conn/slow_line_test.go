// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package conn_test

import (
	"bufio"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/synnax/pkg/service/link/conn"
)

// carrierWriter is the response of a request that came over carrier.
type carrierWriter struct {
	http.ResponseWriter
	carrier net.Conn
}

func (w carrierWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	return w.carrier, bufio.NewReadWriter(
		bufio.NewReader(w.carrier), bufio.NewWriter(w.carrier),
	), nil
}

// accept returns a Conn over near. The other host has far, the other end of near.
func accept(
	g *WithT,
	uptime func() time.Duration,
	near, far net.Conn,
) *conn.Conn {
	var answer sync.WaitGroup
	answer.Go(func() {
		b := make([]byte, 1024)
		n, err := far.Read(b)
		g.Expect(err).ToNot(HaveOccurred())
		g.Expect(string(b[:n])).To(HavePrefix("HTTP/1.1 101 "))
	})
	r := httptest.NewRequest(http.MethodGet, "/connect", http.NoBody)
	r.Header.Set("Upgrade", "synnax-link")
	c, err := conn.Accept(carrierWriter{carrier: near}, r, uptime)
	g.Expect(err).ToNot(HaveOccurred())
	answer.Wait()
	return c
}

// connect returns the two ends of a connection over l.
func connect(g *WithT, uptime func() time.Duration, l *line) (a, b *conn.Conn) {
	nearA, farA := net.Pipe()
	nearB, farB := net.Pipe()
	a, b = accept(g, uptime, nearA, farA), accept(g, uptime, nearB, farB)
	l.pumps.Go(func() { l.pump(farB, farA, &l.there) })
	l.pumps.Go(func() { l.pump(farA, farB, &l.back) })
	return a, b
}

// traffic is what one side of a connection sends: size bytes, and again after every.
type traffic struct {
	size  int
	every time.Duration
}

func (s traffic) send(w io.Writer) {
	for message := make([]byte, s.size); ; time.Sleep(s.every) {
		if _, err := w.Write(message); err != nil {
			return
		}
	}
}

// slowLine is a line of megabits per second and 50 ms in each direction, which count
// connections share.
type slowLine struct {
	megabits    float64
	count       int
	there, back traffic
}

// isCut returns true when the line ends a connection. It stands still for pause again
// and again, so a pause that no connection notices is the room that they have left.
func (s slowLine) isCut(t *testing.T, pause time.Duration) (isCut bool) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		g := NewWithT(t)
		started := time.Now()
		uptime := func() time.Duration { return time.Since(started) }
		l := &line{}
		l.rate.Store(int64(s.megabits * 1e6 / 8))
		l.delay.Store(int64(50 * time.Millisecond))
		conns := make([]*conn.Conn, 0, 2*s.count)
		var users sync.WaitGroup
		ended := make(chan error, 2*s.count)
		use := func(from, to *conn.Conn, sent traffic) {
			if sent.size > 0 {
				users.Go(func() { sent.send(from) })
			}
			users.Go(func() {
				_, err := io.Copy(io.Discard, to)
				ended <- err
			})
		}
		for range s.count {
			a, b := connect(g, uptime, l)
			use(a, b, s.there)
			use(b, a, s.back)
			conns = append(conns, a, b)
		}
		for range 12 {
			time.Sleep(700 * time.Millisecond)
			l.isHeld.Store(true)
			time.Sleep(pause)
			l.isHeld.Store(false)
		}
		synctest.Wait()
		isCut = len(ended) > 0
		for _, c := range conns {
			g.Expect(c.Close()).To(Succeed())
		}
		users.Wait()
		l.pumps.Wait()
	})
	return isCut
}

// TestSlowLine uses the clock of synctest, which moves only while every goroutine
// waits. So a pause of the computer cannot end a connection, only the line can.
func TestSlowLine(t *testing.T) {
	full := traffic{size: 4096}
	bursts := traffic{size: 256 << 10, every: 1500 * time.Millisecond}
	for _, tc := range []struct {
		name  string
		line  slowLine
		pause time.Duration
	}{
		{
			"full one way",
			slowLine{megabits: 2, count: 1, there: full},
			400 * time.Millisecond,
		},
		{
			"full both ways",
			slowLine{megabits: 2, count: 1, there: full, back: full},
			400 * time.Millisecond,
		},
		{
			"full one way, with bursts back",
			slowLine{megabits: 2, count: 1, there: full, back: bursts},
			400 * time.Millisecond,
		},
		{
			"full both ways, with two connections",
			slowLine{megabits: 3, count: 2, there: full, back: full},
			300 * time.Millisecond,
		},
		{
			"full one way, with two connections and bursts back",
			slowLine{megabits: 3, count: 2, there: full, back: bursts},
			300 * time.Millisecond,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			NewWithT(t).Expect(tc.line.isCut(t, tc.pause)).To(BeFalse())
		})
	}
}

// TestFullLine proves that a large request gets the whole line. It is copied in pieces
// of 32 KiB, and HTTP/2 puts a head of 9 bytes in front of each.
func TestFullLine(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		g := NewWithT(t)
		started := time.Now()
		uptime := func() time.Duration { return time.Since(started) }
		const bytesPerSecond = 10e6 / 8
		l := &line{}
		l.rate.Store(bytesPerSecond)
		l.delay.Store(int64(10 * time.Millisecond))
		a, b := connect(g, uptime, l)
		var users sync.WaitGroup
		users.Go(func() { traffic{size: 32<<10 + 9}.send(a) })
		const span = 10 * time.Second
		began := time.Now()
		got := 0
		for p := make([]byte, 4096); time.Since(began) < span; {
			n, err := b.Read(p)
			g.Expect(err).ToNot(HaveOccurred())
			got += n
		}
		g.Expect(a.Close()).To(Succeed())
		g.Expect(b.Close()).To(Succeed())
		users.Wait()
		l.pumps.Wait()
		g.Expect(got).To(BeNumerically(">=", 0.9*bytesPerSecond*span.Seconds()))
	})
}

// deaf is a connection that takes no more data once isDeaf is set. What came in before
// can still be read.
type deaf struct {
	net.Conn
	isDeaf atomic.Bool
}

func (d *deaf) Write(p []byte) (int, error) {
	if d.isDeaf.Load() {
		return 0, syscall.EPIPE
	}
	return d.Conn.Write(p)
}

// TestFailedWrite proves that a write that fails loses no data that still comes in.
func TestFailedWrite(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		g := NewWithT(t)
		started := time.Now()
		uptime := func() time.Duration { return time.Since(started) }
		nearA, farA := net.Pipe()
		nearB, farB := net.Pipe()
		carrier := &deaf{Conn: nearA}
		a, b := accept(g, uptime, carrier, farA), accept(g, uptime, nearB, farB)
		l := &line{}
		l.pumps.Go(func() { l.pump(farB, farA, &l.there) })
		l.pumps.Go(func() { l.pump(farA, farB, &l.back) })
		time.Sleep(200 * time.Millisecond)

		carrier.isDeaf.Store(true)
		deafened := time.Now()
		// The next beat of a fails before "done" comes in.
		time.Sleep(200 * time.Millisecond)
		_, err := b.Write([]byte("done"))
		g.Expect(err).ToNot(HaveOccurred())
		got := make([]byte, 4)
		_, err = io.ReadFull(a, got)
		g.Expect(err).ToNot(HaveOccurred())
		g.Expect(string(got)).To(Equal("done"))
		// Both ends find at the same time that the beats of a have stopped.
		_, err = a.Read(got)
		g.Expect(err).To(Or(MatchError(conn.ErrStale), beHungUp()))
		g.Expect(time.Since(deafened)).To(BeNumerically("<=", maxAge))
		g.Expect(a.Close()).To(Succeed())
		g.Expect(b.Close()).To(Succeed())
		l.pumps.Wait()
	})
}

// TestDelay proves that Calls.Delay tells the delay of the line, also between bursts of
// data, and follows a change of it.
func TestDelay(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		g := NewWithT(t)
		started := time.Now()
		uptime := func() time.Duration { return time.Since(started) }
		l := &line{}
		l.rate.Store(2e6 / 8)
		l.delay.Store(int64(50 * time.Millisecond))
		a, b := connect(g, uptime, l)
		caller := conn.NewCaller(alamos.Instrumentation{})
		_, ok := caller.Calls().Delay()
		g.Expect(ok).To(BeFalse())
		lis := conn.NewListener(alamos.Instrumentation{})
		var users sync.WaitGroup
		users.Go(func() {
			g.Expect(caller.Use(
				a, func(conn.Calls) error { return nil }, func() {},
			)).To(MatchError(net.ErrClosed))
		})
		users.Go(func() {
			g.Expect(lis.Serve(b, unchanged)).To(beHungUp())
		})
		time.Sleep(3 * time.Second)
		expect := func(want time.Duration) {
			t.Helper()
			delay, ok := caller.Calls().Delay()
			g.Expect(ok).To(BeTrue())
			g.Expect(delay).To(BeNumerically("~", want, 10*time.Millisecond))
		}
		expect(100 * time.Millisecond)
		users.Go(func() {
			far, err := lis.Accept()
			g.Expect(err).ToNot(HaveOccurred())
			// The connection ends first, so the stream is not whole.
			_, err = io.Copy(io.Discard, far)
			g.Expect(err).To(MatchError(io.ErrUnexpectedEOF))
		})
		near, err := caller.Calls().Dial(t.Context(), "tcp", "core")
		g.Expect(err).ToNot(HaveOccurred())
		users.Go(func() {
			traffic{size: 64 << 10, every: 700 * time.Millisecond}.send(near)
		})
		time.Sleep(5 * time.Second)
		expect(100 * time.Millisecond)
		l.delay.Store(int64(100 * time.Millisecond))
		time.Sleep(3 * time.Second)
		expect(200 * time.Millisecond)
		// The clock stands still while a beat crosses this line.
		l.rate.Store(0)
		l.delay.Store(0)
		time.Sleep(3 * time.Second)
		delay, ok := caller.Calls().Delay()
		g.Expect(ok).To(BeTrue())
		g.Expect(delay).To(And(
			BeNumerically(">", 0), BeNumerically("<", time.Millisecond),
		))
		g.Expect(a.Close()).To(Succeed())
		users.Wait()
		l.pumps.Wait()
		_, ok = caller.Calls().Delay()
		g.Expect(ok).To(BeFalse())
	})
}
