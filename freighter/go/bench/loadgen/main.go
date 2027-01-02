// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Command loadgen sends small JSON unary requests from concurrent clients and prints
// one line with the P50, P99, and P100 latency, the throughput, and the HTTP version
// the server chose. Its transport keeps connections alive with the same settings as
// the Go unary client. It can cap the connections and add a round trip of delay to
// act as a browser on a remote network. In the echo and write modes, each client
// opens one Freighter stream over a WebSocket instead: echo times a 1 KiB message
// sent and echoed back, and write sends 1 KiB messages as fast as it can.
package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

var body = []byte(`{"id":1,"message":"hello"}`)

func main() {
	url := flag.String("url", "http://127.0.0.1:9090/echo", "URL of the echo route")
	proto := flag.String(
		"proto",
		"h1",
		"h1, h1tls (HTTP/1.1 over TLS), h2c, h2, or alpn, which offers h2 and "+
			"http/1.1 over TLS as a browser does",
	)
	mode := flag.String("mode", "unary", "unary, echo, or write")
	caFile := flag.String("ca", "", "PEM certificate to trust for h2 and alpn")
	conns := flag.Int("conns", 0, "most connections to the server, or 0 for no limit")
	rtt := flag.Duration("rtt", 0, "delay added to each round trip")
	clients := flag.Int("clients", 1, "number of concurrent clients")
	calls := flag.Int("calls", 20000, "number of measured calls across all clients")
	warmup := flag.Int("warmup", 1000, "number of calls before measuring")
	flag.Parse()
	if *clients < 1 || *calls < 1 || *warmup < 0 || *conns < 0 || *rtt < 0 {
		log.Fatal(
			"clients and calls must be at least 1, and warmup, conns, and rtt at " +
				"least 0",
		)
	}
	ctx := context.Background()
	if *mode != "unary" {
		runStreams(ctx, *mode, *url, *proto, *caFile, *clients, *calls, *warmup)
		return
	}
	t := newTransport(*proto, *caFile, *clients)
	t.MaxConnsPerHost = *conns
	if *rtt > 0 {
		delayDials(t, *rtt)
	}
	client := &http.Client{Transport: t}
	run(ctx, client, *url, *clients, *warmup)
	start := time.Now()
	latencies := run(ctx, client, *url, *clients, *calls)
	elapsed := time.Since(start)
	slices.Sort(latencies)
	at := func(q float64) int64 {
		return latencies[int(q*float64(len(latencies)-1))].Microseconds()
	}
	if _, err := fmt.Fprintf(
		os.Stdout,
		"mode=unary proto=%s negotiated=%s conns=%d rtt_ms=%d clients=%d calls=%d "+
			"p50_us=%d p99_us=%d p100_us=%d rps=%.0f\n",
		*proto,
		negotiated(),
		*conns,
		rtt.Milliseconds(),
		*clients,
		len(latencies),
		at(0.5),
		at(0.99),
		at(1),
		float64(len(latencies))/elapsed.Seconds(),
	); err != nil {
		log.Fatal(err)
	}
}

// delayDials makes every connection that t dials add rtt of delay to each round trip.
func delayDials(t *http.Transport, rtt time.Duration) {
	dial := t.DialContext
	t.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		conn, err := dial(ctx, network, addr)
		if err != nil {
			return nil, err
		}
		return newDelayConn(conn, rtt), nil
	}
}

