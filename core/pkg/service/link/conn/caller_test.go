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
	"context"
	"encoding/binary"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	. "github.com/synnaxlabs/alamos/testutil"
	"github.com/synnaxlabs/freighter"
	fhttp "github.com/synnaxlabs/freighter/http"
	"github.com/synnaxlabs/synnax/pkg/service/link/conn"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/testutil"
	xtime "github.com/synnaxlabs/x/time"
)

// core is a server behind a Listener and the Caller that reaches it.
type core struct {
	caller *conn.Caller
	lis    *conn.Listener
	// used and served get why the connection ended.
	used, served chan error
}

// passes is a check that finds no fault.
func passes(conn.Calls) error { return nil }

func unchanged(ctx context.Context) context.Context { return ctx }

// startCore serves handler behind a Listener with no connection.
func startCore(handler http.Handler) *core {
	GinkgoHelper()
	c := &core{
		caller: conn.NewCaller(Instrumentation("caller")),
		lis:    conn.NewListener(Instrumentation("listener")),
		used:   make(chan error, 1),
		served: make(chan error, 1),
	}
	srv := &http.Server{
		Handler:           handler,
		ConnContext:       fhttp.ConnContext,
		ReadHeaderTimeout: time.Minute,
	}
	stopped := make(chan error, 1)
	go func() { stopped <- srv.Serve(c.lis) }()
	DeferCleanup(func() {
		Expect(srv.Close()).To(Succeed())
		Eventually(stopped).Should(Receive(Or(
			MatchError(http.ErrServerClosed), MatchError(net.ErrClosed),
		)))
	})
	return c
}

// handedListener is a net.Listener that accepts each connection in conns.
type handedListener struct{ conns chan net.Conn }

// Accept implements net.Listener.
func (l handedListener) Accept() (net.Conn, error) {
	if c, ok := <-l.conns; ok {
		return c, nil
	}
	return nil, net.ErrClosed
}

// Close implements net.Listener.
func (handedListener) Close() error { return nil }

// Addr implements net.Listener.
func (handedListener) Addr() net.Addr { return &net.TCPAddr{} }

// connect carries requests from calling to serving, and waits until they pass.
func (c *core) connect(calling, serving *conn.Conn) {
	GinkgoHelper()
	go func() { c.used <- c.caller.Use(calling, passes, func() {}) }()
	go func() { c.served <- c.lis.Serve(serving, unchanged) }()
	Eventually(func() error {
		_, err := c.post(context.Background(), "/ping")
		return err
	}).Should(Succeed())
}

// post sends "open" to path and returns the answer.
func (c *core) post(ctx context.Context, path string) (string, error) {
	return postOver(ctx, c.caller.Calls(), path)
}

func postOver(ctx context.Context, calls conn.Calls, path string) (string, error) {
	req, err := http.NewRequestWithContext(
		ctx, http.MethodPost, "http://any"+path, strings.NewReader("open"),
	)
	if err != nil {
		return "", err
	}
	res, err := calls.RoundTrip(req)
	if err != nil {
		return "", err
	}
	b, err := io.ReadAll(res.Body)
	if err != nil {
		return "", err
	}
	return string(b), res.Body.Close()
}

// get copies the answer of path to client until one of them ends.
func (c *core) get(ctx context.Context, path string, client io.Writer) error {
	req, err := http.NewRequestWithContext(
		ctx, http.MethodGet, "http://any"+path, http.NoBody,
	)
	if err != nil {
		return err
	}
	res, err := c.caller.Calls().RoundTrip(req)
	if err != nil {
		return err
	}
	_, err = io.Copy(client, res.Body)
	return errors.Combine(err, res.Body.Close())
}

// upload sends zeros to path until ctx or the connection ends.
func (c *core) upload(ctx context.Context, path string) error {
	req, err := http.NewRequestWithContext(
		ctx, http.MethodPost, "http://any"+path, zeros{},
	)
	if err != nil {
		return err
	}
	res, err := c.caller.Calls().RoundTrip(req)
	if err != nil {
		return err
	}
	_, err = io.Copy(io.Discard, res.Body)
	return errors.Combine(err, res.Body.Close())
}

