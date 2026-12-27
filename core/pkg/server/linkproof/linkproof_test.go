// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build !windows

package linkproof_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/http/httputil"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	ws "github.com/gorilla/websocket"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/freighter"
	fhttp "github.com/synnaxlabs/freighter/http"
	"github.com/synnaxlabs/freighter/testutil"
	"github.com/synnaxlabs/synnax/pkg/server"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/testutil"
)

func TestLinkProof(t *testing.T) {
	if os.Getenv("LINK_HOME") != "" {
		runHomeProcess()
		return
	}
	RegisterFailHandler(Fail)
	RunSpecs(t, "Link Proof Suite", SuiteConfig())
}

// bar is the most that a command may be late.
const bar = 2 * time.Second

// check is how the two ends of a link decide that it is cut.
type check string

const (
	// checkNone never ends a silent connection.
	checkNone check = "none"
	// checkPings uses the ping settings of net/http on both sides.
	checkPings check = "net/http pings"
	// checkFresh ends a connection whose bytes the reader cannot prove to be fresh.
	checkFresh check = "own check"
	// checkHalf is checkFresh with half the limit, for a path of two hops.
	checkHalf check = "own check, 1 s a hop"
	// checkPaced is checkHalf that also limits what waits on the line.
	checkPaced check = "own check, 1 s a hop, paced"
)

// act is one command that the home acted on.
type act struct {
	kind        string
	id          int
	sent, acted int64
}

func (a act) late() time.Duration { return time.Duration(a.acted - a.sent) }

// linkListener hands the streams that a neighbor opens to an ordinary HTTP server.
type linkListener struct {
	conns chan net.Conn
	done  chan struct{}
	once  sync.Once
}

func newLinkListener() *linkListener {
	return &linkListener{conns: make(chan net.Conn), done: make(chan struct{})}
}

func (l *linkListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.conns:
		return c, nil
	case <-l.done:
		return nil, net.ErrClosed
	}
}

func (l *linkListener) Close() error {
	l.once.Do(func() { close(l.done) })
	return nil
}

func (l *linkListener) Addr() net.Addr { return &net.TCPAddr{} }

type flushWriter struct{ w http.ResponseWriter }

func (f flushWriter) Write(p []byte) (int, error) {
	n, err := f.w.Write(p)
	if err == nil {
		err = http.NewResponseController(f.w).Flush()
	}
	return n, err
}

// ServeHTTP turns one HTTP/2 stream into a net.Conn for the listener.
func (l *linkListener) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	local, remote := net.Pipe()
	w.WriteHeader(http.StatusOK)
	_ = http.NewResponseController(w).Flush()
	select {
	case l.conns <- local:
	case <-l.done:
		return
	}
	go func() {
		_, _ = io.Copy(remote, r.Body)
		_ = remote.Close()
	}()
	_, _ = io.Copy(flushWriter{w}, remote)
	_ = remote.Close()
}

// core is the HTTP side of a Core: its real branch and router on a TCP port and on the
// connections of its links.
type core struct {
	mux   *http.ServeMux
	addr  string
	link  *linkListener
	close func()
	// upgraded gets each connection that a neighbor dialed and upgraded.
	upgraded chan net.Conn
}

func startCore(name string, onAct func(act)) (*core, error) {
	router, err := fhttp.NewRouter(fhttp.RouterConfig{
		Errors: errors.NewCodec(freighter.ErrorProvider(), testutil.ErrorProvider()),
	})
	if err != nil {
		return nil, err
	}
	record := func(kind string, rq testutil.Request) testutil.Response {
		sent, _ := strconv.ParseInt(rq.Message, 10, 64)
		if onAct != nil {
			onAct(act{kind: kind, id: rq.ID, sent: sent, acted: time.Now().UnixNano()})
		}
		return testutil.Response{Message: name, ID: rq.ID}
	}
	router.NewUnaryServer[testutil.Request, testutil.Response](
		"/api/v1/act",
	).BindHandler(
		func(_ context.Context, rq testutil.Request) (testutil.Response, error) {
			return record("unary", rq), nil
		},
	)
	router.NewStreamServer[testutil.Request, testutil.Response](
		"/api/v1/acts",
	).BindHandler(
		func(
			_ context.Context,
			s freighter.ServerStream[testutil.Request, testutil.Response],
		) error {
			for {
				rq, err := s.Receive()
				if err != nil {
					return errors.Skip(err, io.EOF)
				}
				if err := s.Send(record("stream", rq)); err != nil {
					return err
				}
			}
		},
	)
	c := &core{
		mux:      http.NewServeMux(),
		link:     newLinkListener(),
		upgraded: make(chan net.Conn, 1),
	}
	c.mux.HandleFunc("/connect", c.upgrade)
	c.mux.HandleFunc("/history", history)
	runCtx, cancel := context.WithCancel(context.Background())
	go func() { _ = router.Run(runCtx) }()
	branch := &server.SecureHTTPBranch{
		Router: router, Fallback: c.mux, ShutdownTimeout: time.Second,
	}
	branch.Init(server.BranchContext{})
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		cancel()
		return nil, err
	}
	c.addr = lis.Addr().String()
	go func() { _ = branch.Serve(server.BranchContext{Lis: lis}) }()
	go func() { _ = branch.Serve(server.BranchContext{Lis: c.link}) }()
	c.close = func() {
		branch.Stop()
		_ = c.link.Close()
		cancel()
	}
	return c, nil
}

// bufferedConn is a connection whose first bytes a bufio.Reader may hold.
type bufferedConn struct {
	net.Conn
	r *bufio.Reader
}

func (c bufferedConn) Read(p []byte) (int, error) { return c.r.Read(p) }

const upgradeProtocol = "synnax-link"

