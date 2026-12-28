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
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/synnax/pkg/service/link/conn"
)

type speed struct {
	start, most, step uint64
	megabits          float64
	trip              time.Duration
	upload            bool
	// later is the rate of the line after half of the time, or 0 for no change.
	later float64
}

const half = 20 * time.Second

func (s speed) measure(t *testing.T) (out string) {
	synctest.Test(t, func(t *testing.T) {
		g := NewWithT(t)
		conn.Limits.Start, conn.Limits.Most, conn.Limits.Step = s.start, s.most, s.step
		started := time.Now()
		uptime := func() time.Duration { return time.Since(started) }
		l := &line{}
		l.rate.Store(int64(s.megabits * 1e6 / 8))
		l.delay.Store(int64(s.trip / 2))
		a, b := connect(g, uptime, l)
		caller, lis := conn.NewCaller(
			alamos.Instrumentation{},
		), conn.NewListener(
			alamos.Instrumentation{},
		)
		var all sync.WaitGroup
		up := make(chan struct{})
		var cutAt atomic.Int64
		all.Go(func() {
			_ = caller.Use(a, func() error { close(up); return nil })
			cutAt.Store(int64(time.Since(started)))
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
		<-up
		open := func(path string) io.ReadWriteCloser {
			req, _ := http.NewRequest(http.MethodGet, "http://core"+path, nil)
			req.Header.Set("Connection", "Upgrade")
			req.Header.Set("Upgrade", "raw")
			res, err := caller.RoundTrip(req)
			g.Expect(err).ToNot(HaveOccurred())
			return res.Body.(io.ReadWriteCloser)
		}
		commands := open("/commands")
		all.Go(func() {
			for {
				if _, err := commands.Write(
					binary.BigEndian.AppendUint64(nil, uint64(time.Now().UnixNano())),
				); err != nil {
					return
				}
				time.Sleep(20 * time.Millisecond)
			}
		})
		var upload io.ReadWriteCloser
		if s.upload {
			upload = open("/upload")
			all.Go(func() {
				for p := make([]byte, 256<<10); ; {
					if _, err := upload.Write(p); err != nil {
						return
					}
				}
			})
		}
		// The limit has half of the time to grow.
		take := func() string {
			mu.Lock()
			ages = nil
			mu.Unlock()
			before, began := got.Load(), time.Now()
			time.Sleep(half)
			mu.Lock()
			defer mu.Unlock()
			if cutAt.Load() != 0 {
				return fmt.Sprintf(
					"CUT after %v",
					time.Duration(cutAt.Load()).Round(time.Millisecond),
				)
			}
			slices.Sort(ages)
			return fmt.Sprintf(
				"%6.2f MB/s  commands median %4d p99 %4d max %4d ms",
				float64(got.Load()-before)/1e6/time.Since(began).Seconds(),
				ages[len(ages)/2].Milliseconds(),
				ages[len(ages)*99/100].Milliseconds(),
				ages[len(ages)-1].Milliseconds(),
			)
		}
		time.Sleep(half)
		if s.later > 0 {
			l.rate.Store(int64(s.later * 1e6 / 8))
		}
		out = take()
		_ = a.Close()
		_ = b.Close()
		_ = lis.Close()
		_ = commands.Close()
		if upload != nil {
			_ = upload.Close()
		}
		all.Wait()
		l.pumps.Wait()
	})
	return out
}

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

func TestSpeed(t *testing.T) {
	k := func(n uint64) uint64 { return n << 10 }
	fixed := func(n uint64) speed { return speed{start: k(n), most: k(n)} }
	grown := func(n uint64) speed { return speed{start: k(64), most: k(n), step: k(32)} }
	show := func(name string, s speed) { fmt.Printf("%-52s %s\n", name, s.measure(t)) }
	for _, trip := range []int{1, 20, 100} {
		for _, v := range []struct {
			name string
			s    speed
		}{
			{"no copy, 64 KiB", fixed(64)},
			{"fixed 64 KiB", fixed(64)},
			{"fixed 128 KiB", fixed(128)},
			{"fixed 256 KiB", fixed(256)},
			{"fixed 512 KiB", fixed(512)},
			{"fixed 1024 KiB", fixed(1024)},
			{"fixed 2048 KiB", fixed(2048)},
			{"grows to 512 KiB", grown(512)},
			{"grows to 1024 KiB", grown(1024)},
			{"grows to 2048 KiB", grown(2048)},
		} {
			s := v.s
			s.megabits, s.trip, s.upload = 100, time.Duration(
				trip,
			)*time.Millisecond, v.name != "no copy, 64 KiB"
			show(fmt.Sprintf("100 Mbit/s, %3d ms, %s", trip, v.name), s)
		}
	}
	for _, v := range []struct {
		name string
		s    speed
	}{
		{"fixed 64 KiB", fixed(64)}, {"fixed 256 KiB", fixed(256)}, {"grows to 512 KiB", grown(512)}, {"grows to 1024 KiB", grown(1024)}, {"grows to 2048 KiB", grown(2048)},
	} {
		for _, rate := range []float64{2, 5, 10, 20} {
			s := v.s
			s.trip, s.upload, s.megabits = 100*time.Millisecond, true, rate
			show(fmt.Sprintf("%g Mbit/s, 100 ms, %s", rate, v.name), s)
			s.megabits, s.later = 100, rate
			show(fmt.Sprintf("100 falls to %g Mbit/s, 100 ms, %s", rate, v.name), s)
		}
	}
}
