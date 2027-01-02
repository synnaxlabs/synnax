// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	opContinuation = 0x0
	opBinary       = 0x2
	opClose        = 0x8
	opPing         = 0x9
	opPong         = 0xA
)

// wsConn is the client side of a WebSocket with only what a Freighter stream needs. It
// sends a zero mask key, which RFC 6455 allows, so a frame costs no XOR.
type wsConn struct {
	conn net.Conn
	r    *bufio.Reader
	w    *bufio.Writer
}

func dialWS(ctx context.Context, rawURL, proto, caFile string) *wsConn {
	u, err := url.Parse(rawURL)
	if err != nil {
		log.Fatal(err)
	}
	var conn net.Conn
	switch proto {
	case "h1":
		conn, err = new(net.Dialer).DialContext(ctx, "tcp", u.Host)
	case "h1tls":
		cfg := tlsConfig(caFile)
		cfg.NextProtos = []string{"http/1.1"}
		dialer := tls.Dialer{Config: cfg}
		conn, err = dialer.DialContext(ctx, "tcp", u.Host)
	default:
		log.Fatalf("streams need h1 or h1tls, not %q", proto)
	}
	if err != nil {
		log.Fatal(err)
	}
	key := make([]byte, 16)
	if _, err = rand.Read(key); err != nil {
		log.Fatal(err)
	}
	req := &http.Request{
		Method: http.MethodGet,
		URL:    &url.URL{Path: u.Path},
		Host:   u.Host,
		Header: http.Header{
			"Upgrade":                {"websocket"},
			"Connection":             {"Upgrade"},
			"Sec-Websocket-Key":      {base64.StdEncoding.EncodeToString(key)},
			"Sec-Websocket-Version":  {"13"},
			"Sec-Websocket-Protocol": {"synnax.v1"},
			"Content-Type":           {"application/json"},
		},
	}
	c := &wsConn{conn: conn, r: bufio.NewReader(conn), w: bufio.NewWriter(conn)}
	if err = req.Write(c.w); err != nil {
		log.Fatal(err)
	}
	if err = c.w.Flush(); err != nil {
		log.Fatal(err)
	}
	res, err := http.ReadResponse(c.r, req)
	if err != nil {
		log.Fatal(err)
	}
	// A 101 response has no body, so draining and closing it keeps the connection.
	if _, err = io.Copy(io.Discard, res.Body); err != nil {
		log.Fatal(err)
	}
	if err = res.Body.Close(); err != nil {
		log.Fatal(err)
	}
	if res.StatusCode != http.StatusSwitchingProtocols {
		log.Fatalf("upgrade answered %d", res.StatusCode)
	}
	return c
}

func (c *wsConn) write(op byte, payload []byte) {
	header := [14]byte{0x80 | op}
	n := 2
	switch l := len(payload); {
	case l < 126:
		header[1] = 0x80 | byte(l)
	case l <= 0xFFFF:
		header[1] = 0x80 | 126
		binary.BigEndian.PutUint16(header[2:], uint16(l))
		n = 4
	default:
		header[1] = 0x80 | 127
		binary.BigEndian.PutUint64(header[2:], uint64(l))
		n = 10
	}
	// The mask key is the next 4 bytes, which stay zero.
	n += 4
	if _, err := c.w.Write(header[:n]); err != nil {
		log.Fatal(err)
	}
	if _, err := c.w.Write(payload); err != nil {
		log.Fatal(err)
	}
}

func (c *wsConn) flush() {
	if err := c.w.Flush(); err != nil {
		log.Fatal(err)
	}
}

// read returns the next data message, joined from its frames, or nil when the server
// closes the WebSocket.
func (c *wsConn) read() []byte {
	var msg []byte
	for {
		var head [2]byte
		if _, err := io.ReadFull(c.r, head[:]); err != nil {
			log.Fatal(err)
		}
		op := head[0] & 0x0F
		l := uint64(head[1] & 0x7F)
		switch l {
		case 126:
			var ext [2]byte
			if _, err := io.ReadFull(c.r, ext[:]); err != nil {
				log.Fatal(err)
			}
			l = uint64(binary.BigEndian.Uint16(ext[:]))
		case 127:
			var ext [8]byte
			if _, err := io.ReadFull(c.r, ext[:]); err != nil {
				log.Fatal(err)
			}
			l = binary.BigEndian.Uint64(ext[:])
		}
		payload := make([]byte, l)
		if _, err := io.ReadFull(c.r, payload); err != nil {
			log.Fatal(err)
		}
		switch op {
		case opClose:
			return nil
		case opPing:
			c.write(opPong, payload)
			c.flush()
			continue
		case opPong:
			continue
		case opBinary, opContinuation:
			msg = append(msg, payload...)
		default:
			log.Fatalf("unexpected opcode %d", op)
		}
		if head[0]&0x80 != 0 {
			return msg
		}
	}
}

