// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package conn_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/link/conn"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/testutil"
	xtime "github.com/synnaxlabs/x/time"
	"github.com/synnaxlabs/x/validate"
)

// maxAge is the limit that a Conn promises.
const maxAge = time.Second

// line is a network between two hosts that can stop or slow down.
type line struct {
	net.Listener
	target string
	// isHeld stops all bytes, which wait in the line.
	isHeld atomic.Bool
	// rate is the bytes that pass each second, or 0 for no limit.
	rate atomic.Int64
	// delay is the time that a byte takes to cross, in nanoseconds.
	delay atomic.Int64
	// waiting is the bytes in the line, and most the highest that it was.
	waiting, most atomic.Int64
	pumps         sync.WaitGroup
	mu            sync.Mutex
	opened        []net.Conn
}

func startLine(target string) *line {
	GinkgoHelper()
	l := &line{Listener: MustSucceed(net.Listen("tcp", "127.0.0.1:0")), target: target}
	l.pumps.Go(l.accept)
	DeferCleanup(func() {
		Expect(l.Close()).To(Succeed())
		l.cut()
		l.pumps.Wait()
	})
	return l
}

func (l *line) accept() {
	for {
		in, err := l.Accept()
		if err != nil {
			return
		}
		out, err := net.Dial("tcp", l.target)
		if err != nil {
			return
		}
		l.mu.Lock()
		l.opened = append(l.opened, in, out)
		l.mu.Unlock()
		l.pumps.Go(func() { l.pump(in, out) })
		l.pumps.Go(func() { l.pump(out, in) })
	}
}

// pump copies from src to dst. Up to 4 MB wait in it, as in the buffers of a network.
func (l *line) pump(dst, src net.Conn) {
	type part struct {
		due  time.Time
		data []byte
	}
	waiting := make(chan part, 4<<20/4096)
	l.pumps.Go(func() {
		defer GinkgoRecover()
		defer hangUp(dst)
		for p := range waiting {
			time.Sleep(time.Until(p.due))
			for l.isHeld.Load() {
				time.Sleep(time.Millisecond)
			}
			if _, err := dst.Write(p.data); err != nil {
				hangUp(src)
			}
			l.waiting.Add(-int64(len(p.data)))
		}
	})
	defer close(waiting)
	// free is when the last byte that came in has left.
	var free time.Time
	for {
		b := make([]byte, 4096)
		n, err := src.Read(b)
		if n > 0 {
			now := l.waiting.Add(int64(n))
			for most := l.most.Load(); now > most; most = l.most.Load() {
				if l.most.CompareAndSwap(most, now) {
					break
				}
			}
			if start := time.Now(); free.Before(start) {
				free = start
			}
			if rate := l.rate.Load(); rate > 0 {
				free = free.Add(time.Duration(n) * time.Second / time.Duration(rate))
			}
			waiting <- part{
				due:  free.Add(time.Duration(l.delay.Load())),
				data: b[:n],
			}
		}
		if err != nil {
			return
		}
	}
}

// cut ends each connection of the line.
func (l *line) cut() {
	l.isHeld.Store(false)
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, c := range l.opened {
		hangUp(c)
	}
}

// hangUp closes c, which can be closed already.
func hangUp(c net.Conn) {
	GinkgoHelper()
	Expect(errors.Skip(c.Close(), net.ErrClosed)).To(Succeed())
}

// open returns both ends of a Conn over a line.
func open(
	ctx context.Context,
	cfg conn.DialConfig,
) (dialed, accepted *conn.Conn, l *line) {
	GinkgoHelper()
	conns := make(chan *conn.Conn, 1)
	srv := httptest.NewServer(http.HandlerFunc(
		func(w http.ResponseWriter, r *http.Request) {
			defer GinkgoRecover()
			conns <- MustSucceed(conn.Accept(w, r))
		},
	))
	DeferCleanup(srv.Close)
	l = startLine(srv.Listener.Addr().String())
	cfg.Address, cfg.URL = l.Addr().String(), "/connect"
	cfg.Errors = errors.NewCodec(validate.ErrorProvider())
	dialed = DeferClose(MustSucceed(conn.Dial(ctx, cfg)))
	Eventually(conns).Should(Receive(&accepted))
	DeferClose(accepted)
	return dialed, accepted, l
}

// sendTimes writes the time to w until it fails, each one padded to size.
func sendTimes(w io.Writer, size int, every time.Duration) {
	message := make([]byte, size)
	for {
		binary.BigEndian.PutUint64(message, uint64(xtime.Uptime()))
		if _, err := w.Write(message); err != nil {
			return
		}
		time.Sleep(every)
	}
}

