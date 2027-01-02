// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package link_test

import (
	"cmp"
	"context"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"uuid"

	ws "github.com/gorilla/websocket"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/freighter"
	fhttp "github.com/synnaxlabs/freighter/http"
	fhttptestutil "github.com/synnaxlabs/freighter/http/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	rbactestutil "github.com/synnaxlabs/synnax/pkg/service/access/rbac/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	authtestutil "github.com/synnaxlabs/synnax/pkg/service/auth/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/link"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/synnax/pkg/version"
	"github.com/synnaxlabs/x/encoding/json"
	"github.com/synnaxlabs/x/errors"
	httptestutil "github.com/synnaxlabs/x/http/testutil"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// guestSessions are the sessions that a runningCore holds for people on another Core.
type guestSessions struct {
	sync.Mutex
	byToken map[string]auth.Session
	logins  int
	// next is the token that the next login gets, if any.
	next string
	// refusesKey is true for a Core that no longer takes the key of the other one.
	refusesKey bool
	// fault is the error of each login and each check of a session, if any.
	fault error
	// held gets a value for each login that waits until release closes.
	held    chan struct{}
	release chan struct{}
}

// holdLogins makes each login wait until the returned function is called.
func (g *guestSessions) holdLogins() (release func()) {
	g.Lock()
	defer g.Unlock()
	g.held, g.release = make(chan struct{}, 10), make(chan struct{})
	release = sync.OnceFunc(func() { close(g.release) })
	DeferCleanup(release)
	return release
}

func (g *guestSessions) wait() {
	g.Lock()
	held, release := g.held, g.release
	g.Unlock()
	if held != nil {
		held <- struct{}{}
		<-release
	}
}

func (g *guestSessions) refused() bool {
	g.wait()
	g.Lock()
	defer g.Unlock()
	return g.refusesKey
}

func (g *guestSessions) refuseKey() {
	g.Lock()
	defer g.Unlock()
	g.refusesKey = true
}

func (g *guestSessions) takeKey() {
	g.Lock()
	defer g.Unlock()
	g.refusesKey = false
}

func (g *guestSessions) fail(err error) {
	g.Lock()
	defer g.Unlock()
	g.fault = err
}

func (g *guestSessions) failure() error {
	g.Lock()
	defer g.Unlock()
	return g.fault
}

func (g *guestSessions) open(scope *auth.Scope) (auth.SessionKey, string) {
	g.Lock()
	defer g.Unlock()
	g.logins++
	s := auth.Session{Key: uuid.New(), Scope: scope}
	if g.byToken == nil {
		g.byToken = make(map[string]auth.Session)
	}
	token := cmp.Or(g.next, "guest-"+s.Key.String())
	g.next = ""
	g.byToken[token] = s
	return s.Key, token
}

// give makes token the one that the next login gets.
func (g *guestSessions) give(token string) {
	g.Lock()
	defer g.Unlock()
	g.next = token
}

func (g *guestSessions) count() int {
	g.Lock()
	defer g.Unlock()
	return g.logins
}

// scopes returns the scope of each open session, or nil for one that has none.
func (g *guestSessions) scopes() []*auth.Scope {
	g.Lock()
	defer g.Unlock()
	return lo.MapToSlice(g.byToken, func(_ string, s auth.Session) *auth.Scope {
		return s.Scope
	})
}

// end ends each open session, as an admin of the Core can.
func (g *guestSessions) end() {
	g.Lock()
	defer g.Unlock()
	clear(g.byToken)
}

func (g *guestSessions) of(r *http.Request) (auth.Session, bool) {
	g.Lock()
	defer g.Unlock()
	s, ok := g.byToken[strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")]
	return s, ok
}

// bind adds the routes of c that need the session of a guest to mux.
func (g *guestSessions) bind(c *runningCore, mux *http.ServeMux) {
	serve := func(
		handle func(http.ResponseWriter, *http.Request, auth.Session),
	) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			defer GinkgoRecover()
			s, ok := g.of(r)
			if !ok {
				c.refuse(w, auth.ErrInvalidToken)
				return
			}
			handle(w, r, s)
		}
	}
	mux.HandleFunc("POST /api/v1/auth/session/renew", serve(
		func(w http.ResponseWriter, _ *http.Request, s auth.Session) {
			if err := g.failure(); err != nil {
				c.refuse(w, err)
				return
			}
			c.respond(w, http.StatusOK, map[string]any{"session": s})
		},
	))
	deleteGuest := serve(
		func(w http.ResponseWriter, r *http.Request, s auth.Session) {
			var req struct {
				Keys []auth.SessionKey `json:"keys"`
			}
			Expect(json.Codec.DecodeStream(r.Body, &req)).To(Succeed())
			Expect(req.Keys).To(Equal([]auth.SessionKey{s.Key}))
			g.Lock()
			maps.DeleteFunc(g.byToken, func(_ string, open auth.Session) bool {
				return open.Key == s.Key
			})
			g.Unlock()
			c.respond(w, http.StatusOK, struct{}{})
		},
	)
	mux.HandleFunc("POST /api/v1/auth/session/delete",
		func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer "+*c.token.Load() {
				deleteGuest(w, r)
				return
			}
			c.token.Store(new("none"))
			c.respond(w, http.StatusOK, struct{}{})
		})
	mux.HandleFunc("/api/v1/", serve(
		func(w http.ResponseWriter, r *http.Request, _ auth.Session) { c.api(w, r) },
	))
}

// heldBody is the body of a request whose last read waits until release closes. That
// read finds the end of the body, and ended then closes.
type heldBody struct {
	io.ReadCloser
	left    int64
	release <-chan struct{}
	ended   chan struct{}
}

// Read implements io.Reader.
func (b *heldBody) Read(p []byte) (int, error) {
	if b.left > 0 {
		n, err := b.ReadCloser.Read(p)
		b.left -= int64(n)
		return n, errors.Skip(err, io.EOF)
	}
	<-b.release
	defer close(b.ended)
	return b.ReadCloser.Read(p)
}

// lateReader waits before each read, as a slow line does.
type lateReader struct {
	io.Reader
	wait time.Duration
}

// Read implements io.Reader.
func (r *lateReader) Read(p []byte) (int, error) {
	time.Sleep(r.wait)
	return r.Reader.Read(p)
}

