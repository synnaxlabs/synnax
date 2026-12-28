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
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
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
)

// core is a server behind a Listener and the Caller that reaches it.
type core struct {
	caller *conn.Caller
	lis    *conn.Listener
	// used and served get why the connection ended.
	used, served chan error
}

// startCore serves handler behind a Listener with no connection.
func startCore(handler http.Handler) *core {
	GinkgoHelper()
	c := &core{
		caller: conn.NewCaller(Instrumentation("caller")),
		lis:    conn.NewListener(Instrumentation("listener")),
		used:   make(chan error, 1),
		served: make(chan error, 1),
	}
	srv := &http.Server{Handler: handler, ConnContext: fhttp.ConnContext}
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

// connect carries requests from calling to serving, and waits until they pass.
func (c *core) connect(calling, serving *conn.Conn) {
	GinkgoHelper()
	go func() { c.used <- c.caller.Use(calling, func() error { return nil }) }()
	go func() { c.served <- c.lis.Serve(serving) }()
	Eventually(func() error {
		req := httptest.NewRequest(http.MethodGet, "http://a/ping", http.NoBody)
		res, err := c.caller.RoundTrip(req)
		if err != nil {
			return err
		}
		return res.Body.Close()
	}).Should(Succeed())
}

func (c *core) post(ctx context.Context, path, body string) (string, error) {
	req, err := http.NewRequestWithContext(
		ctx, http.MethodPost, "http://any"+path, strings.NewReader(body),
	)
	if err != nil {
		return "", err
	}
	res, err := c.caller.RoundTrip(req)
	if err != nil {
		return "", err
	}
	b, err := io.ReadAll(res.Body)
	if err != nil {
		return "", err
	}
	return string(b), res.Body.Close()
}

// zeros is a body that never ends.
type zeros struct{}

func (zeros) Read(p []byte) (int, error) {
	clear(p)
	return len(p), nil
}

func echo(w http.ResponseWriter, r *http.Request) {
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

var _ = Describe("Caller and Listener", func() {
	DescribeTable("Should carry requests, whoever dialed",
		func(ctx SpecContext, isDialerCalling bool) {
			mux := http.NewServeMux()
			mux.HandleFunc("/ping", echo)
			mux.HandleFunc("/upgrade", func(w http.ResponseWriter, _ *http.Request) {
				defer GinkgoRecover()
				c, _ := MustSucceed2(http.NewResponseController(w).Hijack())
				Expect(c.Write([]byte("HTTP/1.1 101 Switching Protocols\r\n" +
					"Connection: Upgrade\r\nUpgrade: echo\r\n\r\n"))).ToNot(BeZero())
				Expect(io.Copy(c, c)).To(BeEquivalentTo(8))
				Expect(c.Close()).To(Succeed())
			})
			c := startCore(mux)
			dialed, accepted, _ := open(ctx, conn.DialConfig{})
			if isDialerCalling {
				c.connect(dialed, accepted)
			} else {
				c.connect(accepted, dialed)
			}
			Expect(c.post(ctx, "/ping", "open")).To(Equal("OPEN"))

			req := MustSucceed(http.NewRequestWithContext(
				ctx, http.MethodGet, "http://any/upgrade", http.NoBody,
			))
			req.Header.Set("Connection", "Upgrade")
			req.Header.Set("Upgrade", "echo")
			res := MustSucceed(c.caller.RoundTrip(req))
			Expect(res.StatusCode).To(Equal(http.StatusSwitchingProtocols))
			both := res.Body.(io.ReadWriteCloser)
			got := make([]byte, 4)
			for _, message := range []string{"open", "shut"} {
				Expect(both.Write([]byte(message))).To(Equal(4))
				Expect(io.ReadFull(both, got)).To(Equal(4))
				Expect(string(got)).To(Equal(message))
			}
			Expect(both.Close()).To(Succeed())
		},
		Entry("the Core that dialed calls", true),
		Entry("the Core that answered calls", false),
	)

	It("Should call up once requests can go out", func(ctx SpecContext) {
		c := startCore(http.HandlerFunc(echo))
		dialed, accepted, _ := open(ctx, conn.DialConfig{})
		go func() { c.served <- c.lis.Serve(accepted) }()
		var answer string
		up := func() (err error) {
			answer, err = c.post(ctx, "/ping", "open")
			return errors.Combine(err, dialed.Close())
		}
		Expect(c.caller.Use(dialed, up)).To(MatchError(net.ErrClosed))
		Expect(answer).To(Equal("OPEN"))
		Eventually(c.served).Should(Receive())
	})

	It("Should end the connection when up fails", func(ctx SpecContext) {
		c := startCore(http.HandlerFunc(echo))
		dialed, accepted, _ := open(ctx, conn.DialConfig{})
		go func() { c.served <- c.lis.Serve(accepted) }()
		refused := errors.New("refused")
		Expect(c.caller.Use(dialed, func() error { return refused })).
			To(MatchError(refused))
		Eventually(c.served).Should(Receive())
		Expect(c.post(ctx, "/ping", "open")).Error().To(MatchError(conn.ErrDown))
	})

	It("Should say that a request never left when no connection is up", func(
		ctx SpecContext,
	) {
		c := startCore(http.HandlerFunc(echo))
		Expect(c.post(ctx, "/ping", "open")).Error().To(SatisfyAll(
			MatchError(conn.ErrDown), Not(MatchError(freighter.ErrInterrupted)),
		))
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
			Expect(c.post(ctx, "/act", "open")).Error().To(SatisfyAll(
				MatchError(freighter.ErrInterrupted), Not(MatchError(conn.ErrDown)),
			))
			Eventually(c.used).Should(Receive())
			Eventually(c.served).Should(Receive())
			Expect(c.post(ctx, "/ping", "open")).Error().To(MatchError(conn.ErrDown))

			By("calling again over a new connection")
			dialed, accepted, _ = open(ctx, conn.DialConfig{})
			c.connect(dialed, accepted)
			Expect(c.post(ctx, "/ping", "open")).To(Equal("OPEN"))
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
		Expect(c.post(callCtx, "/act", "open")).Error().To(MatchError(context.Canceled))
		Expect(c.post(ctx, "/ping", "open")).To(Equal("OPEN"))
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
		released := make(chan struct{})
		mux.HandleFunc("/hold", func(http.ResponseWriter, *http.Request) { <-released })
		c := startCore(mux)
		dialed, accepted, _ := open(ctx, conn.DialConfig{})
		c.connect(dialed, accepted)
		for range 16 {
			req := MustSucceed(http.NewRequestWithContext(
				ctx, http.MethodGet, "http://any/samples", http.NoBody,
			))
			DeferCleanup(MustSucceed(c.caller.RoundTrip(req)).Body.Close)
		}
		uploadCtx, stop := context.WithCancel(ctx)
		var uploads sync.WaitGroup
		for range 16 {
			uploads.Go(func() {
				req, err := http.NewRequestWithContext(
					uploadCtx, http.MethodPost, "http://any/hold", zeros{},
				)
				if err == nil {
					_, _ = c.caller.RoundTrip(req)
				}
			})
		}
		DeferCleanup(func() {
			close(released)
			stop()
			uploads.Wait()
		})
		// Long enough for the readers that stopped to fill all that they can.
		time.Sleep(maxAge)
		for range 20 {
			start := time.Now()
			Expect(c.post(ctx, "/ping", "open")).To(Equal("OPEN"))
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
		req := MustSucceed(http.NewRequestWithContext(
			ctx, http.MethodGet, "http://any/samples", http.NoBody,
		))
		DeferCleanup(MustSucceed(c.caller.RoundTrip(req)).Body.Close)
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
			_, _ = io.Copy(io.Discard, r.Body)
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
		uploaded := make(chan struct{})
		go func() {
			defer close(uploaded)
			req, err := http.NewRequestWithContext(
				uploadCtx, http.MethodPost, "http://any/upload", zeros{},
			)
			if err == nil {
				_, _ = c.caller.RoundTrip(req)
			}
		}()
		for range 30 {
			liveCtx, closePlot := context.WithCancel(ctx)
			req := MustSucceed(http.NewRequestWithContext(
				liveCtx, http.MethodGet, "http://any/live", http.NoBody,
			))
			res := MustSucceed(c.caller.RoundTrip(req))
			Expect(io.CopyN(io.Discard, res.Body, 100)).To(BeEquivalentTo(100))
			closePlot()
			Expect(res.Body.Close()).To(Succeed())
		}
		Consistently(c.used).WithTimeout(2 * maxAge).ShouldNot(Receive())
		Expect(c.post(ctx, "/ping", "open")).To(Equal("OPEN"))
		stop()
		Eventually(uploaded).Should(BeClosed())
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
						if _, err := c.post(ctx, "/ping", "open"); err != nil {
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
				conns <- MustSucceed(conn.Accept(w, r))
			},
		))
		DeferCleanup(srv.Close)
		cfg := dialConfig(srv.Listener.Addr().String())
		cfg.TLS = srv.Client().Transport.(*http.Transport).TLSClientConfig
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
