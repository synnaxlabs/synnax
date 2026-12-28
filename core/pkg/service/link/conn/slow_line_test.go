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
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	. "github.com/onsi/gomega"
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

// accept returns a Conn and the end of its carrier that the other host has.
func accept(g *WithT, uptime func() time.Duration) (c *conn.Conn, far net.Conn) {
	near, far := net.Pipe()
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
	return c, far
}

// TestSlowLine uses the clock of synctest, which moves only while every goroutine
// waits. So a pause of the computer cannot end the connection, only the line can.
func TestSlowLine(t *testing.T) {
	const (
		size     = 4096
		duration = 6 * time.Second
		// margin is what a pause of the host may still take on the slowest line.
		margin = 300 * time.Millisecond
	)
	for _, tc := range []struct {
		name           string
		megabits       int64
		isFullBothWays bool
	}{
		{"2 Mbit/s, full one way", 2, false},
		{"2 Mbit/s, full both ways", 2, true},
		{"10 Mbit/s, full both ways", 10, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				g := NewWithT(t)
				started := time.Now()
				uptime := func() time.Duration { return time.Since(started) }
				a, farA := accept(g, uptime)
				b, farB := accept(g, uptime)
				l := &line{}
				l.rate.Store(tc.megabits * 1e6 / 8)
				l.delay.Store(int64(50 * time.Millisecond))
				l.pumps.Go(func() { l.pump(farB, farA) })
				l.pumps.Go(func() { l.pump(farA, farB) })

				var carriers sync.WaitGroup
				ended := make(chan error, 2)
				ages := make([][]time.Duration, 2)
				carry := func(i int, from, to *conn.Conn) {
					carriers.Go(func() { sendTimes(from, size, 0, uptime) })
					carriers.Go(func() {
						var err error
						ages[i], err = receiveAges(to, size, uptime)
						ended <- err
					})
				}
				carry(0, a, b)
				if tc.isFullBothWays {
					carry(1, b, a)
				}
				time.Sleep(duration)
				synctest.Wait()
				g.Expect(ended).ToNot(Receive())
				g.Expect(a.Close()).To(Succeed())
				g.Expect(b.Close()).To(Succeed())
				carriers.Wait()
				l.pumps.Wait()
				g.Expect(ages[0]).ToNot(BeEmpty())
				g.Expect(slices.Max(slices.Concat(ages...))).
					To(BeNumerically("<", maxAge-margin))
			})
		})
	}
}