// serverRecorder is a recorder that a handler can use as the writer of a server.
type serverRecorder struct{ *httptest.ResponseRecorder }

// EnableFullDuplex does what the writer of a server does for HTTP/2.
func (serverRecorder) EnableFullDuplex() error { return nil }

// SetReadDeadline does nothing, as the recorder has no connection.
func (serverRecorder) SetReadDeadline(time.Time) error { return nil }

// deadlineRecorder records how long a handler gives the read of its request.
type deadlineRecorder struct {
	serverRecorder
	bound time.Duration
}

// SetReadDeadline records the time left until deadline.
func (r *deadlineRecorder) SetReadDeadline(deadline time.Time) error {
	r.bound = time.Until(deadline)
	return nil
}

// readParts reads "first" of the answer to req, closes release, and reads the rest.
func readParts(
	req *http.Request,
	release chan<- struct{},
) (first, rest []byte, err error) {
	res, err := http.DefaultTransport.RoundTrip(req)
	if err != nil {
		return nil, nil, err
	}
	defer func() { err = errors.Combine(err, res.Body.Close()) }()
	first = make([]byte, len("first"))
	_, err = io.ReadFull(res.Body, first)
	close(release)
	if err != nil {
		return nil, nil, err
	}
	rest, err = io.ReadAll(res.Body)
	return first, rest, err
}

// copyAnswer copies the body of the answer to req to dst.
func copyAnswer(t http.RoundTripper, req *http.Request, dst io.Writer) error {
	res, err := t.RoundTrip(req)
	if err != nil {
		return err
	}
	_, err = io.Copy(dst, res.Body)
	return errors.Combine(err, res.Body.Close())
}