func newTransport(proto, caFile string, clients int) *http.Transport {
	t := &http.Transport{
		DialContext: (&net.Dialer{
			Timeout:   30 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		MaxIdleConns:          max(100, clients),
		MaxIdleConnsPerHost:   max(100, clients),
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: time.Second,
		Protocols:             new(http.Protocols),
	}
	switch proto {
	case "h1":
		t.Protocols.SetHTTP1(true)
	case "h2c":
		t.Protocols.SetUnencryptedHTTP2(true)
	case "h1tls":
		t.TLSClientConfig = tlsConfig(caFile)
		t.Protocols.SetHTTP1(true)
	case "h2", "alpn":
		t.TLSClientConfig = tlsConfig(caFile)
		t.Protocols.SetHTTP2(true)
		t.Protocols.SetHTTP1(proto == "alpn")
	default:
		log.Fatalf("unknown protocol %q", proto)
	}
	return t
}

// tlsConfig trusts the PEM certificate in caFile.
func tlsConfig(caFile string) *tls.Config {
	pemBytes, err := os.ReadFile(filepath.Clean(caFile))
	if err != nil {
		log.Fatal(err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pemBytes) {
		log.Fatalf("no certificate in %s", caFile)
	}
	return &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}
}

// run sends calls requests split across clients goroutines and returns the latency of
// each.
func run(
	ctx context.Context,
	client *http.Client,
	url string,
	clients, calls int,
) []time.Duration {
	results := make([][]time.Duration, clients)
	var wg sync.WaitGroup
	for c := range clients {
		n := calls / clients
		if c < calls%clients {
			n++
		}
		wg.Go(func() {
			own := make([]time.Duration, 0, n)
			for range n {
				start := time.Now()
				send(ctx, client, url)
				own = append(own, time.Since(start))
			}
			results[c] = own
		})
	}
	wg.Wait()
	return slices.Concat(results...)
}

func send(ctx context.Context, client *http.Client, url string) {
	req, err := http.NewRequestWithContext(
		ctx, http.MethodPost, url, bytes.NewReader(body),
	)
	if err != nil {
		log.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	res, err := client.Do(req)
	if err != nil {
		log.Fatal(err)
	}
	if _, err := io.Copy(io.Discard, res.Body); err != nil {
		log.Fatal(err)
	}
	if err := res.Body.Close(); err != nil {
		log.Fatal(err)
	}
	if res.StatusCode != http.StatusOK {
		log.Fatalf("status %d", res.StatusCode)
	}
	versions[min(res.ProtoMajor, len(versions)-1)].Add(1)
}

// versions counts the responses on each HTTP major version.
var versions [4]atomic.Int64

// negotiated names the HTTP versions that the responses came on.
func negotiated() string {
	var got []string
	for major := range versions {
		if versions[major].Load() > 0 {
			got = append(got, fmt.Sprintf("h%d", major))
		}
	}
	if len(got) == 0 {
		return "none"
	}
	return strings.Join(got, ",")
}

// delayConn holds each write for one round trip before it sends it, in order. Writes
// do not block, as with a socket buffer, so the delay adds to each round trip once.
type delayConn struct {
	net.Conn
	writes chan delayedWrite
	done   chan struct{}
	once   sync.Once
	err    atomic.Pointer[error]
}

type delayedWrite struct {
	b   []byte
	due time.Time
}

func newDelayConn(conn net.Conn, delay time.Duration) *delayConn {
	c := &delayConn{
		Conn:   conn,
		writes: make(chan delayedWrite, 1024),
		done:   make(chan struct{}),
	}
	go c.send(delay)
	return c
}

func (c *delayConn) Write(p []byte) (int, error) {
	if err := c.err.Load(); err != nil {
		return 0, *err
	}
	select {
	case c.writes <- delayedWrite{b: slices.Clone(p), due: time.Now()}:
		return len(p), nil
	case <-c.done:
		return 0, net.ErrClosed
	}
}

func (c *delayConn) send(delay time.Duration) {
	for {
		select {
		case w := <-c.writes:
			time.Sleep(time.Until(w.due.Add(delay)))
			if _, err := c.Conn.Write(w.b); err != nil {
				c.err.Store(&err)
				return
			}
		case <-c.done:
			return
		}
	}
}

func (c *delayConn) Close() error {
	c.once.Do(func() { close(c.done) })
	return c.Conn.Close()
}