// upgrade takes the connection of a request on the port that serves the Console.
func (c *core) upgrade(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Upgrade") != upgradeProtocol {
		http.Error(w, "no link", http.StatusBadRequest)
		return
	}
	conn, rw, err := http.NewResponseController(w).Hijack()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	// The server set deadlines for the request.
	_ = conn.SetDeadline(time.Time{})
	if _, err = io.WriteString(conn, "HTTP/1.1 101 Switching Protocols\r\n"+
		"Connection: Upgrade\r\nUpgrade: "+upgradeProtocol+"\r\n\r\n"); err != nil {
		_ = conn.Close()
		return
	}
	c.upgraded <- bufferedConn{Conn: conn, r: rw.Reader}
}

// dialLink dials the HTTP port of a Core and keeps the connection by an upgrade.
func dialLink(addr string) (net.Conn, error) {
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequest(http.MethodGet, "http://"+addr+"/connect", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", upgradeProtocol)
	if err = req.Write(conn); err != nil {
		return nil, err
	}
	r := bufio.NewReader(conn)
	res, err := http.ReadResponse(r, req)
	if err != nil {
		return nil, err
	}
	if res.StatusCode != http.StatusSwitchingProtocols {
		return nil, errors.Newf("the upgrade got status %d", res.StatusCode)
	}
	return bufferedConn{Conn: conn, r: r}, nil
}

func mustStartCore(name string, onAct func(act)) *core {
	GinkgoHelper()
	c := MustSucceed(startCore(name, onAct))
	DeferCleanup(c.close)
	return c
}

type dialFunc func(ctx context.Context, network, addr string) (net.Conn, error)

// sending tells whether a call got as far as a connection of the link.
type sending struct{ began atomic.Bool }

type sendingKey struct{}

const (
	// statusNeverSent answers a call of which no byte went to the link.
	statusNeverSent = http.StatusBadGateway
	// statusUnknown answers a call that the home may have acted on.
	statusUnknown = http.StatusGatewayTimeout
)

// forward serves the neighbor behind prefix through dial.
func (c *core) forward(prefix string, dial dialFunc) {
	tr := &http.Transport{
		DialContext: dial, DisableCompression: true, MaxIdleConnsPerHost: 64,
	}
	DeferCleanup(tr.CloseIdleConnections)
	c.mux.Handle(prefix+"/", http.StripPrefix(prefix, &httputil.ReverseProxy{
		Rewrite: func(p *httputil.ProxyRequest) {
			p.Out.URL.Scheme, p.Out.URL.Host = "http", "link"
			st := &sending{}
			ctx := context.WithValue(p.Out.Context(), sendingKey{}, st)
			p.Out = p.Out.WithContext(httptrace.WithClientTrace(ctx,
				&httptrace.ClientTrace{
					GotConn: func(httptrace.GotConnInfo) { st.began.Store(true) },
				},
			))
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, _ error) {
			st, ok := r.Context().Value(sendingKey{}).(*sending)
			if ok && !st.began.Load() {
				w.WriteHeader(statusNeverSent)
				return
			}
			w.WriteHeader(statusUnknown)
		},
		Transport:     tr,
		FlushInterval: -1,
	}))
}

// history streams n bytes, as a read of stored samples does.
func history(w http.ResponseWriter, r *http.Request) {
	n, err := strconv.ParseInt(r.URL.Query().Get("n"), 10, 64)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	chunk := make([]byte, 64<<10)
	for n > 0 {
		k, err := w.Write(chunk[:min(n, int64(len(chunk)))])
		if err != nil {
			return
		}
		n -= int64(k)
	}
}

// http2 returns the HTTP/2 settings of one side. A window above 0 is the most bytes
// that
// the side takes before it has read them, for the connection and for each stream.
func (c check) http2(window int) *http.HTTP2Config {
	cfg := &http.HTTP2Config{
		MaxReceiveBufferPerConnection: window, MaxReceiveBufferPerStream: window,
	}
	if c == checkPings {
		cfg.SendPingTimeout, cfg.PingTimeout = bar/2, bar/2
	}
	return cfg
}

func (c check) wrap(conn net.Conn) net.Conn {
	switch c {
	case checkFresh:
		return newFreshConn(conn, bar, false)
	case checkHalf:
		return newFreshConn(conn, bar/2, false)
	case checkPaced:
		return newFreshConn(conn, bar/2, true)
	default:
		return conn
	}
}

func onlyHTTP2() *http.Protocols {
	p := new(http.Protocols)
	p.SetUnencryptedHTTP2(true)
	return p
}

// serveLink answers on conn as the home of a link. It returns at once.
func (c *core) serveLink(conn net.Conn, chk check, window int) {
	one := newLinkListener()
	srv := &http.Server{
		Handler: c.link, Protocols: onlyHTTP2(), HTTP2: chk.http2(window),
	}
	go func() { _ = srv.Serve(one) }()
	go func() { one.conns <- conn }()
}

// callLink opens streams on conn as the caller of a link.
func callLink(conn net.Conn, chk check, window int) (dialFunc, error) {
	tr := &http.Transport{
		Protocols: onlyHTTP2(),
		HTTP2:     chk.http2(window),
		DialContext: func(context.Context, string, string) (net.Conn, error) {
			return conn, nil
		},
	}
	cc, err := tr.NewClientConn(context.Background(), "http", "link:80")
	if err != nil {
		return nil, err
	}
	return func(context.Context, string, string) (net.Conn, error) {
		pr, pw := io.Pipe()
		req, err := http.NewRequest(http.MethodPost, "http://link/", pr)
		if err != nil {
			return nil, err
		}
		res, err := cc.RoundTrip(req)
		if err != nil {
			return nil, err
		}
		local, remote := net.Pipe()
		go func() {
			_, _ = io.Copy(pw, remote)
			_ = pw.Close()
		}()
		go func() {
			_, _ = io.Copy(remote, res.Body)
			_ = res.Body.Close()
			_ = remote.Close()
		}()
		return local, nil
	}, nil
}

// freshConn is a net.Conn that hands over no byte that left the other side more than
// limit ago. Each side sends a beat with its own time, and the other returns it in line
// with its data. Data that follows a returned beat was sent after that beat, so it is
// no
// older than the beat.
type freshConn struct {
	net.Conn
	r     *bufio.Reader
	limit time.Duration
	base  time.Time
	wmu   sync.Mutex
	// proven is the time since base of the last beat that came back, or -1.
	proven atomic.Int64
	// owed is the last beat of the other side that this side has not returned, or -1.
	owed atomic.Int64
	// wake asks control to return owed.
	wake chan struct{}
	// ready closes when this side has returned a first beat, so that its data has a
	// proof in front of it.
	ready     chan struct{}
	readyOnce sync.Once
	done      chan struct{}
	doneOnce  sync.Once
	data      chan piece
	rest      piece
	// pace is nil on a connection that sends as fast as the socket takes bytes.
	pace *pace
}

// pace limits the data that is on its way, so that a beat never waits long behind it.
// The limit is what the line carried lately in the shortest round trip plus a quarter
// of the age limit.
type pace struct {
	mu       sync.Mutex
	room     *sync.Cond
	slack    time.Duration
	shortest time.Duration
	window   int64
	// sent and returned count bytes of data: all, and those in front of a returned
	// beat.
	sent, returned int64
	beats          []pacedBeat
	closed         bool
}

// pacedBeat is a beat on its way, with the counts of when it left.
type pacedBeat struct{ at, sent, onWay int64 }

// minWindow is the least data that a paced connection keeps on its way.
const minWindow = 16 << 10

func newPace(limit time.Duration) *pace {
	p := &pace{slack: limit / 4, window: minWindow}
	p.room = sync.NewCond(&p.mu)
	return p
}

// take waits until n more bytes may go.
func (p *pace) take(n int64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for !p.closed && p.sent > p.returned && p.sent-p.returned+n > p.window {
		p.room.Wait()
	}
	p.sent += n
}

func (p *pace) left(at int64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.beats = append(
		p.beats,
		pacedBeat{at: at, sent: p.sent, onWay: p.sent - p.returned},
	)
}

// back takes a returned beat and sets the window from it.
func (p *pace) back(at int64, trip time.Duration) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for len(p.beats) > 0 && p.beats[0].at <= at {
		b := p.beats[0]
		p.beats = p.beats[1:]
		p.returned = b.sent
		if b.at != at {
			continue
		}
		if p.shortest == 0 || trip < p.shortest {
			p.shortest = trip
		}
		most := p.shortest + p.slack
		carried := int64(float64(b.onWay) * float64(most) / float64(trip))
		if carried > p.window || trip > most {
			p.window = max(carried, minWindow)
		}
	}
	p.room.Broadcast()
}