type wsMessage struct {
	Type    string `json:"type"`
	Payload struct {
		ID      int    `json:"id"`
		Message string `json:"message"`
	} `json:"payload"`
	Error struct {
		Type string `json:"type"`
		Data string `json:"data"`
	} `json:"error"`
}

func (c *wsConn) expect(typ string) {
	raw := c.read()
	if raw == nil {
		log.Fatalf("stream closed while waiting for %q", typ)
	}
	var msg wsMessage
	if err := json.Unmarshal(raw, &msg); err != nil {
		log.Fatal(err)
	}
	if msg.Type != typ {
		log.Fatalf("got a %q message, want %q: %s", msg.Type, typ, raw)
	}
	// A stream that ends without an error closes with nil or EOF.
	if t := msg.Error.Type; t != "" && t != "nil" && t != "freighter.eof" {
		log.Fatalf("stream failed: %s", raw)
	}
}

var (
	dataMessage = []byte(
		`{"type":"data","payload":{"id":1,"message":"` +
			strings.Repeat("x", 1024) + `"}}`,
	)
	closeMessage = []byte(`{"type":"close"}`)
)

// runStream opens one stream, sends warmup and then calls messages, and returns the
// latency of each measured message and the time from the first measured message to
// the end of the stream. The stream ends only once the server has read every message.
func runStream(
	ctx context.Context,
	mode, url, proto, caFile string,
	warmup, calls int,
) ([]time.Duration, time.Duration) {
	c := dialWS(ctx, url, proto, caFile)
	defer func() {
		if err := c.conn.Close(); err != nil {
			log.Print(err)
		}
	}()
	c.expect("open")
	latencies := make([]time.Duration, 0, calls)
	var first time.Time
	for i := range warmup + calls {
		start := time.Now()
		if i == warmup {
			first = start
		}
		c.write(opBinary, dataMessage)
		if mode == "echo" {
			c.flush()
			c.expect("data")
		}
		if i >= warmup {
			latencies = append(latencies, time.Since(start))
		}
	}
	c.write(opBinary, closeMessage)
	c.flush()
	c.expect("close")
	return latencies, time.Since(first)
}

func runStreams(
	ctx context.Context,
	mode, url, proto, caFile string,
	clients, calls, warmup int,
) {
	if mode != "echo" && mode != "write" {
		log.Fatalf("unknown mode %q", mode)
	}
	if clients > calls {
		log.Fatalf("%d clients need at least as many calls, not %d", clients, calls)
	}
	results := make([][]time.Duration, clients)
	elapsed := make([]time.Duration, clients)
	var wg sync.WaitGroup
	for c := range clients {
		n := calls / clients
		if c < calls%clients {
			n++
		}
		wg.Go(func() {
			results[c], elapsed[c] = runStream(
				ctx, mode, url, proto, caFile, warmup/clients, n,
			)
		})
	}
	wg.Wait()
	latencies := slices.Concat(results...)
	slices.Sort(latencies)
	at := func(q float64) int64 {
		return latencies[int(q*float64(len(latencies)-1))].Microseconds()
	}
	rps := float64(len(latencies)) / slices.Max(elapsed).Seconds()
	if _, err := fmt.Fprintf(
		os.Stdout,
		"mode=%s proto=%s negotiated=h1 conns=0 rtt_ms=0 clients=%d calls=%d "+
			"p50_us=%d p99_us=%d p100_us=%d rps=%.0f mbps=%.1f\n",
		mode,
		proto,
		clients,
		len(latencies),
		at(0.5),
		at(0.99),
		at(1),
		rps,
		rps*float64(len(dataMessage))/1e6,
	); err != nil {
		log.Fatal(err)
	}
}
