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
	"encoding/binary"
	"fmt"
	"io"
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

func cpu() time.Duration {
	var u syscall.Rusage
	Expect(syscall.Getrusage(syscall.RUSAGE_SELF, &u)).To(Succeed())
	return time.Duration(u.Utime.Nano() + u.Stime.Nano())
}

var _ = Describe("real clock", func() {
	DescribeTable(
		"speed",
		func(ctx SpecContext, name string, throughLine bool, bytesPerSecond int64, delay time.Duration, limit uint64) {
			conn.Limits.Start, conn.Limits.Most, conn.Limits.Step = limit, limit, 0
			conns := make(chan *conn.Conn, 1)
			srv := httptest.NewTLSServer(
				http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					defer GinkgoRecover()
					conns <- MustSucceed(conn.Accept(w, r, xtime.Uptime))
				}),
			)
			DeferCleanup(srv.Close)
			cfg := dialTLSConfig(srv)
			if throughLine {
				l := startLine(srv.Listener.Addr().String())
				l.rate.Store(bytesPerSecond)
				l.delay.Store(int64(delay))
				cfg.Address = l.Addr().String()
			}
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
			all.Go(func() { _ = caller.Use(a, func() error { close(up); return nil }) })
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
			Eventually(up).Should(BeClosed())
			open := func(path string) io.ReadWriteCloser {
				req := MustSucceed(
					http.NewRequest(http.MethodGet, "http://core"+path, nil),
				)
				req.Header.Set("Connection", "Upgrade")
				req.Header.Set("Upgrade", "raw")
				return MustSucceed(caller.RoundTrip(req)).Body.(io.ReadWriteCloser)
			}
			commands, upload := open("/commands"), open("/upload")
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
			all.Go(func() {
				for p := make([]byte, 256<<10); ; {
					if _, err := upload.Write(p); err != nil {
						return
					}
				}
			})
			time.Sleep(time.Second)
			before, began, used := got.Load(), time.Now(), cpu()
			time.Sleep(10 * time.Second)
			took := time.Since(began).Seconds()
			mu.Lock()
			slices.Sort(ages)
			fmt.Printf(
				"REAL %-46s %7.2f MB/s  CPU %4.0f %%  commands median %v max %v\n",
				name,
				float64(got.Load()-before)/1e6/took,
				(cpu()-used).Seconds()/took*100,
				ages[len(ages)/2].Round(
					100*time.Microsecond,
				),
				ages[len(ages)-1].Round(100*time.Microsecond),
			)
			mu.Unlock()
			Expect(a.Close()).To(Succeed())
			Expect(b.Close()).To(Succeed())
			Expect(lis.Close()).To(Succeed())
			_ = commands.Close()
			_ = upload.Close()
			all.Wait()
		},
		Entry(
			nil,
			"no line, 64 KiB",
			false,
			int64(0),
			time.Duration(0),
			uint64(64<<10),
		),
		Entry(
			nil,
			"no line, 512 KiB",
			false,
			int64(0),
			time.Duration(0),
			uint64(512<<10),
		),
		Entry(
			nil,
			"line with no limit and no delay, 64 KiB",
			true,
			int64(0),
			time.Duration(0),
			uint64(64<<10),
		),
		Entry(
			nil,
			"100 Mbit/s, 1 ms, 64 KiB",
			true,
			int64(12.5e6),
			500*time.Microsecond,
			uint64(64<<10),
		),
		Entry(
			nil,
			"100 Mbit/s, 1 ms, 512 KiB",
			true,
			int64(12.5e6),
			500*time.Microsecond,
			uint64(512<<10),
		),
	)
})