func (p *pace) close() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.closed = true
	p.room.Broadcast()
}

// piece is data and the time since base of the last beat that came back before it.
type piece struct {
	proven int64
	b      []byte
}

const (
	frameData = iota
	frameBeat
	frameEcho
	// maxFrame is the most data in one frame. A longer announced frame ends the
	// connection.
	maxFrame = 64 << 10
	// beatEvery is the time between two beats. It is part of the age that a reader
	// must assume.
	beatEvery = 50 * time.Millisecond
)

var errStale = errors.New("the link is cut: no fresh bytes")

func newFreshConn(conn net.Conn, limit time.Duration, paced bool) *freshConn {
	c := &freshConn{
		Conn: conn, r: bufio.NewReader(conn), limit: limit, base: time.Now(),
		wake:  make(chan struct{}, 1),
		ready: make(chan struct{}), done: make(chan struct{}),
		data: make(chan piece, 256),
	}
	c.proven.Store(-1)
	c.owed.Store(-1)
	if paced {
		c.pace = newPace(limit)
	}
	go c.control()
	go c.watch()
	go c.receive()
	return c
}

// control sends every beat and returns the beats of the other side.
func (c *freshConn) control() {
	defer func() { _ = c.Close() }()
	t := time.NewTicker(beatEvery)
	defer t.Stop()
	isBeat := true
	for {
		if owed := c.owed.Swap(-1); owed >= 0 {
			if err := c.stamp(frameEcho, owed); err != nil {
				return
			}
			c.readyOnce.Do(func() { close(c.ready) })
		}
		if isBeat {
			at := int64(time.Since(c.base))
			if c.pace != nil {
				c.pace.left(at)
			}
			if err := c.stamp(frameBeat, at); err != nil {
				return
			}
		}
		select {
		case <-t.C:
			isBeat = true
		case <-c.wake:
			isBeat = false
		case <-c.done:
			return
		}
	}
}

// watch ends the connection when nothing proves it fresh. A blocked write does not stop
// it.
func (c *freshConn) watch() {
	t := time.NewTicker(beatEvery)
	defer t.Stop()
	for {
		// Before the first proof, the age of the connection is the limit.
		if time.Since(c.base)-time.Duration(max(c.proven.Load(), 0)) > c.limit {
			_ = c.Close()
			return
		}
		select {
		case <-t.C:
		case <-c.done:
			return
		}
	}
}

func (c *freshConn) stamp(kind byte, at int64) error {
	return c.write(kind, binary.BigEndian.AppendUint64(nil, uint64(at)))
}

func (c *freshConn) write(kind byte, p []byte) error {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	b := binary.BigEndian.AppendUint32([]byte{kind}, uint32(len(p)))
	_, err := c.Conn.Write(append(b, p...))
	return err
}

func (c *freshConn) Write(p []byte) (n int, err error) {
	select {
	case <-c.ready:
	case <-c.done:
		return 0, errStale
	}
	size := maxFrame
	if c.pace != nil {
		size = minWindow
	}
	for b := range slices.Chunk(p, size) {
		if c.pace != nil {
			c.pace.take(int64(len(b)))
		}
		if err := c.write(frameData, b); err != nil {
			return n, err
		}
		n += len(b)
	}
	return n, nil
}