// receiveAges returns the age of each message that sendTimes sent when it came out of
// r.
func receiveAges(r io.Reader, size int) (ages []time.Duration, err error) {
	message := make([]byte, size)
	for {
		if _, err := io.ReadFull(r, message); err != nil {
			return ages, err
		}
		sent := time.Duration(binary.BigEndian.Uint64(message))
		ages = append(ages, xtime.Uptime()-sent)
	}
}

var _ = Describe("Conn", func() {
	It("Should carry data both ways", func(ctx SpecContext) {
		dialed, accepted, _ := open(ctx, conn.DialConfig{})
		// More than one frame, and more than may be on the way at once.
		sent := slices.Repeat([]byte("synnax"), 200_000)
		for _, ends := range [][2]*conn.Conn{{dialed, accepted}, {accepted, dialed}} {
			written := make(chan error, 1)
			go func() {
				_, err := ends[0].Write(sent)
				written <- err
			}()
			got := make([]byte, len(sent))
			Expect(io.ReadFull(ends[1], got)).To(Equal(len(sent)))
			Expect(got).To(Equal(sent))
			Eventually(written).Should(Receive(Succeed()))
		}
	})

	It("Should stay up while no data moves", func(ctx SpecContext) {
		dialed, accepted, _ := open(ctx, conn.DialConfig{})
		time.Sleep(maxAge * 3 / 2)
		Expect(dialed.Write([]byte("late"))).To(Equal(4))
		got := make([]byte, 4)
		Expect(io.ReadFull(accepted, got)).To(Equal(4))
		Expect(string(got)).To(Equal("late"))
	})

	DescribeTable("Should hand over no byte older than its limit",
		func(ctx SpecContext, isDialerSending bool, size int, fail func(*line)) {
			dialed, accepted, l := open(ctx, conn.DialConfig{})
			sender, reader := accepted, dialed
			if isDialerSending {
				sender, reader = dialed, accepted
			}
			go sendTimes(sender, size, 5*time.Millisecond)
			var failing sync.WaitGroup
			failing.Go(func() {
				time.Sleep(300 * time.Millisecond)
				fail(l)
			})
			DeferCleanup(failing.Wait)
			ages, err := receiveAges(reader, size)
			Expect(err).To(MatchError(conn.ErrStale))
			Expect(ages).ToNot(BeEmpty())
			Expect(slices.Max(ages)).To(BeNumerically("<=", maxAge))
			// The sender finds the same, or sees that the reader closed.
			Expect(sender.Wait()).To(Or(
				MatchError(conn.ErrStale),
				MatchError(io.EOF),
				MatchError(syscall.ECONNRESET),
				MatchError(syscall.EPIPE),
			))
		},
		func() []TableEntry {
			entries := make([]TableEntry, 0, 4)
			for _, side := range []struct {
				name     string
				isDialer bool
			}{{"the Core that dialed sends", true}, {"the other Core sends", false}} {
				entries = append(entries,
					Entry("when the line stops for 3 s and comes back, and "+side.name,
						side.isDialer, 64, func(l *line) {
							l.isHeld.Store(true)
							time.Sleep(3 * maxAge)
							l.isHeld.Store(false)
						}),
					Entry(
						"when the line gets too slow, and "+side.name,
						side.isDialer,
						32<<10,
						func(l *line) { l.rate.Store(64 << 10) },
					),
				)
			}
			return entries
		}(),
	)

	It("Should live while one side does not read for a while", func(ctx SpecContext) {
		dialed, accepted, _ := open(ctx, conn.DialConfig{})
		const count = 200
		for range count {
			Expect(accepted.Write([]byte("open"))).To(Equal(4))
		}
		read := make(chan error, 1)
		go func() {
			_, err := io.CopyN(io.Discard, accepted, 4<<20)
			read <- err
		}()
		// The dialer has read nothing yet, and needs proofs to go on.
		Expect(dialed.Write(make([]byte, 4<<20))).To(Equal(4 << 20))
		Eventually(read).Should(Receive(Succeed()))
		got := make([]byte, 4*count)
		Expect(io.ReadFull(dialed, got)).To(Equal(len(got)))
		Expect(got).To(Equal(bytes.Repeat([]byte("open"), count)))
	})

	DescribeTable("Should live on a slow line that is full",
		func(ctx SpecContext, megabits int64, isFullBothWays bool) {
			dialed, accepted, l := open(ctx, conn.DialConfig{})
			l.rate.Store(megabits * 1e6 / 8)
			l.delay.Store(int64(50 * time.Millisecond))
			const size = 4096
			oldest := make(chan time.Duration, 2)
			var senders sync.WaitGroup
			carry := func(from, to *conn.Conn) {
				senders.Go(func() { sendTimes(from, size, 0) })
				senders.Go(func() {
					defer GinkgoRecover()
					ages, err := receiveAges(to, size)
					Expect(err).ToNot(MatchError(conn.ErrStale))
					oldest <- slices.Max(append(ages, 0))
				})
			}
			carry(dialed, accepted)
			if isFullBothWays {
				carry(accepted, dialed)
			}
			ended := make(chan error, 2)
			senders.Go(func() { ended <- dialed.Wait() })
			senders.Go(func() { ended <- accepted.Wait() })
			Consistently(ended).WithTimeout(6 * time.Second).ShouldNot(Receive())
			Expect(dialed.Close()).To(Succeed())
			senders.Wait()
			var age time.Duration
			Expect(oldest).To(Receive(&age))
			GinkgoWriter.Printf(
				"RESULT %d Mbit/s, full both ways: %v: oldest byte %v\n",
				megabits, isFullBothWays, age,
			)
		},
		Entry("2 Mbit/s, full one way", int64(2), false),
		Entry("2 Mbit/s, full both ways", int64(2), true),
		Entry("10 Mbit/s, full both ways", int64(10), true),
	)

	It("Should keep little data on a slow line", func(ctx SpecContext) {
		dialed, accepted, l := open(ctx, conn.DialConfig{})
		l.rate.Store(2 << 20)
		go drain(accepted)
		var writers sync.WaitGroup
		for range 8 {
			writers.Go(func() {
				defer GinkgoRecover()
				Expect(dialed.Write(make([]byte, 512<<10))).To(Equal(512 << 10))
			})
		}
		writers.Wait()
		// 128 KiB of data, and room for the heads and the beats of both ways.
		Expect(l.most.Load()).To(BeNumerically("<", 144<<10))
	})

	It("Should hand over no byte that waited while the host slept", func(
		ctx SpecContext,
	) {
		var slept atomic.Int64
		dialed, accepted, _ := open(ctx, conn.DialConfig{Uptime: func() time.Duration {
			return xtime.Uptime() + time.Duration(slept.Load())
		}})
		Expect(accepted.Write([]byte("open the valve"))).To(Equal(14))
		time.Sleep(100 * time.Millisecond)
		slept.Store(int64(10 * time.Second))
		Expect(dialed.Read(make([]byte, 14))).Error().To(MatchError(conn.ErrStale))
	})

	It("Should end when the other side closes, and hand over what came before", func(
		ctx SpecContext,
	) {
		dialed, accepted, _ := open(ctx, conn.DialConfig{})
		Expect(accepted.Write([]byte("done"))).To(Equal(4))
		Expect(accepted.Close()).To(Succeed())
		Expect(accepted.Wait()).To(MatchError(net.ErrClosed))
		Expect(dialed.Wait()).To(MatchError(io.EOF))
		Expect(io.ReadAtLeast(dialed, make([]byte, 4), 4)).To(Equal(4))
		Expect(dialed.Read(make([]byte, 4))).Error().To(MatchError(io.EOF))
		Expect(dialed.Write([]byte("more"))).Error().To(MatchError(io.EOF))
	})

	DescribeTable("Should end on a frame that no Conn sends",
		func(ctx SpecContext, frame []byte) {
			dialed := DeferClose(MustSucceed(conn.Dial(ctx, dialConfig(serveUpgrade(
				func(c net.Conn) { Expect(c.Write(frame)).To(Equal(len(frame))) },
			)))))
			Expect(
				dialed.Wait(),
			).To(MatchError(ContainSubstring("got a frame of kind")))
		},
		Entry("of an unknown kind", []byte{9, 0, 0, 0, 0}),
		Entry("with too much data", []byte{0, 0xff, 0, 0, 0}),
		Entry("with a beat that is too short", []byte{1, 0, 0, 0, 1, 0}),
	)

	It("Should refuse deadlines", func(ctx SpecContext) {
		dialed, _, _ := open(ctx, conn.DialConfig{})
		Expect(dialed.SetDeadline(time.Now())).To(MatchError(os.ErrNoDeadline))
		Expect(dialed.SetReadDeadline(time.Now())).To(MatchError(os.ErrNoDeadline))
		Expect(dialed.SetWriteDeadline(time.Now())).To(MatchError(os.ErrNoDeadline))
	})

	It("Should give the connection that carries it", func(ctx SpecContext) {
		dialed, _, l := open(ctx, conn.DialConfig{})
		Expect(dialed.NetConn().RemoteAddr()).To(Equal(l.Addr()))
	})
})