var _ = Describe("Pass", func() {
	const login = "sys_of-alice"
	var (
		a, b  *runningCore
		key   link.Key
		alice user.User
		// session is the session of Alice on Core B, which end ends.
		session auth.Session
		end     context.CancelCauseFunc
		address string
		// pass serves the calls of Alice to the other Core of the link with key.
		pass http.HandlerFunc
	)
	echo := func(w http.ResponseWriter, r *http.Request) {
		GinkgoHelper()
		defer GinkgoRecover()
		MustSucceed(w.Write(MustSucceed(httputil.DumpRequest(r, true))))
	}
	grant := func(ctx context.Context, action access.Action, on ...resource.ID) {
		GinkgoHelper()
		MustSucceed(rbactestutil.Grant(
			ctx, b.db, b.access, b.users, alice.Key, []access.Action{action}, on...,
		))
	}
	BeforeEach(func(ctx SpecContext) {
		a, b = openCore(ctx, "Core A"), openCore(ctx, "Core B")
		a.api = echo
		alice = MustSucceed(rbactestutil.CreateUser(
			ctx, b.db, b.access, b.users, user.User{Name: "Alice"},
		))
		session = auth.Session{Key: uuid.New(), Subject: alice.ResourceID()}
		var alive context.Context
		alive, end = context.WithCancelCause(context.Background())
		DeferCleanup(func() { end(nil) })
		pass = func(w http.ResponseWriter, r *http.Request) {
			ctx, cancel := context.WithCancelCause(r.Context())
			defer cancel(nil)
			defer context.AfterFunc(alive, func() {
				cancel(context.Cause(alive))
			})()
			_, path, _ := strings.Cut(r.URL.EscapedPath(), "/pass/")
			if err := b.link.Pass(w, r.WithContext(ctx), link.PassedCall{
				Link: key, Path: path, Session: session,
			}); err != nil {
				b.refuse(w, err)
			}
		}
		srv := httptest.NewServer(pass)
		DeferCleanup(srv.Close)
		address = srv.URL + "/pass/"
		key = b.dial(ctx, a, "Core A", false)
		b.keep()
		Eventually(b.statusOf).WithArguments(ctx, key).Should(beConnected())
	})
	newRequest := func(ctx context.Context, method, path, body string) *http.Request {
		GinkgoHelper()
		return MustSucceed(http.NewRequestWithContext(
			ctx, method, address+path, strings.NewReader(body),
		))
	}
	send := func(req *http.Request) httptestutil.Response {
		GinkgoHelper()
		// The default client follows a redirect.
		return MustSucceed(httptestutil.Send(http.DefaultTransport.RoundTrip, req))
	}
	// refusalOf returns the error that req gets, and refusal the error of a call to
	// path.
	refusalOf := func(req *http.Request) error {
		GinkgoHelper()
		got := send(req)
		Expect(got.StatusCode).To(Equal(http.StatusBadRequest))
		var payload errors.Payload
		Expect(json.Codec.Decode(got.Body, &payload)).To(Succeed())
		return errors.NewCodec(
			link.ErrorProvider(),
			validate.ErrorProvider(),
			auth.ErrorProvider(),
			query.ErrorProvider(),
			freighter.ErrorProvider(),
		).Decode(payload)
	}
	refusal := func(ctx context.Context, path string) error {
		GinkgoHelper()
		return refusalOf(newRequest(ctx, http.MethodPost, path, ""))
	}
	call := func(ctx context.Context) httptestutil.Response {
		GinkgoHelper()
		return send(newRequest(ctx, http.MethodPost, "channel/retrieve", "{}"))
	}
	// dialStream opens a WebSocket to Core A.
	dialStream := func(ctx context.Context) *ws.Conn {
		GinkgoHelper()
		dialer := &ws.Dialer{Subprotocols: []string{"synnax.v1"}}
		c, _ := MustSucceed2(fhttptestutil.Dial(
			ctx, dialer, "ws"+strings.TrimPrefix(address, "http")+"frame/stream", nil,
		))
		DeferCleanup(func() {
			Expect(c.Close()).To(Or(Succeed(), MatchError(ContainSubstring("closed"))))
		})
		return c
	}
	// openStream opens a WebSocket to Core A, which serves it.
	openStream := func(ctx context.Context, serve func(*ws.Conn)) *ws.Conn {
		GinkgoHelper()
		a.api = func(w http.ResponseWriter, r *http.Request) {
			defer GinkgoRecover()
			upgrader := ws.Upgrader{Subprotocols: []string{"synnax.v1"}}
			c := MustSucceed(upgrader.Upgrade(w, r, nil))
			defer func() { Expect(c.Close()).To(Succeed()) }()
			serve(c)
		}
		return dialStream(ctx)
	}
	// stream opens a WebSocket to Core A, which sends back what it gets.
	stream := func(ctx context.Context) *ws.Conn {
		GinkgoHelper()
		return openStream(ctx, func(c *ws.Conn) {
			for {
				kind, msg, err := c.ReadMessage()
				if err != nil {
					return
				}
				if err := c.WriteMessage(kind, msg); err != nil {
					return
				}
			}
		})
	}
	exchange := func(c *ws.Conn, msg string) {
		GinkgoHelper()
		Expect(c.WriteMessage(ws.BinaryMessage, []byte(msg))).To(Succeed())
		Expect(c.SetReadDeadline(time.Now().Add(10 * time.Second))).To(Succeed())
		_, got := MustSucceed2(c.ReadMessage())
		Expect(string(got)).To(Equal(msg))
	}

	It("Should pass a whole answer that comes before the end of the body is read",
		func(ctx SpecContext) {
			release, ended := make(chan struct{}), make(chan struct{})
			a.api = func(w http.ResponseWriter, r *http.Request) {
				defer GinkgoRecover()
				MustSucceed(io.Copy(io.Discard, r.Body))
				MustSucceed(w.Write([]byte("first")))
				Expect(http.NewResponseController(w).Flush()).To(Succeed())
				Eventually(ctx, ended).Should(BeClosed())
				MustSucceed(w.Write([]byte("last")))
			}
			srv := httptest.NewServer(http.HandlerFunc(
				func(w http.ResponseWriter, r *http.Request) {
					r.Body = &heldBody{
						ReadCloser: r.Body,
						left:       r.ContentLength,
						release:    release,
						ended:      ended,
					}
					pass(w, r)
				},
			))
			DeferCleanup(srv.Close)
			address = srv.URL + "/pass/"
			first, rest := MustSucceed2(readParts(
				newRequest(ctx, http.MethodPost, "channel/retrieve", "{}"), release,
			))
			Expect(string(first)).To(Equal("first"))
			Expect(string(rest)).To(Equal("last"))
		})

	It("Should pass a body that takes longer than the read timeout of the server",
		func(ctx SpecContext) {
			const readTimeout = 50 * time.Millisecond
			a.api = func(w http.ResponseWriter, r *http.Request) {
				defer GinkgoRecover()
				MustSucceed(w.Write(MustSucceed(io.ReadAll(r.Body))))
			}
			srv := httptest.NewUnstartedServer(pass)
			srv.Config.ReadTimeout = readTimeout
			// The default is the read timeout, which a busy machine can miss.
			srv.Config.ReadHeaderTimeout = 10 * time.Second
			srv.Start()
			DeferCleanup(srv.Close)
			address = srv.URL + "/pass/"
			req := newRequest(ctx, http.MethodPost, "schematic/dispatch", "")
			req.ContentLength = int64(len("first last"))
			req.Body = io.NopCloser(io.MultiReader(
				strings.NewReader("first "),
				&lateReader{Reader: strings.NewReader("last"), wait: 4 * readTimeout},
			))
			got := send(req)
			Expect(string(got.Body)).To(Equal("first last"))
			Expect(got.StatusCode).To(Equal(http.StatusOK))
		})

	DescribeTable("Should bound only the read of a body",
		func(ctx SpecContext, body string, bound time.Duration) {
			w := &deadlineRecorder{
				serverRecorder: serverRecorder{httptest.NewRecorder()},
			}
			pass(w, newRequest(ctx, http.MethodPost, "channel/retrieve", body))
			Expect(w.Code).To(Equal(http.StatusOK))
			Expect(w.bound).To(BeNumerically("~", bound, time.Second))
		},
		Entry("with a body", "{}", time.Minute),
		Entry("without a body", "", time.Duration(0)),
	)

	Describe("To a Core of another minor release", func() {
		reason := "Core A runs 9.41.0 and this Core runs " + version.Get()
		// give makes Core A come back with release.
		give := func(ctx context.Context, release string, want OmegaMatcher) {
			GinkgoHelper()
			a.version.Store(&release)
			a.line.cut()
			Eventually(func() (link.Status, error) {
				b.clock.Advance(maxWait)
				return b.statusOf(ctx, key)
			}).Should(want)
		}
		BeforeEach(func(ctx SpecContext) {
			give(ctx, "9.41.0", passOnlyUpdate("Core A", "Core B"))
		})

		DescribeTable("Should pass a call for an update",
			func(ctx SpecContext, path string) {
				got := send(newRequest(ctx, http.MethodPost, path, "{}"))
				Expect(got.StatusCode).To(Equal(http.StatusOK))
				Expect(string(got.Body)).To(SatisfyAll(
					HavePrefix("POST /api/v1/"+path+" HTTP/1.1\r\n"), HaveSuffix("{}"),
				))
			},
			Entry("that reads the state", "installation/retrieve"),
			Entry("that starts it", "installation/update"),
			Entry("that installs it now", "installation/update/resume"),
			Entry("that cancels it", "installation/update/cancel"),
		)

		DescribeTable("Should refuse any other call before it logs in",
			func(ctx SpecContext, path string) {
				Expect(refusal(ctx, path)).To(SatisfyAll(
					MatchError(link.ErrDown), MatchError(HavePrefix(reason)),
				))
				Expect(a.guests.count()).To(BeZero())
			},
			Entry("for data", "channel/retrieve"),
			Entry("for a restart", "installation/restart"),
			Entry("for the log", "installation/log/retrieve"),
			Entry("for an update of a Core behind it",
				"link/9ab1b7e5-1ad8-4a8c-9f5e-0a55a04cf0d6/installation/update"),
			Entry("below an update", "installation/update/later"),
			Entry("with an escaped path", "installation%2Fupdate"),
		)

		It("Should refuse a stream", func(ctx SpecContext) {
			req := newRequest(ctx, http.MethodGet, "frame/stream", "")
			req.Header.Set("Connection", "Upgrade")
			req.Header.Set("Upgrade", "websocket")
			Expect(refusalOf(req)).To(MatchError(HavePrefix(reason)))
		})

		Describe("From a Core behind this one", func() {
			var (
				c   *runningCore
				toB link.Key
				bob auth.Session
			)
			BeforeEach(func(ctx SpecContext) {
				c = openCore(ctx, "Core C")
				u := MustSucceed(rbactestutil.CreateUser(
					ctx, c.db, c.access, c.users, user.User{Name: "Bob"},
				))
				bob = auth.Session{Key: uuid.New(), Subject: u.ResourceID()}
				b.api = func(w http.ResponseWriter, r *http.Request) {
					path := strings.TrimPrefix(
						r.URL.EscapedPath(), "/api/v1/link/"+key.String()+"/",
					)
					if err := b.link.Pass(w, r, link.PassedCall{
						Link: key, Path: path, Session: session,
					}); err != nil {
						b.refuse(w, err)
					}
				}
				toB = c.dial(ctx, b, "Core B", false)
				c.keep()
				Eventually(c.statusOf).WithArguments(ctx, toB).Should(beConnected())
			})
			// callA sends a call to path of Core A, over Core B.
			callA := func(
				ctx context.Context, path string,
			) (*httptest.ResponseRecorder, error) {
				w := httptest.NewRecorder()
				if err := c.link.Pass(serverRecorder{w},
					newRequest(ctx, http.MethodPost, "", "{}"),
					link.PassedCall{
						Link:    toB,
						Path:    "link/" + key.String() + "/" + path,
						Session: bob,
					}); err != nil {
					return nil, err
				}
				return w, nil
			}

			It("Should pass only an update", func(ctx SpecContext) {
				w := MustSucceed(callA(ctx, "installation/retrieve"))
				Expect(w.Code).To(Equal(http.StatusOK))
				Expect(w.Body.String()).To(HavePrefix(
					"POST /api/v1/installation/retrieve HTTP/1.1\r\n",
				))
				w = MustSucceed(callA(ctx, "rack/retrieve"))
				Expect(w.Code).To(Equal(http.StatusBadRequest))
				Expect(w.Body.String()).To(ContainSubstring(reason))
			})

			It("Should pass nothing once this Core has the other release too", func(
				ctx SpecContext,
			) {
				b.version.Store(new("9.41.0"))
				b.line.cut()
				Eventually(func() (link.Status, error) {
					c.clock.Advance(maxWait)
					return c.statusOf(ctx, toB)
				}).Should(passOnlyUpdate("Core B", "Core C"))
				Expect(callA(ctx, "installation/retrieve")).Error().
					To(MatchError(link.ErrDown))
			})
		})

		It("Should ask only for the rights of an update", func(ctx SpecContext) {
			grant(ctx, access.ActionUpdate, resource.ID{Type: resource.TypeBuiltin})
			grant(ctx, access.ActionRetrieve, resource.ID{Type: resource.TypeBuiltin})
			grant(ctx, access.ActionRetrieve, resource.ID{Type: resource.TypeChannel})
			send(newRequest(ctx, http.MethodPost, "installation/update", "{}"))
			Expect(a.guests.scopes()).To(ConsistOf(HaveField("Permissions",
				HaveExactElements(auth.Permission{
					Types:   []resource.Type{resource.TypeBuiltin},
					Actions: []access.Action{access.ActionUpdate},
				}),
			)))
			give(ctx, version.Get(), beConnected())
			call(ctx)
			Expect(a.guests.scopes()).To(ContainElement(HaveField("Permissions",
				ContainElement(HaveField(
					"Types", HaveExactElements(resource.TypeChannel),
				)),
			)))
		})
	})

	Describe("On a link that Core A opens", func() {
		// release lets Core A answer the check of Core B.
		var release func()
		BeforeEach(func(ctx SpecContext) {
			b.remove(ctx, key)
			key = b.create(
				ctx, "Core A", link.Route{Variant: link.AnswerRoute{User: b.user}},
			)
			Eventually(func() error {
				_, err := b.get(ctx, key, "/name")
				return err
			}).Should(MatchError(ContainSubstring("Core A: the link is down")))
			gate := make(chan struct{})
			release = sync.OnceFunc(func() { close(gate) })
			DeferCleanup(release)
			a.checkGate.Store(&gate)
			a.dial(ctx, b, "Core B", true)
		})

		// openingStream is a request that begins a WebSocket.
		openingStream := func(ctx context.Context) *http.Request {
			GinkgoHelper()
			req := newRequest(ctx, http.MethodGet, "frame/stream", "")
			req.Header.Set("Connection", "Upgrade")
			req.Header.Set("Upgrade", "websocket")
			return req
		}

		DescribeTable("Should pass no call before the release of Core A is known",
			func(ctx SpecContext, theirs string, isPassed bool) {
				a.version.Store(&theirs)
				a.keep()
				Eventually(a.held).Should(Receive())
				isDown := MatchError(ContainSubstring("Core A: the link is down"))
				Expect(refusal(ctx, "channel/retrieve")).To(isDown)
				Expect(refusalOf(openingStream(ctx))).To(isDown)
				Expect(b.get(ctx, key, "/name")).Error().To(isDown)
				release()
				if isPassed {
					Eventually(b.statusOf).WithArguments(ctx, key).Should(beConnected())
					Expect(call(ctx).StatusCode).To(Equal(http.StatusOK))
					Expect(send(openingStream(ctx)).StatusCode).To(Equal(http.StatusOK))
					return
				}
				Eventually(b.statusOf).WithArguments(ctx, key).
					Should(passOnlyUpdate("Core A", "Core B"))
				isRefused := MatchError(ContainSubstring("Core A runs 9.41.0"))
				Expect(refusal(ctx, "channel/retrieve")).To(isRefused)
				Expect(refusalOf(openingStream(ctx))).To(isRefused)
			},
			Entry("another minor", "9.41.0", false),
			Entry("the same minor", version.Get(), true),
		)
	})

	Describe("The request", func() {
		It("Should reach the other Core as the person sent it", func(ctx SpecContext) {
			req := newRequest(ctx, http.MethodPut, "a%2Fb/c%20d?x=1&y=%2F", "the body")
			req.Header.Set("Content-Type", "text/csv")
			got := send(req)
			Expect(got.StatusCode).To(Equal(http.StatusOK))
			Expect(string(got.Body)).To(SatisfyAll(
				HavePrefix("PUT /api/v1/a%2Fb/c%20d?x=1&y=%2F HTTP/1.1\r\n"),
				ContainSubstring("Content-Type: text/csv\r\n"),
				HaveSuffix("the body"),
			))
		})

		DescribeTable("Should not hold the token of the person",
			func(ctx SpecContext, put func(*http.Request)) {
				req := newRequest(ctx, http.MethodGet, "file", "")
				put(req)
				Expect(string(send(req).Body)).To(SatisfyAll(
					ContainSubstring("Authorization: Bearer guest-"),
					Not(ContainSubstring(login)),
				))
			},
			Entry("from a header", func(r *http.Request) {
				r.Header.Set("Authorization", "Bearer "+login)
			}),
			Entry("from a cookie", func(r *http.Request) {
				r.Header.Add("Cookie", "synnax-session-9090="+login)
			}),
			Entry("from a subprotocol", func(r *http.Request) {
				r.Header.Set(
					"Sec-WebSocket-Protocol", "synnax.v1, synnax.token."+login,
				)
			}),
			Entry("from a query param", func(r *http.Request) {
				r.URL.RawQuery = "freighterctxauthorization=Bearer%20" + login
			}),
			Entry("from a cookie in a query param", func(r *http.Request) {
				r.URL.RawQuery = "freighterctxCookie=synnax-session-9090%3D" + login
			}),
		)

		It("Should not hold a header that this Core does not know",
			func(ctx SpecContext) {
				req := newRequest(ctx, http.MethodGet, "file", "")
				req.Header.Set("X-Forwarded-Access-Token", "secret")
				req.Header.Set("Idempotency-Key", `"a"`)
				Expect(string(send(req).Body)).To(SatisfyAll(
					ContainSubstring(`Idempotency-Key: "a"`),
					Not(ContainSubstring("secret")),
				))
			})

		DescribeTable("Should be refused when its path leaves the API",
			func(ctx SpecContext, path string) {
				Expect(refusal(ctx, path)).To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring("dot segments")),
				))
				Expect(a.guests.count()).To(BeZero())
			},
			Entry("with dots", "channel/../../../name"),
			Entry("with escaped dots", "channel/%2e%2e/%2E%2E/name"),
			Entry("with an escaped slash", "channel/..%2F..%2Fname"),
			Entry("with an escaped backslash", "channel/..%5C..%5Cname"),
			Entry("with one dot", "./channel"),
		)

		DescribeTable("Should be refused when it opens a link",
			func(ctx SpecContext, path string) {
				req := newRequest(ctx, http.MethodGet, path+"?serve=true", "")
				req.Header.Set("Connection", "Upgrade")
				req.Header.Set("Upgrade", "synnax-link")
				Expect(refusalOf(req)).To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring("upgrade: must be websocket")),
				))
				Expect(a.guests.count()).To(BeZero())
			},
			Entry("to the other Core", "link/connect"),
			Entry("to a Core behind it", "link/"+uuid.New().String()+"/link/connect"),
		)

		It("Should be refused when its path names more than 8 links",
			func(ctx SpecContext) {
				hop := "link/" + uuid.New().String() + "/"
				Expect(send(newRequest(
					ctx, http.MethodPost, strings.Repeat(hop, 7)+"channel/retrieve", "",
				)).StatusCode).To(Equal(http.StatusOK))
				Expect(refusal(ctx, strings.Repeat(hop, 8)+"channel/retrieve")).To(
					MatchError(ContainSubstring("more than 8 links")),
				)
			})
	})

	Describe("The TLS of the request on the other Core", func() {
		// entrance starts the server that the person reaches.
		type entrance func(*httptest.Server)
		plain, secure := (*httptest.Server).Start, (*httptest.Server).StartTLS
		// secureLink stores a link of from to the server of to over TLS.
		secureLink := func(
			ctx context.Context, from, to *runningCore, name string,
		) link.Key {
			GinkgoHelper()
			s := to.serveTLS(nil)
			l := from.create(ctx, name, from.overTLS(ctx, s, s.Certificate()))
			Eventually(from.statusOf).WithArguments(ctx, l).Should(beConnected())
			return l
		}
		// secureA moves the link to Core A to TLS.
		secureA := func(ctx context.Context) {
			GinkgoHelper()
			b.remove(ctx, key)
			key = secureLink(ctx, b, a, "Core A")
		}
		// usesTLS reports whether Core A takes a call for one with TLS. The person
		// sends it with header to serve, through a server that start starts.
		usesTLS := func(
			ctx context.Context,
			start entrance,
			serve http.HandlerFunc,
			header http.Header,
		) bool {
			GinkgoHelper()
			got := make(chan bool, 1)
			a.api = func(w http.ResponseWriter, r *http.Request) {
				got <- fhttp.UsesTLS(r)
				a.respond(w, http.StatusOK, struct{}{})
			}
			s := httptest.NewUnstartedServer(serve)
			start(s)
			DeferCleanup(s.Close)
			req := MustSucceed(http.NewRequestWithContext(
				ctx, http.MethodPost, s.URL+"/pass/installation/update", http.NoBody,
			))
			req.Header = header
			Expect(MustSucceed(httptestutil.Send(s.Client().Do, req)).StatusCode).
				To(Equal(http.StatusOK))
			var isTLS bool
			Eventually(got).Should(Receive(&isTLS))
			return isTLS
		}

		DescribeTable("Should need TLS from the person to this Core and on the link",
			func(ctx SpecContext, start entrance, isLinkSecure, want bool) {
				if isLinkSecure {
					secureA(ctx)
				}
				Expect(usesTLS(ctx, start, pass, http.Header{})).To(Equal(want))
			},
			Entry("with both", secure, true, true),
			Entry("without the person", plain, true, false),
			Entry("without the link", secure, false, false),
			Entry("without both", plain, false, false),
		)

		DescribeTable("Should not change with a header of the person",
			func(ctx SpecContext, name, value string) {
				secureA(ctx)
				Expect(usesTLS(ctx, plain, pass, http.Header{name: {value}})).
					To(BeFalse())
			},
			Entry("that denies the mark", "Synnax-Unencrypted", "false"),
			Entry("that is an empty mark", "Synnax-Unencrypted", ""),
			Entry("that asks to drop the mark", "Connection", "Synnax-Unencrypted"),
			Entry("of a proxy", "X-Forwarded-Proto", "https"),
		)

		DescribeTable("Should need TLS from the person through a Core in the middle",
			func(ctx SpecContext, start entrance, want bool) {
				secureA(ctx)
				c := openCore(ctx, "Core C")
				bob := MustSucceed(rbactestutil.CreateUser(
					ctx, c.db, c.access, c.users, user.User{Name: "Bob"},
				))
				b.api = pass
				c.keep()
				toB := secureLink(ctx, c, b, "Core B")
				fromC := func(w http.ResponseWriter, r *http.Request) {
					if err := c.link.Pass(w, r, link.PassedCall{
						Link: toB,
						Path: strings.TrimPrefix(r.URL.Path, "/"),
						Session: auth.Session{
							Key:     uuid.New(),
							Subject: bob.ResourceID(),
						},
					}); err != nil {
						c.refuse(w, err)
					}
				}
				Expect(usesTLS(ctx, start, fromC, http.Header{})).To(Equal(want))
			},
			Entry("with it", secure, true),
			Entry("without it", plain, false),
		)

		It("Should not hold for a stream of a person without TLS",
			func(ctx SpecContext) {
				secureA(ctx)
				got := make(chan bool, 1)
				exchange(stream(ctx), "hello")
				serve := a.api
				a.api = func(w http.ResponseWriter, r *http.Request) {
					got <- fhttp.UsesTLS(r)
					serve(w, r)
				}
				exchange(dialStream(ctx), "hello")
				Eventually(got).Should(Receive(BeFalse()))
			})
	})

	Describe("The answer", func() {
		It("Should be data and never a page of this Core", func(ctx SpecContext) {
			a.api = func(w http.ResponseWriter, _ *http.Request) {
				defer GinkgoRecover()
				h := w.Header()
				h.Set("Link", "</evil.js>; rel=preload")
				w.WriteHeader(http.StatusEarlyHints)
				h.Set("Content-Type", "text/html")
				h.Set("Set-Cookie", "synnax-session-9090=other")
				h.Set("Location", "/evil")
				h.Set("Clear-Site-Data", `"cookies"`)
				h.Set("Service-Worker-Allowed", "/")
				h.Set("Content-Security-Policy", "default-src *")
				h.Set("Trailer", "Set-Cookie")
				w.WriteHeader(http.StatusFound)
				MustSucceed(io.WriteString(w, "<script>act()</script>"))
			}
			got := send(newRequest(ctx, http.MethodGet, "file", ""))
			Expect(got.StatusCode).To(Equal(http.StatusFound))
			Expect(string(got.Body)).To(Equal("<script>act()</script>"))
			delete(got.Header, "Date")
			Expect(got.Header).To(Equal(http.Header{
				"Content-Type":            {"text/html"},
				"X-Content-Type-Options":  {"nosniff"},
				"Content-Security-Policy": {"default-src 'none'; sandbox"},
			}))
			Expect(got.Trailer).To(BeEmpty())
		})

		It("Should reach the person as it comes", func(ctx SpecContext) {
			release := make(chan struct{})
			a.api = func(w http.ResponseWriter, _ *http.Request) {
				defer GinkgoRecover()
				MustSucceed(io.WriteString(w, "first"))
				Expect(http.NewResponseController(w).Flush()).To(Succeed())
				<-release
				MustSucceed(io.WriteString(w, "second"))
			}
			first, rest := MustSucceed2(readParts(
				newRequest(ctx, http.MethodGet, "file", ""), release,
			))
			Expect(string(first)).To(Equal("first"))
			Expect(string(rest)).To(Equal("second"))
		})

		It("Should hold an error of the other Core unchanged", func(ctx SpecContext) {
			a.api = func(w http.ResponseWriter, _ *http.Request) {
				a.refuse(
					w,
					errors.Wrap(validate.ErrValidation, strings.Repeat("x", 9000)),
				)
			}
			Expect(refusal(ctx, "channel/create")).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(strings.Repeat("x", 9000))),
			))
			Expect(a.guests.count()).To(Equal(1))
		})
	})

	Describe("The session on the other Core", func() {
		It("Should do what the person can do here to each record of a type",
			func(ctx SpecContext) {
				channels := resource.ID{Type: resource.TypeChannel}
				grant(ctx, access.ActionRetrieve, channels)
				grant(ctx, access.ActionCreate, channels)
				grant(ctx, access.ActionUpdate, resource.ID{
					Type: resource.TypeRange, Key: uuid.New().String(),
				})
				call(ctx)
				Expect(a.guests.scopes()).To(ConsistOf(&auth.Scope{
					Name: "Alice, through Core B",
					Permissions: []auth.Permission{{
						Types: []resource.Type{resource.TypeChannel},
						Actions: []access.Action{
							access.ActionCreate, access.ActionRetrieve,
						},
					}},
				}))
			})

		It("Should name each Core on the way", func(ctx SpecContext) {
			session.Scope = &auth.Scope{Name: "Alice, through Core C"}
			call(ctx)
			Expect(a.guests.scopes()).To(ConsistOf(
				HaveField("Name", "Alice, through Core C, through Core B"),
			))
		})

		It("Should cut a name that is too long for the other Core", func(
			ctx SpecContext,
		) {
			person := strings.Repeat("é", 245)
			session.Scope = &auth.Scope{Name: person}
			call(ctx)
			Expect(a.guests.scopes()).To(ConsistOf(SatisfyAll(
				HaveField("Name", person+", through C"),
				HaveField("Validate()", Succeed()),
			)))
		})

		It("Should do no more than the session here can", func(ctx SpecContext) {
			channels := resource.ID{Type: resource.TypeChannel}
			grant(ctx, access.ActionRetrieve, channels)
			grant(ctx, access.ActionCreate, channels)
			allowed := []auth.Permission{{
				Types:   []resource.Type{resource.TypeChannel},
				Actions: []access.Action{access.ActionRetrieve},
			}}
			session.Scope = &auth.Scope{
				Name: "Alice, through Core C", Permissions: allowed,
			}
			call(ctx)
			Expect(a.guests.scopes()).To(ConsistOf(HaveField("Permissions", allowed)))
		})

		It("Should serve all calls of the person", func(ctx SpecContext) {
			var calls sync.WaitGroup
			for range 10 {
				calls.Go(func() {
					defer GinkgoRecover()
					Expect(call(ctx).StatusCode).To(Equal(http.StatusOK))
				})
			}
			calls.Wait()
			Expect(a.guests.count()).To(Equal(1))
		})

		It("Should serve the other calls when the first one is canceled",
			func(ctx SpecContext) {
				release := a.guests.holdLogins()
				first, cancel := context.WithCancel(ctx)
				defer cancel()
				canceled := make(chan error, 1)
				go func() {
					// Core B sees that a caller is gone only after it read the body.
					_, err := httptestutil.Send(
						http.DefaultTransport.RoundTrip,
						newRequest(first, http.MethodPost, "channel/retrieve", ""),
					)
					canceled <- err
				}()
				Eventually(a.guests.held).Should(Receive())
				served := make(chan int, 1)
				go func() {
					defer GinkgoRecover()
					served <- call(ctx).StatusCode
				}()
				Consistently(served).ShouldNot(Receive())
				cancel()
				Eventually(canceled).Should(Receive(MatchError(context.Canceled)))
				release()
				Eventually(served).Should(Receive(Equal(http.StatusOK)))
				Expect(a.guests.count()).To(Equal(1))
			}, SpecTimeout(30*time.Second))

		It("Should be another one after a change of the role", func(ctx SpecContext) {
			call(ctx)
			grant(ctx, access.ActionRetrieve, resource.ID{Type: resource.TypeChannel})
			call(ctx)
			Eventually(a.guests.scopes).Should(ConsistOf(
				HaveField("Permissions", HaveLen(1)),
			))
			Expect(a.guests.count()).To(Equal(2))
		})

		It("Should end after an hour without a call", func(ctx SpecContext) {
			// The call ends after its answer reached the person.
			waitIdle := func() {
				GinkgoHelper()
				Eventually(b.clock.Deadlines).Should(ContainElement(
					BeTemporally("==", b.clock.Now().Add(time.Hour)),
				))
			}
			call(ctx)
			waitIdle()
			b.clock.Advance(59 * time.Minute)
			call(ctx)
			waitIdle()
			b.clock.Advance(59 * time.Minute)
			Consistently(a.guests.scopes).Should(HaveLen(1))
			b.clock.Advance(time.Minute)
			Eventually(a.guests.scopes).Should(BeEmpty())
			Expect(call(ctx).StatusCode).To(Equal(http.StatusOK))
		})

		It("Should be another one after the other Core ended it",
			func(ctx SpecContext) {
				call(ctx)
				a.guests.end()
				Expect(refusal(ctx, "channel/retrieve")).
					To(MatchError(auth.ErrInvalidToken))
				Expect(call(ctx).StatusCode).To(Equal(http.StatusOK))
				Expect(a.guests.count()).To(Equal(2))
			})

		DescribeTable("Should end without its reason reaching the person",
			func(ctx SpecContext, reason string) {
				a.api = func(w http.ResponseWriter, _ *http.Request) {
					w.Header().Set("Content-Encoding", "identity")
					a.respond(w, http.StatusBadRequest, errors.Payload{
						Type: reason, Data: "ended by an admin of Core A",
					})
				}
				got := call(ctx)
				Expect(got.StatusCode).To(Equal(http.StatusBadRequest))
				var payload errors.Payload
				Expect(json.Codec.Decode(got.Body, &payload)).To(Succeed())
				Expect(payload).To(Equal(errors.Payload{
					Type: "sy.auth.invalid_token", Data: auth.ErrInvalidToken.Error(),
				}))
				Expect(got.Header).To(SatisfyAll(
					HaveKeyWithValue("Content-Type", []string{"application/json"}),
					Not(HaveKey("Content-Encoding")),
				))
				Expect(got.ContentLength).To(BeEquivalentTo(len(got.Body)))
				a.api = echo
				Expect(call(ctx).StatusCode).To(Equal(http.StatusOK))
				Expect(a.guests.count()).To(Equal(2))
			},
			Entry("for a session that a person ended",
				"sy.auth.invalid_token.session_revoked"),
			Entry("for a changed password", "sy.auth.invalid_token.password_changed"),
			Entry("for a session that timed out", "sy.auth.expired_token"),
		)

		It("Should end without its reason reaching the person whose stream it refuses",
			func(ctx SpecContext) {
				const reason = "sy.auth.invalid_token.session_revoked"
				a.api = func(w http.ResponseWriter, _ *http.Request) {
					a.respond(w, http.StatusBadRequest, errors.Payload{Type: reason})
				}
				req := newRequest(ctx, http.MethodGet, "frame/stream", "")
				req.Header.Set("Connection", "Upgrade")
				req.Header.Set("Upgrade", "websocket")
				Expect(refusalOf(req)).
					To(authtestutil.HaveWireType("sy.auth.invalid_token"))
			})
	})

	Describe("A stream", func() {
		It("Should pass each message in order both ways", func(ctx SpecContext) {
			c := stream(ctx)
			Expect(c.Subprotocol()).To(Equal("synnax.v1"))
			for range 100 {
				exchange(c, uuid.New().String())
			}
		}, SpecTimeout(30*time.Second))

		It("Should keep its session when the role changes", func(ctx SpecContext) {
			c := stream(ctx)
			grant(ctx, access.ActionRetrieve, resource.ID{Type: resource.TypeChannel})
			other := stream(ctx)
			Expect(a.guests.scopes()).To(HaveLen(2))
			exchange(c, "before")
			exchange(other, "after")
			Expect(c.Close()).To(Succeed())
			Eventually(a.guests.scopes).Should(HaveLen(1))
			exchange(other, "still")
		}, SpecTimeout(30*time.Second))

		It("Should keep its session for longer than an hour", func(ctx SpecContext) {
			c := stream(ctx)
			a.api = echo
			call(ctx)
			b.clock.Advance(2 * time.Hour)
			Consistently(a.guests.scopes).Should(HaveLen(1))
			exchange(c, "still")
			Expect(a.guests.count()).To(Equal(1))
		}, SpecTimeout(30*time.Second))

		It("Should open at once after the other Core ended the session",
			func(ctx SpecContext) {
				call(ctx)
				a.guests.end()
				exchange(stream(ctx), "hello")
				Expect(a.guests.count()).To(Equal(2))
			}, SpecTimeout(30*time.Second))

		It("Should end with the session of the person", func(ctx SpecContext) {
			c := stream(ctx)
			exchange(c, "hello")
			end(auth.ErrSessionEnded)
			Expect(c.SetReadDeadline(time.Now().Add(10 * time.Second))).To(Succeed())
			Expect(func() error {
				_, _, err := c.ReadMessage()
				return err
			}()).To(MatchError(ContainSubstring("EOF")))
			Eventually(a.guests.scopes).Should(BeEmpty())
		}, SpecTimeout(30*time.Second))

		It("Should end when the person stops reading", func(ctx SpecContext) {
			var sent atomic.Int64
			openStream(ctx, func(c *ws.Conn) {
				for c.WriteMessage(ws.BinaryMessage, make([]byte, 64<<10)) == nil {
					sent.Add(1)
				}
			})
			last := int64(0)
			Eventually(func() bool {
				before := last
				last = sent.Load()
				return last > 0 && last == before
			}, 10*time.Second, 200*time.Millisecond).Should(BeTrue())
			end(auth.ErrSessionEnded)
			Eventually(a.guests.scopes, 20*time.Second).Should(BeEmpty())
		}, SpecTimeout(30*time.Second))
	})

	Describe("A call that cannot pass", func() {
		It("Should say that the other Core refused the key", func(ctx SpecContext) {
			a.guests.refuseKey()
			Expect(refusal(ctx, "channel/retrieve")).To(SatisfyAll(
				MatchError(link.ErrDown),
				MatchError(
					"Core A refused the key of this Core, so the call was not sent",
				),
				Not(MatchError(auth.ErrAuth)),
			))
		})

		It("Should say that the user of the link is disabled", func(ctx SpecContext) {
			a.guests.fail(auth.ErrUserDisabled)
			Expect(refusal(ctx, "channel/retrieve")).To(SatisfyAll(
				MatchError(link.ErrDown),
				MatchError("the user of this link is disabled on Core A, so the "+
					"call was not sent"),
				Not(MatchError(auth.ErrAuth)),
			))
		})

		It("Should say why the login failed", func(ctx SpecContext) {
			a.guests.fail(validate.ErrValidation)
			Expect(refusal(ctx, "channel/retrieve")).To(SatisfyAll(
				MatchError(link.ErrDown),
				MatchError(HavePrefix(
					"the call was not sent, because the login to Core A failed: ",
				)),
				Not(MatchError(validate.ErrValidation)),
			))
		})

		It("Should say why a stream could not use its session", func(ctx SpecContext) {
			call(ctx)
			a.guests.fail(validate.ErrValidation)
			req := newRequest(ctx, http.MethodGet, "frame/stream", "")
			req.Header.Set("Upgrade", "websocket")
			Expect(refusalOf(req)).To(SatisfyAll(
				MatchError(link.ErrDown),
				MatchError(HavePrefix("the call was not sent, because Core A did not "+
					"confirm the session: ")),
				Not(MatchError(validate.ErrValidation)),
			))
		})

		It("Should fail with each other call that waits for the login",
			func(ctx SpecContext) {
				release := a.guests.holdLogins()
				refused := make(chan error, 10)
				for range cap(refused) {
					go func() {
						defer GinkgoRecover()
						refused <- refusal(ctx, "channel/retrieve")
					}()
				}
				Eventually(a.guests.held).Should(Receive())
				a.guests.refuseKey()
				release()
				for range cap(refused) {
					Eventually(refused).Should(Receive(MatchError(link.ErrDown)))
				}
			}, SpecTimeout(30*time.Second))

		It("Should fail with ErrDown while the link is down", func(ctx SpecContext) {
			a.line.cut()
			Eventually(b.statusOf).WithArguments(ctx, key).Should(beDown(""))
			Expect(refusal(ctx, "channel/retrieve")).To(MatchError(link.ErrDown))
		})

		It("Should name the link before this Core has tried it", func(ctx SpecContext) {
			c := openCore(ctx, "Core C")
			call := link.PassedCall{
				Link: c.dial(ctx, a, "Core A", false), Path: "channel/retrieve",
			}
			Expect(c.link.Pass(
				httptest.NewRecorder(), newRequest(ctx, http.MethodPost, "", ""), call,
			)).To(SatisfyAll(
				MatchError(link.ErrDown), MatchError(HavePrefix("Core A: ")),
			))
		})

		It("Should fail with ErrNotFound for a link that does not exist",
			func(ctx SpecContext) {
				key = uuid.New()
				Expect(refusal(ctx, "channel/retrieve")).
					To(MatchError(query.ErrNotFound))
			})

		DescribeTable("Should fail when the end of the link cuts its answer",
			func(ctx SpecContext, header, half string) {
				a.half.Store(new("HTTP/1.1 200 OK\r\n" + header + "\r\n\r\n" + half))
				a.api = a.sendHalf
				var got strings.Builder
				Expect(copyAnswer(
					http.DefaultTransport,
					newRequest(ctx, http.MethodGet, "file", ""),
					writerFunc(func(p []byte) (int, error) {
						a.line.cut()
						return got.Write(p)
					}),
				)).To(MatchError(io.ErrUnexpectedEOF))
				Expect(got.String()).To(Equal("done"))
			},
			Entry("with a length", "Content-Length: 8", "done"),
			Entry("in chunks", "Transfer-Encoding: chunked", "4\r\ndone\r\n"),
			Entry("that lasts until the server closes", "Connection: close", "done"),
		)

		It("Should fail with ErrInterrupted when the link ends after it left",
			func(ctx SpecContext) {
				got := make(chan struct{}, 10)
				a.api = func(_ http.ResponseWriter, r *http.Request) {
					got <- struct{}{}
					<-r.Context().Done()
				}
				refused := make(chan error, 1)
				go func() {
					defer GinkgoRecover()
					refused <- refusal(ctx, "channel/create")
				}()
				Eventually(got).Should(Receive())
				a.line.cut()
				Eventually(
					refused,
				).Should(Receive(MatchError(freighter.ErrInterrupted)))
				Consistently(got).ShouldNot(Receive())
			}, SpecTimeout(30*time.Second))
	})
})