// receive takes frames until the connection ends. It goes on while nobody reads,
// because
// HTTP/2 writes before it reads.
func (c *freshConn) receive() {
	defer close(c.data)
	for {
		var head [5]byte
		if _, err := io.ReadFull(c.r, head[:]); err != nil {
			return
		}
		size := binary.BigEndian.Uint32(head[1:])
		if size > maxFrame || head[0] != frameData && size != 8 {
			_ = c.Close()
			return
		}
		body := make([]byte, size)
		if _, err := io.ReadFull(c.r, body); err != nil {
			return
		}
		switch head[0] {
		case frameBeat:
			c.owed.Store(int64(binary.BigEndian.Uint64(body)))
			select {
			case c.wake <- struct{}{}:
			default:
			}
		case frameEcho:
			at := int64(binary.BigEndian.Uint64(body))
			c.proven.Store(at)
			if c.pace != nil {
				c.pace.back(at, time.Since(c.base)-time.Duration(at))
			}
		case frameData:
			select {
			case c.data <- piece{proven: c.proven.Load(), b: body}:
			case <-c.done:
				return
			}
		}
	}
}

func (c *freshConn) Read(p []byte) (int, error) {
	if len(c.rest.b) == 0 {
		var ok bool
		if c.rest, ok = <-c.data; !ok {
			return 0, io.EOF
		}
	}
	if c.rest.proven < 0 ||
		time.Since(c.base)-time.Duration(c.rest.proven) > c.limit {
		_ = c.Close()
		return 0, errStale
	}
	n := copy(p, c.rest.b)
	c.rest.b = c.rest.b[n:]
	return n, nil
}

func (c *freshConn) Close() error {
	c.doneOnce.Do(func() {
		close(c.done)
		if c.pace != nil {
			c.pace.close()
		}
	})
	return c.Conn.Close()
}

// network is a TCP proxy that can hold every byte, or delay it, and closes nothing.
type network struct {
	addr string
	// heldUntil is the Unix time in nanoseconds before which nothing arrives.
	heldUntil atomic.Int64
	// delay is the one way delay in nanoseconds.
	delay atomic.Int64
	// rate is the most bytes per second in each direction, or 0 for no limit.
	rate atomic.Int64
}

func (n *network) hold(d time.Duration) {
	n.heldUntil.Store(time.Now().Add(d).UnixNano())
}

func (n *network) pump(dst, src net.Conn) {
	type held struct {
		read int64
		b    []byte
	}
	q := make(chan held, 1<<16)
	go func() {
		for p := range q {
			for {
				at := max(p.read+n.delay.Load(), n.heldUntil.Load())
				wait := time.Duration(at - time.Now().UnixNano())
				if wait <= 0 {
					break
				}
				time.Sleep(min(wait, 5*time.Millisecond))
			}
			// A side that closed takes no more bytes. The other end learns of it in
			// line.
			_, _ = dst.Write(p.b)
		}
		_ = dst.Close()
	}()
	defer close(q)
	var free time.Time
	for {
		b := make([]byte, 16<<10)
		k, err := src.Read(b)
		if rate := n.rate.Load(); rate > 0 {
			// The line takes the next bytes only when these are on it, so what waits
			// stays in the buffers of the sender.
			if now := time.Now(); free.Before(now) {
				free = now
			}
			free = free.Add(
				time.Duration(float64(k) / float64(rate) * float64(time.Second)),
			)
			time.Sleep(time.Until(free))
		}
		q <- held{read: time.Now().UnixNano(), b: b[:k]}
		if err != nil {
			return
		}
	}
}

func startNetwork(target string) *network {
	GinkgoHelper()
	n := &network{}
	lis := MustSucceed(net.Listen("tcp", "127.0.0.1:0"))
	n.addr = lis.Addr().String()
	go func() {
		for {
			a, err := lis.Accept()
			if err != nil {
				return
			}
			b, err := net.Dial("tcp", target)
			if err != nil {
				_ = a.Close()
				continue
			}
			go n.pump(b, a)
			go n.pump(a, b)
		}
	}()
	DeferCleanup(lis.Close)
	return n
}

// linkUp connects caller to home through a network and returns the dialer that the
// caller uses. homeDials tells which of them dials the HTTP port of the other.
func linkUp(caller, home *core, homeDials bool, chk check) (dialFunc, *network) {
	GinkgoHelper()
	n := startNetwork(answering(caller, home, homeDials).addr)
	l := MustSucceed(link(n, caller, home, homeDials, chk, 0))
	DeferCleanup(l.close)
	return l.dial, n
}

func answering(caller, home *core, homeDials bool) *core {
	if homeDials {
		return caller
	}
	return home
}

// openLink is one connection of a link.
type openLink struct {
	dial dialFunc
	// cut closes when the check of the caller ends the connection.
	cut   <-chan struct{}
	close func()
}

func link(
	n *network,
	caller, home *core,
	homeDials bool,
	chk check,
	window int,
) (l openLink, err error) {
	dialed, err := dialLink(n.addr)
	if err != nil {
		return l, err
	}
	var accepted net.Conn
	select {
	case accepted = <-answering(caller, home, homeDials).upgraded:
	case <-time.After(5 * time.Second):
		return l, errors.New("the other Core took no connection")
	}
	atHome, atCaller := accepted, dialed
	if homeDials {
		atHome, atCaller = dialed, accepted
	}
	atHome, atCaller = chk.wrap(atHome), chk.wrap(atCaller)
	l.close = func() {
		_ = atHome.Close()
		_ = atCaller.Close()
	}
	if fresh, ok := atCaller.(*freshConn); ok {
		l.cut = fresh.done
	}
	home.serveLink(atHome, chk, window)
	l.dial, err = callLink(atCaller, chk, window)
	return l, err
}

// keeper holds a link open and opens it again after each cut.
type keeper struct {
	mu   sync.Mutex
	link openLink
	cuts int
}