// exchange upgrades a request to /upgrade, and returns what comes back for each
// message, and then what follows until the server closes.
func (c *core) exchange(
	ctx context.Context,
	messages ...string,
) (answers []string, err error) {
	req, err := http.NewRequestWithContext(
		ctx, http.MethodGet, "http://any/upgrade", http.NoBody,
	)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", "echo")
	res, err := c.caller.Calls().RoundTrip(req)
	if err != nil {
		return nil, err
	}
	both, ok := res.Body.(io.ReadWriteCloser)
	if !ok {
		return nil, errors.Combine(
			errors.Newf("the server answered %s", res.Status), res.Body.Close(),
		)
	}
	for _, message := range messages {
		if _, err := both.Write([]byte(message)); err != nil {
			return nil, errors.Combine(err, both.Close())
		}
		answer := make([]byte, len(message))
		if _, err := io.ReadFull(both, answer); err != nil {
			return nil, errors.Combine(err, both.Close())
		}
		answers = append(answers, string(answer))
	}
	rest, err := io.ReadAll(res.Body)
	if err = errors.Combine(err, res.Body.Close()); err != nil {
		return nil, err
	}
	return append(answers, string(rest)), nil
}

// zeros is a body that never ends.
type zeros struct{}

func (zeros) Read(p []byte) (int, error) {
	clear(p)
	return len(p), nil
}

// errStopped is returned by a client that takes no more of an answer.
var errStopped = errors.New("the client stopped")

// stalled is a client that reads nothing more until it is closed.
type stalled chan struct{}

func (s stalled) Write([]byte) (int, error) {
	<-s
	return 0, errStopped
}

// brief is a client that goes away after so many bytes.
type brief int

func (b *brief) Write(p []byte) (int, error) {
	if *b -= brief(len(p)); *b <= 0 {
		return 0, errStopped
	}
	return len(p), nil
}

// drain reads r to its end.
func drain(r io.Reader) {
	part := make([]byte, 32<<10)
	for {
		if _, err := r.Read(part); err != nil {
			return
		}
	}
}

func echo(w http.ResponseWriter, r *http.Request) {
	GinkgoHelper()
	defer GinkgoRecover()
	b := MustSucceed(io.ReadAll(r.Body))
	Expect(w.Write([]byte(strings.ToUpper(string(b))))).To(Equal(len(b)))
}

// hold closes acted once it has read a request, and waits until its client goes away.
func hold(acted chan<- struct{}) http.HandlerFunc {
	return func(_ http.ResponseWriter, r *http.Request) {
		defer GinkgoRecover()
		Expect(io.Copy(io.Discard, r.Body)).To(BeNumerically(">", 0))
		close(acted)
		<-r.Context().Done()
	}
}

// returnBeats returns each beat that comes over c, and does nothing with other frames.
func returnBeats(c net.Conn) {
	head := make([]byte, 5)
	for {
		if _, err := io.ReadFull(c, head); err != nil {
			return
		}
		content := make([]byte, binary.BigEndian.Uint32(head[1:]))
		if _, err := io.ReadFull(c, content); err != nil {
			return
		}
		if head[0] != 1 {
			continue
		}
		head[0] = 2
		if _, err := c.Write(slices.Concat(head, content)); err != nil {
			return
		}
	}
}

