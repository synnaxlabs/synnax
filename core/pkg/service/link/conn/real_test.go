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
	"bufio"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	. "github.com/synnaxlabs/alamos/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/link/conn"
	. "github.com/synnaxlabs/x/testutil"
	xtime "github.com/synnaxlabs/x/time"
)

func serveSpeed(in net.Conn, got *atomic.Int64, mu *sync.Mutex, ages *[]time.Duration) {
	defer func() { _ = in.Close() }()
	r := bufio.NewReader(in)
	req, err := http.ReadRequest(r)
	if err != nil {
		return
	}
	if _, err := io.WriteString(
		in,
		"HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: raw\r\n\r\n",
	); err != nil {
		return
	}
	if req.URL.Path == "/upload" {
		for p := make([]byte, 64<<10); ; {
			n, err := r.Read(p)
			got.Add(int64(n))
			if err != nil {
				return
			}
		}
	}
	for {
		var p [8]byte
		if _, err := io.ReadFull(r, p[:]); err != nil {
			return
		}
		mu.Lock()
		*ages = append(
			*ages,
			time.Since(time.Unix(0, int64(binary.BigEndian.Uint64(p[:])))),
		)
		mu.Unlock()
	}
}

func cpu() time.Duration {
	var u syscall.Rusage
	Expect(syscall.Getrusage(syscall.RUSAGE_SELF, &u)).To(Succeed())
	return time.Duration(u.Utime.Nano() + u.Stime.Nano())
}

var _ = Describe("real clock", func() {
	DescribeTable(
		"speed",
		func(ctx SpecContext, megabits float64, trip time.Duration, limit string, start, most, step uint64, copies bool, warm time.Duration) {
			conn.Limits.Start, conn.Limits.Most, conn.Limits.Step = start<<10, most<<10, step<<10
			conns := make(chan *conn.Conn, 1)
			srv := httptest.NewTLSServer(
				http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					defer GinkgoRecover()
					conns <- MustSucceed(conn.Accept(w, r, xtime.Uptime))
				}),
			)
			DeferCleanup(srv.Close)
			cfg := dialTLSConfig(srv)
			l := startLine(srv.Listener.Addr().String())
			l.rate.Store(int64(megabits * 1e6 / 8))
			l.delay.Store(int64(trip / 2))
			cfg.Address = l.Addr().String()
			a := DeferClose(MustSucceed(conn.Dial(ctx, cfg)))
			var b *conn.Conn
			Eventually(conns).Should(Receive(&b))
			DeferClose(b)
			caller, lis := conn.NewCaller(
				Instrumentation("a"),
			), conn.NewListener(
				Instrumentation("b"),
			)
			var all sync.WaitGroup
			up := make(chan struct{})
			var isCut atomic.Bool
			all.Go(func() {
				_ = caller.Use(a, func() error { close(up); return nil })
				isCut.Store(true)
			})
			all.Go(func() { _ = lis.Serve(b) })
			var got atomic.Int64
			var mu sync.Mutex
			var ages []time.Duration
			all.Go(func() {
				for {
					in, err := lis.Accept()
					if err != nil {
						return
					}
					all.Go(func() { serveSpeed(in, &got, &mu, &ages) })
				}
			})
			Eventually(ctx, up).Should(BeClosed())
			open := func(path string) io.ReadWriteCloser {
				req := MustSucceed(
					http.NewRequest(http.MethodGet, "http://core"+path, nil),
				)
				req.Header.Set("Connection", "Upgrade")
				req.Header.Set("Upgrade", "raw")
				return MustSucceed(caller.RoundTrip(req)).Body.(io.ReadWriteCloser)
			}
			commands := open("/commands")
			all.Go(func() {
				for {
					if _, err := commands.Write(
						binary.BigEndian.AppendUint64(
							nil,
							uint64(time.Now().UnixNano()),
						),
					); err != nil {
						return
					}
					time.Sleep(20 * time.Millisecond)
				}
			})
			if copies {
				upload := open("/upload")
				defer func() { _ = upload.Close() }()
				all.Go(func() {
					for p := make([]byte, 256<<10); ; {
						if _, err := upload.Write(p); err != nil {
							return
						}
					}
				})
			}
			time.Sleep(warm)
			mu.Lock()
			ages = nil
			mu.Unlock()
			before, began, used := got.Load(), time.Now(), cpu()
			time.Sleep(5 * time.Second)
			took := time.Since(began).Seconds()
			mu.Lock()
			slices.Sort(ages)
			at := func(share float64) time.Duration {
				if len(ages) == 0 {
					return -1
				}
				return ages[int(share*float64(len(ages)-1))].Round(
					100 * time.Microsecond,
				)
			}
			fmt.Printf(
				"REAL %4g Mbit/s %5v copy %-5v %-18s %6.2f MB/s CPU %3.0f %% commands %3d median %v p99 %v max %v cut %v\n",
				megabits,
				trip,
				copies,
				limit,
				float64(got.Load()-before)/1e6/took,
				(cpu()-used).Seconds()/took*100,
				len(ages),
				at(0.5),
				at(0.99),
				at(1),
				isCut.Load(),
			)
			mu.Unlock()
			Expect(a.Close()).To(Succeed())
			Expect(b.Close()).To(Succeed())
			Expect(lis.Close()).To(Succeed())
			_ = commands.Close()
			all.Wait()
		},
		cases(),
	)
})

// cases returns each line with each limit, in KiB.
func cases() (entries []TableEntry) {
	for _, l := range []struct {
		megabits float64
		trip     time.Duration
	}{
		{100, time.Millisecond},
		{100, 20 * time.Millisecond},
		{100, 100 * time.Millisecond},
		{10, 100 * time.Millisecond},
	} {
		add := func(limit string, start, most, step int, copies bool, warm time.Duration) {
			entries = append(entries, Entry(
				fmt.Sprintf(
					"%g Mbit/s, %v, %s, copy %v",
					l.megabits,
					l.trip,
					limit,
					copies,
				),
				SpecTimeout(time.Minute),
				l.megabits,
				l.trip,
				limit,
				uint64(start),
				uint64(most),
				uint64(step),
				copies,
				warm,
			))
		}
		add("64 KiB", 64, 64, 0, false, time.Second)
		add("64 KiB", 64, 64, 0, true, time.Second)
		add("512 KiB", 512, 512, 0, true, time.Second)
		// 32 KiB for each round trip of 100 ms reaches 2 MiB after 6 s.
		add("grows to 2048 KiB", 64, 2048, 32, true, 7*time.Second)
	}
	return entries
}