func keepLinked(
	n *network,
	caller, home *core,
	homeDials bool,
	chk check,
	window int,
) *keeper {
	GinkgoHelper()
	k := &keeper{link: MustSucceed(link(n, caller, home, homeDials, chk, window))}
	stop, ended := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(ended)
		for {
			select {
			case <-k.current().cut:
			case <-stop:
				return
			}
			k.mu.Lock()
			k.cuts++
			k.mu.Unlock()
			for {
				l, err := link(n, caller, home, homeDials, chk, window)
				if err == nil {
					k.mu.Lock()
					k.link = l
					k.mu.Unlock()
					break
				}
				if l.close != nil {
					l.close()
				}
				select {
				case <-stop:
					return
				case <-time.After(50 * time.Millisecond):
				}
			}
		}
	}()
	DeferCleanup(func() {
		close(stop)
		Eventually(ended).WithTimeout(10 * time.Second).Should(BeClosed())
		k.current().close()
	})
	return k
}

func (k *keeper) current() openLink {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.link
}

func (k *keeper) dial(ctx context.Context, network, addr string) (net.Conn, error) {
	return k.current().dial(ctx, network, addr)
}

// failure is a call that got no answer from the home.
type failure struct {
	after     time.Duration
	neverSent bool
}

// caller sends commands to base and keeps what became of each.
type caller struct {
	base   string
	wg     sync.WaitGroup
	mu     sync.Mutex
	sent   map[int]time.Time
	failed map[int]failure
	took   []time.Duration
	stream string
	next   int
}

func (c *caller) post() {
	c.mu.Lock()
	id := c.next
	c.next++
	now := time.Now()
	c.sent[id] = now
	c.mu.Unlock()
	c.wg.Go(func() {
		err := postAct(c.base, id, now)
		c.mu.Lock()
		defer c.mu.Unlock()
		if err != nil {
			c.failed[id] = failure{
				after: time.Since(now), neverSent: errors.Is(err, errNeverSent),
			}
			return
		}
		c.took = append(c.took, time.Since(now))
	})
}

var errNeverSent = errors.New("the call was never sent")

func postAct(base string, id int, now time.Time) error {
	res, err := http.Post(base+"/api/v1/act", "application/json", bytes.NewBufferString(
		fmt.Sprintf(`{"message":"%d","id":%d}`, now.UnixNano(), id),
	))
	if err != nil {
		return err
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode == statusNeverSent {
		return errNeverSent
	}
	if res.StatusCode != http.StatusOK {
		return errors.Newf("status %d", res.StatusCode)
	}
	_, err = io.Copy(io.Discard, res.Body)
	return err
}

func openStream(base string) *ws.Conn {
	GinkgoHelper()
	c, res := MustSucceed2(ws.DefaultDialer.Dial(
		strings.Replace(base, "http://", "ws://", 1)+"/api/v1/acts",
		http.Header{"Content-Type": {"application/json"}},
	))
	_ = res.Body.Close()
	var open fhttp.WSMessage[testutil.Response]
	Expect(c.ReadJSON(&open)).To(Succeed())
	Expect(open.Type).To(Equal(fhttp.WSMessageTypeOpen))
	DeferCleanup(func() { _ = c.Close() })
	return c
}

func sendAct(c *ws.Conn, id int, now time.Time) error {
	b, err := json.Marshal(fhttp.WSMessage[testutil.Request]{
		Type: fhttp.WSMessageTypeData,
		Payload: testutil.Request{
			Message: strconv.FormatInt(now.UnixNano(), 10),
			ID:      id,
		},
	})
	if err != nil {
		return err
	}
	return c.WriteMessage(ws.TextMessage, b)
}

const streamIDs = 1_000_000

// drive sends a command of each kind to base every 50 ms. It calls during after 1 s and
// goes on for 2 s after that returns.
func drive(base string, during func()) *caller {
	GinkgoHelper()
	c := &caller{base: base, sent: map[int]time.Time{}, failed: map[int]failure{}}
	conn := openStream(base)
	stop, broke := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(broke)
		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				return
			}
		}
	}()
	start := time.Now()
	c.stream = "open at the end"
	var senders sync.WaitGroup
	senders.Go(func() {
		for id := streamIDs; ; id++ {
			select {
			case <-stop:
				return
			case <-broke:
				c.stream = fmt.Sprintf(
					"broke %.1f s after the start",
					time.Since(start).Seconds(),
				)
				return
			case <-time.After(50 * time.Millisecond):
			}
			now := time.Now()
			c.mu.Lock()
			c.sent[id] = now
			c.mu.Unlock()
			if err := sendAct(conn, id, now); err != nil {
				return
			}
		}
	})
	senders.Go(func() {
		for {
			select {
			case <-stop:
				return
			case <-time.After(50 * time.Millisecond):
				c.post()
			}
		}
	})
	time.Sleep(time.Second)
	during()
	time.Sleep(2 * time.Second)
	close(stop)
	senders.Wait()
	done := make(chan struct{})
	go func() { c.wg.Wait(); close(done) }()
	Eventually(done).WithTimeout(40 * time.Second).Should(BeClosed())
	return c
}

// report prints what the home acted on and returns how many commands passed the bar.
func (c *caller) report(title string, acts []act) (tooLate int) {
	GinkgoHelper()
	var (
		worst       = map[string]time.Duration{}
		late        = map[string]int{}
		count       = map[string]int{}
		times       = map[int]int{}
		told        int
		slowestFail time.Duration
	)
	for _, a := range acts {
		count[a.kind]++
		times[a.id]++
		worst[a.kind] = max(worst[a.kind], a.late())
		if a.late() > bar {
			late[a.kind]++
			tooLate++
		}
	}
	twice := 0
	for id, n := range times {
		if n > 1 {
			twice++
		}
		if _, ok := c.failed[id]; ok {
			told++
		}
	}
	var neverSent, neverSentActed int
	for id, f := range c.failed {
		slowestFail = max(slowestFail, f.after)
		if f.neverSent {
			neverSent++
			neverSentActed += times[id]
		}
	}
	unary := 0
	for id := range c.sent {
		if id < streamIDs {
			unary++
		}
	}
	GinkgoWriter.Printf(
		"RESULT %s\n  unary : %d sent, %d acted on, latest %.2f s late, %d past 2 s\n"+
			"  stream: %d sent, %d acted on, latest %.2f s late, %d past 2 s, %s\n"+
			"  %d calls failed (slowest after %.2f s): %d never sent (home acted on %d), "+
			"%d outcome unknown (home acted on %d); acted on twice: %d\n",
		title,
		unary, count["unary"], worst["unary"].Seconds(), late["unary"],
		len(c.sent)-unary, count["stream"], worst["stream"].Seconds(), late["stream"],
		c.stream, len(c.failed), slowestFail.Seconds(), neverSent, neverSentActed,
		len(c.failed)-neverSent, told-neverSentActed, twice,
	)
	Expect(twice).To(BeZero())
	Expect(neverSentActed).To(BeZero())
	return tooLate
}