var _ = Describe("Caller and Listener", func() {
	// Two Cores of different releases speak this, so never change it.
	It("Should call a peer that is not a Listener", func(ctx SpecContext) {
		dialed, accepted, _ := open(ctx, conn.DialConfig{})
		srv := &http.Server{
			Protocols:         http2Only(),
			ReadHeaderTimeout: time.Minute,
			Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				defer GinkgoRecover()
				Expect(r.Method + " " + r.URL.Path).To(Equal("POST /"))
				Expect(http.NewResponseController(w).Flush()).To(Succeed())
				req := MustSucceed(http.ReadRequest(bufio.NewReader(r.Body)))
				Expect(req.Method + " " + req.URL.Path).To(Equal("POST /ping"))
				Expect(io.ReadAll(req.Body)).To(Equal([]byte("open")))
				MustSucceed(io.WriteString(
					w, "HTTP/1.1 200 OK\r\nContent-Length: 4\r\n\r\nOPEN",
				))
			}),
		}
		l := handedListener{conns: make(chan net.Conn, 1)}
		l.conns <- accepted
		close(l.conns)
		DeferCleanup(func() {
			Expect(errors.Skip(srv.Close(), net.ErrClosed)).To(Succeed())
		})
		Expect(srv.Serve(l)).To(MatchError(net.ErrClosed))
		c := startCore(http.NotFoundHandler())
		go func() { c.used <- c.caller.Use(dialed, passes, func() {}) }()
		Eventually(func() (string, error) { return c.post(ctx, "/ping") }).
			Should(Equal("OPEN"))
	})

	DescribeTable("Should carry requests, whoever dialed",
		func(ctx SpecContext, isDialerCalling bool) {
			mux := http.NewServeMux()
			mux.HandleFunc("/ping", echo)
			mux.HandleFunc("/upgrade", func(w http.ResponseWriter, _ *http.Request) {
				defer GinkgoRecover()
				c, _ := MustSucceed2(http.NewResponseController(w).Hijack())
				Expect(c.Write([]byte("HTTP/1.1 101 Switching Protocols\r\n" +
					"Connection: Upgrade\r\nUpgrade: echo\r\n\r\n"))).ToNot(BeZero())
				Expect(io.CopyN(c, c, 8)).To(BeEquivalentTo(8))
				Expect(c.Close()).To(Succeed())
			})
			c := startCore(mux)
			dialed, accepted, _ := open(ctx, conn.DialConfig{})
			if isDialerCalling {
				c.connect(dialed, accepted)
			} else {
				c.connect(accepted, dialed)
			}
			Expect(c.post(ctx, "/ping")).To(Equal("OPEN"))
			Expect(
				c.exchange(ctx, "open", "shut"),
			).To(HaveExactElements("open", "shut", ""))
		},
		Entry("the Core that dialed calls", true),
		Entry("the Core that answered calls", false),
	)

	It("Should serve each request on the context of its connection", func(
		ctx SpecContext,
	) {
		type userKey struct{}
		c := startCore(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			defer GinkgoRecover()
			if r.Context().Value(userKey{}) == "Core A" {
				MustSucceed(io.WriteString(w, "Core A"))
			}
		}))
		dialed, accepted, _ := open(ctx, conn.DialConfig{})
		go func() { c.used <- c.caller.Use(dialed, passes, func() {}) }()
		go func() {
			c.served <- c.lis.Serve(accepted,
				func(ctx context.Context) context.Context {
					return context.WithValue(ctx, userKey{}, "Core A")
				},
			)
		}()
		Eventually(func() (string, error) { return c.post(ctx, "/user") }).
			Should(Equal("Core A"))
	})

	It("Should pass only the calls of the check before that ends", func(
		ctx SpecContext,
	) {
		c := startCore(http.HandlerFunc(echo))
		dialed, accepted, _ := open(ctx, conn.DialConfig{})
		go func() { c.served <- c.lis.Serve(accepted, unchanged) }()
		var checked, called string
		Expect(c.caller.Use(dialed, func(calls conn.Calls) (err error) {
			defer GinkgoRecover()
			Expect(c.post(ctx, "/ping")).Error().To(MatchError(conn.ErrDown))
			Expect(c.caller.Calls().Dial(ctx, "tcp", "any")).Error().
				To(MatchError(conn.ErrDown))
			checked, err = postOver(ctx, calls, "/ping")
			return err
		}, func() {
			defer GinkgoRecover()
			called = MustSucceed(c.post(ctx, "/ping"))
			Expect(dialed.Close()).To(Succeed())
		})).To(MatchError(net.ErrClosed))
		Expect([]string{checked, called}).To(Equal([]string{"OPEN", "OPEN"}))
		Eventually(c.served).Should(Receive())
	})

	It("Should end the connection when the check fails", func(ctx SpecContext) {
		c := startCore(http.HandlerFunc(echo))
		dialed, accepted, _ := open(ctx, conn.DialConfig{})
		go func() { c.served <- c.lis.Serve(accepted, unchanged) }()
		refused := errors.New("refused")
		Expect(c.caller.Use(
			dialed, func(conn.Calls) error { return refused }, func() { Fail("up") },
		)).To(MatchError(refused))
		Eventually(c.served).Should(Receive())
		Expect(c.post(ctx, "/ping")).Error().To(MatchError(conn.ErrDown))
	})

	It("Should say why the connection ended when that made the check fail", func(
		ctx SpecContext,
	) {
		c := startCore(http.HandlerFunc(echo))
		dialed, accepted, l := open(ctx, conn.DialConfig{})
		go func() { c.served <- c.lis.Serve(accepted, unchanged) }()
		unanswered := errors.New("no answer")
		Expect(c.caller.Use(dialed, func(calls conn.Calls) error {
			l.isHeld.Store(true)
			if _, err := postOver(ctx, calls, "/ping"); err != nil {
				return unanswered
			}
			return nil
		}, func() {})).To(MatchError(conn.ErrStale))
		Eventually(c.served).Should(Receive())
	})

	DescribeTable("Should say that it shuts down, whoever dialed",
		func(ctx SpecContext, isDialerCalling bool) {
			c := startCore(http.HandlerFunc(echo))
			calling, serving, _ := open(ctx, conn.DialConfig{})
			if !isDialerCalling {
				calling, serving = serving, calling
			}
			c.connect(calling, serving)
			c.lis.Leave()
			Eventually(c.used).Should(Receive(MatchError(conn.ErrShutDown)))
			Eventually(c.served).Should(Receive(MatchError(net.ErrClosed)))

			By("saying it again to a Core that connects later")
			calling, serving, _ = open(ctx, conn.DialConfig{})
			go func() { c.served <- c.lis.Serve(serving, unchanged) }()
			Expect(c.caller.Use(calling, func(calls conn.Calls) error {
				_, err := postOver(ctx, calls, "/ping")
				return err
			}, func() {})).To(MatchError(conn.ErrShutDown))
			Eventually(c.served).Should(Receive(MatchError(net.ErrClosed)))
		},
		Entry("the Core that dialed calls", true),
		Entry("the Core that answered calls", false),
	)

	It("Should not wait long to shut down when the line is dead", func(
		ctx SpecContext,
	) {
		c := startCore(http.HandlerFunc(echo))
		dialed, accepted, l := open(ctx, conn.DialConfig{})
		c.connect(dialed, accepted)
		l.isHeld.Store(true)
		left := make(chan struct{})
		go func() {
			c.lis.Leave()
			close(left)
		}()
		Eventually(left).WithTimeout(5 * maxAge).Should(BeClosed())
		Eventually(c.served).Should(Receive())
		Eventually(c.used).Should(Receive(Not(MatchError(conn.ErrShutDown))))
	})

	It("Should not wait long to shut down when the other Core does not close", func(
		ctx SpecContext,
	) {
		c := startCore(http.HandlerFunc(echo))
		serving := DeferClose(MustSucceed(
			conn.Dial(ctx, dialConfig(serveUpgrade(returnBeats))),
		))
		go func() { c.served <- c.lis.Serve(serving, unchanged) }()
		go c.lis.Leave()
		Eventually(c.served).WithTimeout(5 * maxAge).
			Should(Receive(MatchError(net.ErrClosed)))
	})

	It("Should shut down at once when no Core is connected", func(ctx SpecContext) {
		c := startCore(http.HandlerFunc(echo))
		Expect(c.lis.IsLeaving()).To(BeFalse())
		c.lis.Leave()
		Expect(c.lis.IsLeaving()).To(BeTrue())
		dialed, accepted, _ := open(ctx, conn.DialConfig{})
		Expect(accepted.Close()).To(Succeed())
		Expect(c.lis.Serve(accepted, unchanged)).To(MatchError(net.ErrClosed))
		Expect(dialed.Close()).To(Succeed())
		c.lis.Leave()
	})

	It("Should say that a request never left when no connection is up", func(
		ctx SpecContext,
	) {
		c := startCore(http.HandlerFunc(echo))
		Expect(c.post(ctx, "/ping")).Error().To(SatisfyAll(
			MatchError(conn.ErrDown), Not(MatchError(freighter.ErrInterrupted)),
		))
		Expect(
			c.caller.Calls().Dial(ctx, "tcp", "any"),
		).Error().
			To(MatchError(conn.ErrDown))
	})

	It("Should open a plain connection to the server", func(ctx SpecContext) {
		dialed, accepted, _ := open(ctx, conn.DialConfig{})
		c := startCore(http.HandlerFunc(echo))
		c.connect(dialed, accepted)
		plain := DeferClose(MustSucceed(c.caller.Calls().Dial(ctx, "tcp", "any")))
		Expect(io.WriteString(
			plain, "POST /ping HTTP/1.0\r\nContent-Length: 4\r\n\r\nopen",
		)).To(BeNumerically(">", 0))
		Expect(string(MustSucceed(io.ReadAll(plain)))).To(HaveSuffix("OPEN"))
	})

	It("Should not know the outcome of a request that the end of the connection cut",
		func(ctx SpecContext) {
			mux := http.NewServeMux()
			mux.HandleFunc("/ping", echo)
			acted := make(chan struct{})
			mux.HandleFunc("/act", hold(acted))
			c := startCore(mux)
			dialed, accepted, l := open(ctx, conn.DialConfig{})
			c.connect(dialed, accepted)
			go func() {
				<-acted
				l.cut()
			}()
			Expect(c.post(ctx, "/act")).Error().To(SatisfyAll(
				MatchError(freighter.ErrInterrupted), Not(MatchError(conn.ErrDown)),
			))
			Eventually(c.used).Should(Receive())
			Eventually(c.served).Should(Receive())
			Expect(c.post(ctx, "/ping")).Error().To(MatchError(conn.ErrDown))

			By("calling again over a new connection")
			dialed, accepted, _ = open(ctx, conn.DialConfig{})
			c.connect(dialed, accepted)
			Expect(c.post(ctx, "/ping")).To(Equal("OPEN"))
		},
	)

	It("Should return the error of a request that its caller gave up", func(
		ctx SpecContext,
	) {
		mux := http.NewServeMux()
		mux.HandleFunc("/ping", echo)
		acted := make(chan struct{})
		mux.HandleFunc("/act", hold(acted))
		c := startCore(mux)
		dialed, accepted, _ := open(ctx, conn.DialConfig{})
		c.connect(dialed, accepted)
		callCtx, cancel := context.WithCancel(ctx)
		go func() {
			<-acted
			cancel()
		}()
		Expect(c.post(callCtx, "/act")).Error().To(MatchError(context.Canceled))
		Expect(c.post(ctx, "/ping")).To(Equal("OPEN"))
	})

	It("Should go on with other requests while some readers have stopped", func(
		ctx SpecContext,
	) {
		mux := http.NewServeMux()
		mux.HandleFunc("/ping", echo)
		mux.HandleFunc("/samples", func(w http.ResponseWriter, _ *http.Request) {
			part := make([]byte, 64<<10)
			for {
				if _, err := w.Write(part); err != nil {
					return
				}
			}
		})
		// A server does not see that a client went away while it does not read.
		released := make(stalled)
		mux.HandleFunc("/hold", func(http.ResponseWriter, *http.Request) { <-released })
		c := startCore(mux)
		dialed, accepted, _ := open(ctx, conn.DialConfig{})
		c.connect(dialed, accepted)
		uploadCtx, stop := context.WithCancel(ctx)
		var clients sync.WaitGroup
		for range 16 {
			clients.Go(func() {
				defer GinkgoRecover()
				Expect(c.get(ctx, "/samples", released)).To(MatchError(errStopped))
			})
			clients.Go(func() {
				defer GinkgoRecover()
				Expect(c.upload(uploadCtx, "/hold")).To(MatchError(context.Canceled))
			})
		}
		// The end of the spec cancels ctx, so the clients must end before it.
		defer func() {
			stop()
			close(released)
			clients.Wait()
		}()
		// Long enough for the readers that stopped to fill all that they can.
		time.Sleep(maxAge)
		for range 20 {
			start := time.Now()
			Expect(c.post(ctx, "/ping")).To(Equal("OPEN"))
			Expect(time.Since(start)).To(BeNumerically("<", maxAge))
		}
	})

	It("Should hold little of an answer that nobody reads", func(ctx SpecContext) {
		mux := http.NewServeMux()
		mux.HandleFunc("/ping", echo)
		var sent atomic.Int64
		mux.HandleFunc("/samples", func(w http.ResponseWriter, _ *http.Request) {
			for {
				n, err := w.Write(make([]byte, 16<<10))
				sent.Add(int64(n))
				if err != nil {
					return
				}
			}
		})
		c := startCore(mux)
		dialed, accepted, _ := open(ctx, conn.DialConfig{})
		c.connect(dialed, accepted)
		client := make(stalled)
		ended := make(chan error, 1)
		go func() { ended <- c.get(ctx, "/samples", client) }()
		DeferCleanup(func() {
			close(client)
			Eventually(ended).Should(Receive(MatchError(errStopped)))
		})
		Eventually(sent.Load).Should(BeNumerically(">", 0))
		// A limit for each stream leaves room for the streams that are read.
		Consistently(sent.Load).WithTimeout(maxAge).
			Should(BeNumerically("<", 1<<20))
	})

	It("Should live when a reader goes away while an upload fills the line", func(
		ctx SpecContext,
	) {
		mux := http.NewServeMux()
		mux.HandleFunc("/ping", echo)
		mux.HandleFunc("/upload", func(_ http.ResponseWriter, r *http.Request) {
			drain(r.Body)
		})
		mux.HandleFunc("/live", func(w http.ResponseWriter, _ *http.Request) {
			for {
				_, err := w.Write([]byte("value"))
				if err != nil || http.NewResponseController(w).Flush() != nil {
					return
				}
				time.Sleep(100 * time.Microsecond)
			}
		})
		c := startCore(mux)
		dialed, accepted, l := open(ctx, conn.DialConfig{})
		c.connect(dialed, accepted)
		l.rate.Store(2 << 20)
		uploadCtx, stop := context.WithCancel(ctx)
		uploaded := make(chan error, 1)
		go func() { uploaded <- c.upload(uploadCtx, "/upload") }()
		for range 30 {
			Expect(c.get(ctx, "/live", new(brief(100)))).To(MatchError(errStopped))
		}
		Consistently(c.used).WithTimeout(2 * maxAge).ShouldNot(Receive())
		Expect(c.post(ctx, "/ping")).To(Equal("OPEN"))
		stop()
		Eventually(uploaded).Should(Receive(MatchError(context.Canceled)))
	})

	It("Should leave no handler behind when connections end under load", func(
		ctx SpecContext,
	) {
		c := startCore(http.HandlerFunc(echo))
		for range 20 {
			dialed, accepted, _ := open(ctx, conn.DialConfig{})
			c.connect(dialed, accepted)
			var calls sync.WaitGroup
			for range 16 {
				calls.Go(func() {
					for {
						if _, err := c.post(ctx, "/ping"); err != nil {
							return
						}
					}
				})
			}
			time.Sleep(5 * time.Millisecond)
			Expect(accepted.Close()).To(Succeed())
			Eventually(c.served).Should(Receive())
			Eventually(c.used).Should(Receive())
			calls.Wait()
		}
	})

	It("Should show the address and the TLS of the connection to the server", func(
		ctx SpecContext,
	) {
		type seen struct {
			remote string
			isTLS  bool
		}
		requests := make(chan seen, 1)
		c := startCore(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			select {
			case requests <- seen{remote: r.RemoteAddr, isTLS: fhttp.UsesTLS(r)}:
			default:
			}
		}))
		conns := make(chan *conn.Conn, 1)
		srv := httptest.NewTLSServer(http.HandlerFunc(
			func(w http.ResponseWriter, r *http.Request) {
				defer GinkgoRecover()
				conns <- MustSucceed(conn.Accept(w, r, xtime.Uptime))
			},
		))
		DeferCleanup(srv.Close)
		cfg := dialTLSConfig(srv)
		dialed := DeferClose(MustSucceed(conn.Dial(ctx, cfg)))
		var accepted *conn.Conn
		Eventually(conns).Should(Receive(&accepted))
		DeferClose(accepted)
		c.connect(dialed, accepted)
		Eventually(requests).Should(Receive(Equal(seen{
			remote: dialed.LocalAddr().String(), isTLS: true,
		})))
	})

	It("Should end its connections when the Listener closes", func(ctx SpecContext) {
		c := startCore(http.HandlerFunc(echo))
		dialed, accepted, _ := open(ctx, conn.DialConfig{})
		c.connect(dialed, accepted)
		Expect(c.lis.Close()).To(Succeed())
		Expect(c.lis.Close()).To(Succeed())
		Eventually(c.served).Should(Receive(MatchError(net.ErrClosed)))
		Eventually(c.used).Should(Receive(MatchError(io.EOF)))
		Expect(c.lis.Accept()).Error().To(MatchError(net.ErrClosed))
	})
})
