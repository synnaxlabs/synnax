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
	"net/http/httputil"
	"os"
	"os/exec"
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

// forward serves the neighbor behind prefix through dial.
func (c *core) forward(prefix string, dial dialFunc) {
	tr := &http.Transport{
		DialContext: dial, DisableCompression: true, MaxIdleConnsPerHost: 64,
	}
	DeferCleanup(tr.CloseIdleConnections)
	c.mux.Handle(prefix+"/", http.StripPrefix(prefix, &httputil.ReverseProxy{
		Rewrite: func(p *httputil.ProxyRequest) {
			p.Out.URL.Scheme, p.Out.URL.Host = "http", "link"
		},
		Transport:     tr,
		FlushInterval: -1,
	}))
}

// pings returns the ping settings that end a connection after 2 s of silence.
func (c check) pings() *http.HTTP2Config {
	if c != checkPings {
		return nil
	}
	return &http.HTTP2Config{SendPingTimeout: bar / 2, PingTimeout: bar / 2}
}

func (c check) wrap(conn net.Conn) net.Conn {
	switch c {
	case checkFresh:
		return newFreshConn(conn, bar)
	case checkHalf:
		return newFreshConn(conn, bar/2)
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
func (c *core) serveLink(conn net.Conn, chk check) {
	one := newLinkListener()
	srv := &http.Server{Handler: c.link, Protocols: onlyHTTP2(), HTTP2: chk.pings()}
	go func() { _ = srv.Serve(one) }()
	go func() { one.conns <- chk.wrap(conn) }()
}

// callLink opens streams on conn as the caller of a link.
func callLink(conn net.Conn, chk check) (dialFunc, error) {
	tr := &http.Transport{
		Protocols: onlyHTTP2(),
		HTTP2:     chk.pings(),
		DialContext: func(context.Context, string, string) (net.Conn, error) {
			return chk.wrap(conn), nil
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

// freshConn is a net.Conn that proves the age of the bytes it reads. Each side sends a
// beat with its own time, and the other returns it in line with its data. Data that
// follows a returned beat was sent after that beat, so it is no older than the beat. A
// read of data that could be older than limit ends the connection.
type freshConn struct {
	net.Conn
	r     *bufio.Reader
	limit time.Duration
	base  time.Time
	wmu   sync.Mutex
	// proven is the time since base of the last beat that came back, or -1.
	proven atomic.Int64
	// ready closes when this side has returned a first beat, so that its data has a
	// proof in front of it.
	ready     chan struct{}
	readyOnce sync.Once
	done      chan struct{}
	doneOnce  sync.Once
	data      chan piece
	rest      piece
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
)

var errStale = errors.New("the link is cut: no fresh bytes")

func newFreshConn(conn net.Conn, limit time.Duration) *freshConn {
	c := &freshConn{
		Conn: conn, r: bufio.NewReader(conn), limit: limit, base: time.Now(),
		ready: make(chan struct{}), done: make(chan struct{}),
		data: make(chan piece, 256),
	}
	c.proven.Store(-1)
	go c.beat()
	go c.receive()
	return c
}

func (c *freshConn) beat() {
	t := time.NewTicker(c.limit / 8)
	defer t.Stop()
	for {
		since := time.Since(c.base)
		// Before the first proof, the age of the connection is the limit.
		if since-time.Duration(max(c.proven.Load(), 0)) > c.limit {
			_ = c.Close()
			return
		}
		// A beat must not wait behind a blocked write, or the cut is never seen.
		go func() {
			if err := c.write(
				frameBeat, binary.BigEndian.AppendUint64(nil, uint64(since)),
			); err != nil {
				_ = c.Close()
			}
		}()
		select {
		case <-t.C:
		case <-c.done:
			return
		}
	}
}

func (c *freshConn) write(kind byte, p []byte) error {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	b := binary.BigEndian.AppendUint32([]byte{kind}, uint32(len(p)))
	_, err := c.Conn.Write(append(b, p...))
	return err
}

func (c *freshConn) Write(p []byte) (int, error) {
	select {
	case <-c.ready:
	case <-c.done:
		return 0, errStale
	}
	if err := c.write(frameData, p); err != nil {
		return 0, err
	}
	return len(p), nil
}

// receive answers beats and keeps data for Read. It goes on while nobody reads,
// because HTTP/2 writes before it reads.
func (c *freshConn) receive() {
	defer close(c.data)
	for {
		var head [5]byte
		if _, err := io.ReadFull(c.r, head[:]); err != nil {
			return
		}
		body := make([]byte, binary.BigEndian.Uint32(head[1:]))
		if _, err := io.ReadFull(c.r, body); err != nil {
			return
		}
		switch head[0] {
		case frameBeat:
			if err := c.write(frameEcho, body); err != nil {
				return
			}
			c.readyOnce.Do(func() { close(c.ready) })
		case frameEcho:
			c.proven.Store(int64(binary.BigEndian.Uint64(body)))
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
	c.doneOnce.Do(func() { close(c.done) })
	return c.Conn.Close()
}

// network is a TCP proxy that can hold every byte, or delay it, and closes nothing.
type network struct {
	addr string
	// heldUntil is the Unix time in nanoseconds before which nothing arrives.
	heldUntil atomic.Int64
	// delay is the one way delay in nanoseconds.
	delay atomic.Int64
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
	for {
		b := make([]byte, 16<<10)
		k, err := src.Read(b)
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
	answers := home
	if homeDials {
		answers = caller
	}
	n := startNetwork(answers.addr)
	dialed := MustSucceed(dialLink(n.addr))
	var accepted net.Conn
	Eventually(answers.upgraded).WithTimeout(5 * time.Second).Should(Receive(&accepted))
	DeferCleanup(func() {
		_ = dialed.Close()
		_ = accepted.Close()
	})
	atHome, atCaller := accepted, dialed
	if homeDials {
		atHome, atCaller = dialed, accepted
	}
	home.serveLink(atHome, chk)
	return MustSucceed(callLink(atCaller, chk)), n
}

// caller sends commands to base and keeps what became of each.
type caller struct {
	base   string
	wg     sync.WaitGroup
	mu     sync.Mutex
	sent   map[int]time.Time
	failed map[int]time.Duration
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
		if err != nil {
			c.mu.Lock()
			c.failed[id] = time.Since(now)
			c.mu.Unlock()
		}
	})
}

func postAct(base string, id int, now time.Time) error {
	res, err := http.Post(base+"/api/v1/act", "application/json", bytes.NewBufferString(
		fmt.Sprintf(`{"message":"%d","id":%d}`, now.UnixNano(), id),
	))
	if err != nil {
		return err
	}
	defer func() { _ = res.Body.Close() }()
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
	c := &caller{base: base, sent: map[int]time.Time{}, failed: map[int]time.Duration{}}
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
	for _, d := range c.failed {
		slowestFail = max(slowestFail, d)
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
			"  %d calls failed (slowest after %.2f s), of which the home had acted on %d; "+
			"acted on twice: %d\n",
		title,
		unary, count["unary"], worst["unary"].Seconds(), late["unary"],
		len(c.sent)-unary, count["stream"], worst["stream"].Seconds(), late["stream"],
		c.stream, len(c.failed), slowestFail.Seconds(), told, twice,
	)
	Expect(twice).To(BeZero())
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
			if chk == checkFresh {
				Expect(late).To(BeZero())
			}
		},
		Entry("net/http pings", checkPings),
		Entry("own check", checkFresh),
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
			m.forward("/link/a", MustSucceed(callLink(conn, chk)))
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
	c.serveLink(conn, check(os.Getenv("LINK_CHECK")))
	// The spec kills this process. The limit covers a spec that died.
	time.Sleep(2 * time.Minute)
}