// recorder keeps the acts of a home in this process.
type recorder struct {
	mu   sync.Mutex
	acts []act
}

func (r *recorder) add(a act) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.acts = append(r.acts, a)
}

func (r *recorder) all() []act {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]act(nil), r.acts...)
}

func who(homeDials bool) string {
	if homeDials {
		return "home dialed"
	}
	return "caller dialed"
}

var _ = Describe("Proof 2: the connection", func() {
	DescribeTable("carries unary calls and streams",
		func(firstDials, secondDials bool, chk check) {
			var acts recorder
			a, m, c := mustStartCore("a", acts.add), mustStartCore("m", nil),
				mustStartCore("c", nil)
			toA, _ := linkUp(m, a, firstDials, chk)
			m.forward("/link/a", toA)
			toM, _ := linkUp(c, m, secondDials, chk)
			c.forward("/link/m", toM)
			for i, base := range []string{
				"http://" + m.addr + "/link/a", "http://" + c.addr + "/link/m/link/a",
			} {
				Expect(postAct(base, i, time.Now())).To(Succeed())
				conn := openStream(base)
				Expect(sendAct(conn, 10+i, time.Now())).To(Succeed())
				var rs fhttp.WSMessage[testutil.Response]
				Expect(conn.ReadJSON(&rs)).To(Succeed())
				Expect(
					rs.Payload,
				).To(Equal(testutil.Response{Message: "a", ID: 10 + i}))
				GinkgoWriter.Printf(
					"RESULT %d hop(s): a unary call and a stream reached the home\n",
					i+1,
				)
			}
			Expect(acts.all()).To(HaveLen(4))
		},
		Entry("each home dials, no check", true, true, checkNone),
		Entry("each caller dials, no check", false, false, checkNone),
		Entry("each home dials, net/http pings", true, true, checkPings),
		Entry("each caller dials, net/http pings", false, false, checkPings),
		Entry("each home dials, own check", true, true, checkFresh),
		Entry("each caller dials, own check", false, false, checkFresh),
		Entry("the middle dials both, own check", false, true, checkFresh),
		Entry("the middle dials neither, own check", true, false, checkFresh),
	)

	stalls := func(chk check, longest time.Duration) []TableEntry {
		var entries []TableEntry
		for _, homeDials := range []bool{true, false} {
			for _, s := range []int{1, 2, 3, 30} {
				if d := time.Duration(s) * time.Second; d <= longest {
					entries = append(entries, Entry(
						fmt.Sprintf(
							"%s, %s, %v",
							chk,
							who(homeDials),
							d,
						),
						chk,
						homeDials,
						d,
					))
				}
			}
		}
		return entries
	}
	DescribeTable("a network that stalls and then delivers late, one hop",
		func(chk check, homeDials bool, stall time.Duration) {
			var acts recorder
			a, m := mustStartCore("a", acts.add), mustStartCore("m", nil)
			toA, n := linkUp(m, a, homeDials, chk)
			m.forward("/link/a", toA)
			c := drive("http://"+m.addr+"/link/a", func() {
				n.hold(stall)
				time.Sleep(stall)
			})
			late := c.report(
				fmt.Sprintf(
					"%s, %s, stall of %v",
					chk,
					who(homeDials),
					stall,
				),
				acts.all(),
			)
			if chk != checkNone {
				Expect(late).To(BeZero())
			}
		},
		stalls(checkNone, 3*time.Second),
		stalls(checkPings, time.Minute),
		stalls(checkFresh, time.Minute),
	)

	DescribeTable("a network that slows down and never goes silent, one hop",
		func(chk check) {
			var acts recorder
			a, m := mustStartCore("a", acts.add), mustStartCore("m", nil)
			toA, n := linkUp(m, a, true, chk)
			m.forward("/link/a", toA)
			c := drive("http://"+m.addr+"/link/a", func() {
				for i := range 100 {
					n.delay.Store(int64(time.Duration(i) * 50 * time.Millisecond))
					time.Sleep(100 * time.Millisecond)
				}
			})
			late := c.report(
				fmt.Sprintf("%s, delay grows from 0 to 5 s in 10 s", chk), acts.all(),
			)
			if chk == checkHalf || chk == checkPaced {
				Expect(late).To(BeZero())
			}
		},
		Entry("net/http pings", checkPings),
		Entry("own check", checkFresh),
		Entry("own check, 1 s a hop", checkHalf),
		Entry("own check, 1 s a hop, paced", checkPaced),
	)

	DescribeTable("two hops that stall one after the other",
		func(chk check, stall time.Duration) {
			var acts recorder
			a, m, c := mustStartCore("a", acts.add), mustStartCore("m", nil),
				mustStartCore("c", nil)
			toA, near := linkUp(m, a, true, chk)
			m.forward("/link/a", toA)
			toM, far := linkUp(c, m, true, chk)
			c.forward("/link/m", toM)
			cl := drive("http://"+c.addr+"/link/m/link/a", func() {
				far.hold(stall)
				time.Sleep(stall - 100*time.Millisecond)
				near.hold(stall)
				time.Sleep(stall)
			})
			late := cl.report(
				fmt.Sprintf("%s, two hops, %v on each in turn", chk, stall), acts.all(),
			)
			if chk == checkHalf {
				Expect(late).To(BeZero())
			}
		},
		Entry("net/http pings, 1.5 s", checkPings, 1500*time.Millisecond),
		Entry("own check, 1.5 s", checkFresh, 1500*time.Millisecond),
		Entry("own check, 1 s a hop, 1.5 s", checkHalf, 1500*time.Millisecond),
		Entry("own check, 1 s a hop, 0.7 s", checkHalf, 700*time.Millisecond),
	)

	// pace returns the middle and the worst of all.
	pace := func(all []time.Duration) string {
		if len(all) == 0 {
			return "none"
		}
		slices.Sort(all)
		return fmt.Sprintf(
			"p50 %.2f s, p99 %.2f s, max %.2f s", all[len(all)/2].Seconds(),
			all[len(all)*99/100].Seconds(), all[len(all)-1].Seconds(),
		)
	}
	delays := func(acts []act) string {
		all := make([]time.Duration, len(acts))
		for i, a := range acts {
			all[i] = a.late()
		}
		return pace(all)
	}
	// command sends a unary command every 50 ms until stop closes.
	command := func(base string, stop <-chan struct{}) *caller {
		c := &caller{base: base, sent: map[int]time.Time{}, failed: map[int]failure{}}
		c.stream = "not used"
		for {
			select {
			case <-stop:
				c.wg.Wait()
				return c
			case <-time.After(50 * time.Millisecond):
				c.post()
			}
		}
	}

	DescribeTable("delay spikes on a healthy link for 60 s, 1 s for the connection",
		func(delay, spike time.Duration) {
			var acts recorder
			a, m := mustStartCore("a", acts.add), mustStartCore("m", nil)
			n := startNetwork(m.addr)
			n.delay.Store(int64(delay))
			k := keepLinked(n, m, a, true, checkHalf, 0)
			m.forward("/link/a", k.dial)
			stop := make(chan struct{})
			go func() {
				defer close(stop)
				for start := time.Now(); time.Since(start) < time.Minute; {
					time.Sleep(3 * time.Second)
					n.hold(spike)
				}
				time.Sleep(time.Second)
			}()
			c := command("http://"+m.addr+"/link/a", stop)
			title := fmt.Sprintf("spikes of %v, %v each way", spike, delay)
			c.report(title, acts.all())
			GinkgoWriter.Printf(
				"  CUTS %d; delay of a command: %s\n", k.cuts, delays(acts.all()),
			)
		},
		Entry("0.3 s, no delay", time.Duration(0), 300*time.Millisecond),
		Entry("0.5 s, no delay", time.Duration(0), 500*time.Millisecond),
		Entry("0.8 s, no delay", time.Duration(0), 800*time.Millisecond),
		Entry("0.3 s, 50 ms", 50*time.Millisecond, 300*time.Millisecond),
		Entry("0.5 s, 50 ms", 50*time.Millisecond, 500*time.Millisecond),
		Entry("0.8 s, 50 ms", 50*time.Millisecond, 800*time.Millisecond),
	)

	const mbit = 1_000_000 / 8
	// read reads n bytes of history and goes on where it was after each cut.
	read := func(base string, n int64, limit time.Duration) (got int64, breaks int) {
		start := time.Now()
		for got < n && time.Since(start) < limit {
			res, err := http.Get(fmt.Sprintf("%s/history?n=%d", base, n-got))
			if err == nil {
				if res.StatusCode == http.StatusOK {
					var k int64
					k, err = io.Copy(io.Discard, res.Body)
					got += k
				}
				_ = res.Body.Close()
			}
			if got < n {
				breaks++
				time.Sleep(50 * time.Millisecond)
			}
		}
		return got, breaks
	}
	DescribeTable("a slow line full of history on the connection of the commands",
		func(chk check, rate, after int64, window int, bytes int64) {
			var acts recorder
			a, m := mustStartCore("a", acts.add), mustStartCore("m", nil)
			n := startNetwork(m.addr)
			n.delay.Store(int64(50 * time.Millisecond))
			n.rate.Store(rate * mbit)
			k := keepLinked(n, m, a, true, chk, window)
			m.forward("/link/a", k.dial)
			base := "http://" + m.addr + "/link/a"
			stop := make(chan struct{})
			var (
				got    int64
				breaks int
				took   time.Duration
			)
			go func() {
				defer close(stop)
				time.Sleep(time.Second)
				start := time.Now()
				fall := time.AfterFunc(
					5*time.Second,
					func() { n.rate.Store(after * mbit) },
				)
				defer fall.Stop()
				got, breaks = read(base, bytes, 5*time.Minute)
				took = time.Since(start)
			}()
			c := command(base, stop)
			c.report(fmt.Sprintf(
				"%s, %d then %d Mbit/s, 50 ms each way, window %d KiB",
				chk, rate, after, window>>10,
			), acts.all())
			GinkgoWriter.Printf(
				"  CUTS %d; history: %d of %d MB in %.0f s, %.2f MB/s, broken %d times\n"+
					"  delay of a command: %s\n  round trip of a call: %s\n",
				k.cuts,
				got/1e6,
				bytes/1e6,
				took.Seconds(),
				float64(
					got,
				)/1e6/took.Seconds(),
				breaks,
				delays(acts.all()),
				pace(c.took),
			)
		},
		func(chk check, rate, after int64, window int, bytes int64) string {
			return fmt.Sprintf(
				"%s, %d then %d Mbit/s, window %d KiB, %d MB",
				chk, rate, after, window>>10, bytes/1e6,
			)
		},
		Entry(nil, checkNone, int64(10), int64(10), 0, int64(50e6)),
		Entry(nil, checkNone, int64(2), int64(2), 0, int64(50e6)),
		Entry(nil, checkHalf, int64(10), int64(10), 0, int64(50e6)),
		Entry(nil, checkHalf, int64(2), int64(2), 0, int64(50e6)),
		Entry(nil, checkHalf, int64(10), int64(10), 64<<10, int64(50e6)),
		Entry(nil, checkHalf, int64(2), int64(2), 64<<10, int64(50e6)),
		Entry(nil, checkHalf, int64(10), int64(10), 128<<10, int64(50e6)),
		Entry(nil, checkHalf, int64(2), int64(2), 128<<10, int64(50e6)),
		Entry(nil, checkHalf, int64(10), int64(10), 256<<10, int64(50e6)),
		Entry(nil, checkHalf, int64(2), int64(2), 256<<10, int64(50e6)),
		Entry(nil, checkHalf, int64(10), int64(10), 512<<10, int64(50e6)),
		Entry(nil, checkPaced, int64(100), int64(100), 0, int64(200e6)),
		Entry(nil, checkPaced, int64(10), int64(10), 0, int64(50e6)),
		Entry(nil, checkPaced, int64(2), int64(2), 0, int64(50e6)),
		Entry(nil, checkPaced, int64(10), int64(2), 0, int64(20e6)),
		Entry(nil, checkHalf, int64(10), int64(2), 128<<10, int64(20e6)),
	)

	DescribeTable("the speed that a window costs at 100 ms round trip",
		func(chk check, window int) {
			a, m := mustStartCore("a", nil), mustStartCore("m", nil)
			n := startNetwork(m.addr)
			n.delay.Store(int64(50 * time.Millisecond))
			k := keepLinked(n, m, a, true, chk, window)
			m.forward("/link/a", k.dial)
			start := time.Now()
			got, breaks := read("http://"+m.addr+"/link/a", 20e6, time.Minute)
			took := time.Since(start).Seconds()
			GinkgoWriter.Printf(
				"RESULT %s, window %d KiB, 100 ms round trip, no rate limit: %.2f MB/s "+
					"(%d MB in %.1f s), cuts %d, broken %d times\n",
				chk,
				window>>10,
				float64(got)/1e6/took,
				got/1e6,
				took,
				k.cuts,
				breaks,
			)
		},
		func(chk check, window int) string {
			return fmt.Sprintf("%s, %d KiB", chk, window>>10)
		},
		Entry(nil, checkNone, 0),
		Entry(nil, checkHalf, 0),
		Entry(nil, checkHalf, 64<<10),
		Entry(nil, checkHalf, 128<<10),
		Entry(nil, checkHalf, 256<<10),
		Entry(nil, checkHalf, 512<<10),
		Entry(nil, checkHalf, 1<<20),
		Entry(nil, checkHalf, 2<<20),
		Entry(nil, checkPaced, 0),
	)

	DescribeTable("a home whose process stops for 5 s",
		func(chk check, homeDials bool) {
			m := mustStartCore("m", nil)
			var acts recorder
			home := exec.Command(os.Args[0], "-test.run=^TestLinkProof$")
			home.Env = append(os.Environ(),
				"LINK_HOME="+m.addr,
				"LINK_CHECK="+string(chk),
				"LINK_DIAL="+strconv.FormatBool(homeDials),
			)
			out := MustSucceed(home.StdoutPipe())
			home.Stderr = GinkgoWriter
			Expect(home.Start()).To(Succeed())
			addr := make(chan string, 1)
			ended := make(chan struct{})
			go func() {
				defer close(ended)
				for s := bufio.NewScanner(out); s.Scan(); {
					var a act
					if at, ok := strings.CutPrefix(s.Text(), "ADDR "); ok {
						addr <- at
					} else if _, err := fmt.Sscanf(
						s.Text(), "ACT %s %d %d %d", &a.kind, &a.id, &a.sent, &a.acted,
					); err == nil {
						acts.add(a)
					}
				}
			}()
			DeferCleanup(func() {
				_ = home.Process.Kill()
				Eventually(ended).Should(BeClosed())
				_ = home.Wait()
			})
			var conn net.Conn
			if homeDials {
				Eventually(
					m.upgraded,
				).WithTimeout(10 * time.Second).
					Should(Receive(&conn))
			} else {
				var at string
				Eventually(addr).WithTimeout(10 * time.Second).Should(Receive(&at))
				conn = MustSucceed(dialLink(at))
			}
			DeferCleanup(func() { _ = conn.Close() })
			m.forward("/link/a", MustSucceed(callLink(chk.wrap(conn), chk, 0)))
			c := drive("http://"+m.addr+"/link/a", func() {
				Expect(home.Process.Signal(syscall.SIGSTOP)).To(Succeed())
				time.Sleep(5 * time.Second)
				Expect(home.Process.Signal(syscall.SIGCONT)).To(Succeed())
			})
			late := c.report(
				fmt.Sprintf(
					"%s, %s, home stopped for 5 s",
					chk,
					who(homeDials),
				),
				acts.all(),
			)
			if chk == checkFresh {
				Expect(late).To(BeZero())
			}
		},
		Entry("no check, home dialed", checkNone, true),
		Entry("net/http pings, home dialed", checkPings, true),
		Entry("net/http pings, caller dialed", checkPings, false),
		Entry("own check, home dialed", checkFresh, true),
		Entry("own check, caller dialed", checkFresh, false),
	)
})

// runHomeProcess is the home of a link in a process of its own. It prints each command
// that it acts on, until the spec kills it.
func runHomeProcess() {
	var mu sync.Mutex
	say := func(format string, args ...any) {
		mu.Lock()
		defer mu.Unlock()
		fmt.Printf(format+"\n", args...)
	}
	c, err := startCore("a", func(a act) {
		say("ACT %s %d %d %d", a.kind, a.id, a.sent, a.acted)
	})
	if err != nil {
		panic(err)
	}
	var conn net.Conn
	if os.Getenv("LINK_DIAL") == "true" {
		conn, err = dialLink(os.Getenv("LINK_HOME"))
	} else {
		say("ADDR %s", c.addr)
		conn = <-c.upgraded
	}
	if err != nil {
		panic(err)
	}
	chk := check(os.Getenv("LINK_CHECK"))
	c.serveLink(chk.wrap(conn), chk, 0)
	// The spec kills this process. The limit covers a spec that died.
	time.Sleep(2 * time.Minute)
}
