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
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	cryptotls "crypto/tls"
	"crypto/x509"
	"encoding/binary"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/freighter"
	fhttp "github.com/synnaxlabs/freighter/http"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac"
	rbactestutil "github.com/synnaxlabs/synnax/pkg/service/access/rbac/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/synnax/pkg/service/auth/apikey"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/core"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/link"
	"github.com/synnaxlabs/synnax/pkg/service/link/conn"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/tls"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/synnax/pkg/version"
	"github.com/synnaxlabs/x/encoding/json"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/kv"
	xnet "github.com/synnaxlabs/x/net"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
	"github.com/synnaxlabs/x/validate"
)

// maxWait is the longest wait before a Core dials again.
const maxWait = 10 * time.Second

// faultyKV is a kv.DB whose reads outside a transaction fail while failing is true, and
// whose commits fail while isFull is true.
type faultyKV struct {
	kv.DB
	failing atomic.Bool
	isFull  atomic.Bool
	// refused counts the commits that failed.
	refused atomic.Int32
}

// OpenTx implements kv.DB.
func (d *faultyKV) OpenTx() kv.Tx { return faultyTx{Tx: d.DB.OpenTx(), db: d} }

type faultyTx struct {
	kv.Tx
	db *faultyKV
}

// Commit implements kv.Tx.
func (t faultyTx) Commit(ctx context.Context, opts ...any) error {
	if t.db.isFull.Load() {
		t.db.refused.Add(1)
		return errors.New("the disk is full")
	}
	return t.Tx.Commit(ctx, opts...)
}

// OpenIterator implements kv.DB.
func (d *faultyKV) OpenIterator(opts kv.IteratorOptions) (kv.Iterator, error) {
	if d.failing.Load() {
		return nil, errors.New("the disk is gone")
	}
	return d.DB.OpenIterator(opts)
}

// cuttable is a net.Listener whose connections cut can end.
type cuttable struct {
	net.Listener
	sync.Mutex
	conns []net.Conn
}

// Accept implements net.Listener.
func (l *cuttable) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	l.Lock()
	defer l.Unlock()
	l.conns = append(l.conns, conn)
	return conn, nil
}

// cut ends each connection that l accepted, as a line that fails does.
func (l *cuttable) cut() {
	GinkgoHelper()
	l.Lock()
	defer l.Unlock()
	for _, conn := range l.conns {
		Expect(conn.Close()).To(Or(Succeed(), MatchError(net.ErrClosed)))
	}
	l.conns = nil
}

// gatedClock is a clock whose next Now waits for the gate that is set, if any.
type gatedClock struct {
	*timetestutil.Clock
	gate atomic.Pointer[chan struct{}]
}

// Now implements xtime.Clock.
func (c *gatedClock) Now() time.Time {
	if gate := c.gate.Swap(nil); gate != nil {
		<-*gate
	}
	return c.Clock.Now()
}

// runningCore is a link service behind the routes that a link needs of a Core.
type runningCore struct {
	services
	db     *gorp.DB
	disk   *faultyKV
	status *status.Service
	access *rbac.Service
	server *httptest.Server
	line   *cuttable
	clock  *gatedClock
	// user is the user of apiKey, or zero when apiKey is the key of a rack.
	user user.Key
	// version is the release that the connectivity check gives.
	version atomic.Pointer[string]
	// cluster is the cluster key that the connectivity check gives.
	cluster uuid.UUID
	// apiKey is the key that the Core accepts.
	apiKey string
	// logins counts the logins, and token is the one that the last login got, or "none"
	// after its logout.
	logins atomic.Int32
	token  atomic.Pointer[string]
	// refusals counts the connections with a token that the Core does not know.
	refusals atomic.Int32
	// denials counts the logins with a key that the Core does not accept.
	denials atomic.Int32
	// ended is the error for a token that the Core does not know.
	ended error
	// connecting answers in place of connect. Set it before a Core dials.
	connecting http.HandlerFunc
	// isStuck is true for a Core that answers no connectivity check.
	isStuck atomic.Bool
	// checkGate is what the next connectivity check waits for, or nil. held then gets a
	// value.
	checkGate atomic.Pointer[chan struct{}]
	// scoped is false for a Core that opens each session without the scope.
	scoped bool
	// scope is the scope that the last login asked for.
	scope atomic.Pointer[auth.Scope]
	// hold is what the route /hold waits for.
	hold chan struct{}
	// held gets a value for each request that waits on /hold or checkGate.
	held chan struct{}
	// api answers the calls of a guest. Set it before the first call.
	api    http.HandlerFunc
	guests guestSessions
	// identity answers below /identity/. Set it before the first call.
	identity http.Handler
	// half is the part of an answer that the route /half sends.
	half atomic.Pointer[string]
}

// openCore opens a Core with the given name, whose link service gets cfgs. Its routes
// run until the spec ends.
func openCore(
	ctx SpecContext,
	name string,
	cfgs ...link.ServiceConfig,
) *runningCore {
	GinkgoHelper()
	disk := &faultyKV{DB: memkv.New()}
	db := DeferClose(gorp.Wrap(disk))
	StartRun(db.Run)
	channeltestutil.OpenGroups(ctx, db)
	MustOpen(label.OpenService(ctx, label.ServiceConfig{DB: db}))
	stat := MustOpen(status.OpenService(ctx, status.ServiceConfig{DB: db}))
	users := MustOpen(user.OpenService(ctx, user.ServiceConfig{DB: db}))
	acc := MustOpen(rbactestutil.Open(ctx, rbactestutil.Config{
		DB: db, Status: stat, User: users,
	}))
	clock := &gatedClock{Clock: timetestutil.NewClock(time.Now())}
	cfg := link.ServiceConfig{
		DB: db, Status: stat, Access: acc.RBAC, Clock: clock,
		PlaintextServed: new(true),
	}
	for _, c := range cfgs {
		cfg = cfg.Override(c)
	}
	c := &runningCore{
		services: openServicesFor(ctx, users, acc.Rack, cfg),
		clock:    clock,
		db:       db,
		disk:     disk,
		apiKey:   "key",
		status:   stat,
		access:   acc.RBAC,
		user:     uuid.New(),
		scoped:   true,
		ended:    auth.ErrInvalidToken,
		hold:     make(chan struct{}),
		held:     make(chan struct{}, 1),
	}
	c.version.Store(new(version.Get()))
	c.cluster = uuid.New()
	c.token.Store(new("none"))
	Expect(c.db.WithTx(ctx, func(tx gorp.Tx) error {
		createUser(ctx, tx, c.user)
		return c.core.NewWriter(tx).Rename(ctx, name)
	})).To(Succeed())
	c.serve(c.routes(name))
	return c
}

// serve serves handler on a port, and over the links to c, until the spec ends.
func (c *runningCore) serve(handler http.Handler) {
	GinkgoHelper()
	c.server = httptest.NewUnstartedServer(handler)
	c.line = &cuttable{Listener: c.server.Listener}
	c.server.Listener = c.line
	c.server.Start()
	DeferCleanup(c.server.Close)
	linked := &http.Server{
		Handler:           handler,
		ConnContext:       fhttp.ConnContext,
		ReadHeaderTimeout: time.Minute,
	}
	served := make(chan error, 1)
	go func() { served <- linked.Serve(c.link.Listener()) }()
	DeferCleanup(func() {
		Expect(linked.Close()).To(Succeed())
		Eventually(served).Should(Receive(Or(
			MatchError(http.ErrServerClosed), MatchError(net.ErrClosed),
		)))
	})
}

// routes returns the routes of c, the Core with the given name.
func (c *runningCore) routes(name string) http.Handler {
	GinkgoHelper()
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/v1/connectivity/check", c.check)
	mux.HandleFunc("POST /api/v1/auth/session/create", c.logIn)
	mux.HandleFunc("GET /api/v1/link/connect", func(
		w http.ResponseWriter,
		r *http.Request,
	) {
		if c.connecting != nil {
			c.connecting(w, r)
			return
		}
		c.connect(w, r)
	})
	c.guests.bind(c, mux)
	mux.HandleFunc("POST /name", func(w http.ResponseWriter, _ *http.Request) {
		defer GinkgoRecover()
		MustSucceed(io.WriteString(w, name))
	})
	mux.HandleFunc("POST /hold", func(_ http.ResponseWriter, r *http.Request) {
		defer GinkgoRecover()
		// The server sees that the caller left only once it has read the body.
		MustSucceed(io.Copy(io.Discard, r.Body))
		c.held <- struct{}{}
		select {
		case <-c.hold:
		case <-r.Context().Done():
		}
	})
	mux.HandleFunc("POST /half", c.sendHalf)
	mux.HandleFunc("/identity/", func(w http.ResponseWriter, r *http.Request) {
		c.identity.ServeHTTP(w, r)
	})
	return mux
}

// sendHalf sends c.half. Only the end of the link ends the answer.
func (c *runningCore) sendHalf(w http.ResponseWriter, _ *http.Request) {
	GinkgoHelper()
	defer GinkgoRecover()
	conn, _ := MustSucceed2(http.NewResponseController(w).Hijack())
	defer func() { Expect(conn.Close()).To(Succeed()) }()
	MustSucceed(io.WriteString(conn, *c.half.Load()))
	Expect(conn.Read(make([]byte, 1))).Error().To(MatchError(io.ErrUnexpectedEOF))
}

func (*runningCore) respond(w http.ResponseWriter, code int, body any) {
	GinkgoHelper()
	defer GinkgoRecover()
	w.Header().Set("Content-Type", json.Codec.ContentType())
	w.WriteHeader(code)
	Expect(json.Codec.EncodeStream(w, body)).To(Succeed())
}

func (c *runningCore) refuse(w http.ResponseWriter, err error) {
	codec := errors.NewCodec(
		link.ErrorProvider(),
		validate.ErrorProvider(),
		auth.ErrorProvider(),
		query.ErrorProvider(),
		freighter.ErrorProvider(),
	)
	c.respond(w, http.StatusBadRequest, codec.Encode(err, false))
}

func (c *runningCore) check(w http.ResponseWriter, r *http.Request) {
	GinkgoHelper()
	defer GinkgoRecover()
	if c.isStuck.Load() {
		// The server sees the end of a request only after its body is read.
		MustSucceed(io.Copy(io.Discard, r.Body))
		<-r.Context().Done()
		return
	}
	if gate := c.checkGate.Swap(nil); gate != nil {
		c.held <- struct{}{}
		<-*gate
	}
	c.respond(w, http.StatusOK, map[string]string{
		"node_version": *c.version.Load(), "cluster_key": c.cluster.String(),
	})
}

func (c *runningCore) logIn(w http.ResponseWriter, r *http.Request) {
	GinkgoHelper()
	defer GinkgoRecover()
	var req struct {
		Proof auth.Proof  `json:"proof"`
		Scope *auth.Scope `json:"scope"`
	}
	Expect(json.Codec.DecodeStream(r.Body, &req)).To(Succeed())
	if p, ok := req.Proof.Variant.(auth.APIKeyProof); !ok || p.Key != c.apiKey ||
		c.guests.refused() {
		c.denials.Add(1)
		c.refuse(w, auth.ErrInvalidCredentials)
		return
	}
	if err := c.guests.failure(); err != nil {
		c.refuse(w, err)
		return
	}
	session, opened := map[string]any{}, ""
	if req.Scope == nil || strings.Contains(req.Scope.Name, ", through ") {
		session["key"], opened = c.guests.open(req.Scope)
	} else {
		c.scope.Store(req.Scope)
		opened = fmt.Sprintf("token-%d", c.logins.Add(1))
		c.token.Store(&opened)
	}
	if c.scoped {
		session["scope"] = req.Scope
	}
	answer := map[string]any{"token": opened, "session": session}
	if c.user != uuid.Nil() {
		answer["user"] = user.User{Key: c.user, Name: "Backup of Core B"}
	}
	c.respond(w, http.StatusOK, answer)
}

// cutUpgrade closes the connection of a request for a link.
func cutUpgrade(w http.ResponseWriter, _ *http.Request) {
	GinkgoHelper()
	defer GinkgoRecover()
	conn, _ := MustSucceed2(http.NewResponseController(w).Hijack())
	Expect(conn.Close()).To(Succeed())
}

// openSilently opens a link and then sends nothing.
func openSilently(w http.ResponseWriter, r *http.Request) {
	GinkgoHelper()
	defer GinkgoRecover()
	conn, _ := MustSucceed2(http.NewResponseController(w).Hijack())
	defer func() { Expect(conn.Close()).To(Succeed()) }()
	MustSucceed(io.WriteString(conn, "HTTP/1.1 101 Switching Protocols\r\n"+
		"Connection: Upgrade\r\nUpgrade: "+r.Header.Get("Upgrade")+"\r\n\r\n"))
	for part := make([]byte, 1024); ; {
		if _, err := conn.Read(part); err != nil {
			return
		}
	}
}

func (c *runningCore) connect(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "Bearer "+*c.token.Load() {
		c.refusals.Add(1)
		c.refuse(w, c.ended)
		return
	}
	if err := c.link.Accept(w, r, c.user); err != nil {
		c.refuse(w, err)
	}
}

// visit opens a connection to c that only returns beats, so c cannot end it at once. It
// returns what closes when c says goodbye over it.
func (c *runningCore) visit(ctx context.Context, query string) <-chan struct{} {
	GinkgoHelper()
	line := MustOpen((&net.Dialer{}).DialContext(
		ctx, "tcp", c.server.Listener.Addr().String(),
	))
	req := MustSucceed(http.NewRequestWithContext(
		ctx, http.MethodGet, c.server.URL+"/api/v1/link/connect"+query, http.NoBody,
	))
	req.Header.Set("Authorization", "Bearer "+*c.token.Load())
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", "synnax-link")
	Expect(req.Write(line)).To(Succeed())
	from := bufio.NewReader(line)
	answer := textproto.NewReader(from)
	Expect(answer.ReadLine()).To(Equal("HTTP/1.1 101 Switching Protocols"))
	MustSucceed(answer.ReadMIMEHeader())
	goodbye := make(chan struct{})
	go func() {
		head := make([]byte, 5)
		for {
			if _, err := io.ReadFull(from, head); err != nil {
				return
			}
			content := make([]byte, binary.BigEndian.Uint32(head[1:]))
			if _, err := io.ReadFull(from, content); err != nil {
				return
			}
			switch head[0] {
			case 1:
				head[0] = 2
				if _, err := line.Write(slices.Concat(head, content)); err != nil {
					return
				}
			case 3:
				close(goodbye)
			}
		}
	}()
	return goodbye
}

// keep keeps the links of c connected until the spec ends.
func (c *runningCore) keep() {
	ctx, cancel := context.WithCancel(context.Background())
	ended := make(chan error, 1)
	go func() { ended <- c.link.Run(ctx) }()
	DeferCleanup(func() {
		cancel()
		Eventually(ended).Should(Receive(BeNil()))
	})
}

func (c *runningCore) create(ctx context.Context, name string, r link.Route) link.Key {
	GinkgoHelper()
	l := link.Link{Name: name, Route: r}
	Expect(c.db.WithTx(ctx, func(tx gorp.Tx) error {
		l.Secret = c.createSecret(ctx, tx)
		return c.link.NewWriter(tx).Create(ctx, &l)
	})).To(Succeed())
	return l.Key
}

// dial stores a link of c that dials to. With twoWay, to may also call c.
func (c *runningCore) dial(
	ctx context.Context,
	to *runningCore,
	name string,
	twoWay bool,
) link.Key {
	GinkgoHelper()
	route := link.DialRoute{
		Address:   addressOf(to.server),
		Transport: tls.Transport{Variant: tls.PlaintextTransport{}},
	}
	if twoWay {
		route.User = new(uuid.New())
		Expect(c.db.WithTx(ctx, func(tx gorp.Tx) error {
			createUser(ctx, tx, *route.User)
			return nil
		})).To(Succeed())
	}
	return c.create(ctx, name, link.Route{Variant: route})
}

func addressOf(s *httptest.Server) xnet.Address {
	GinkgoHelper()
	_, address, ok := strings.Cut(s.URL, "://")
	Expect(ok).To(BeTrue())
	return MustSucceed(xnet.Parse(address))
}

// overTLS returns a route to s over TLS that trusts only the certificate ca.
func (c *runningCore) overTLS(
	ctx context.Context,
	s *httptest.Server,
	ca *x509.Certificate,
) link.Route {
	GinkgoHelper()
	stored := certificate.Certificate{Variant: certificate.StoredCertificate{
		Base: certificate.Base{Name: "CA of Core A"},
		Pem: string(pem.EncodeToMemory(
			&pem.Block{Type: "CERTIFICATE", Bytes: ca.Raw},
		)),
	}}
	Expect(c.db.WithTx(ctx, func(tx gorp.Tx) error {
		return c.certs.NewWriter(tx).Create(ctx, &stored, nil)
	})).To(Succeed())
	return link.Route{Variant: link.DialRoute{
		Address: addressOf(s),
		Transport: tls.Transport{Variant: tls.TLSTransport{TLS: tls.TLS{
			ServerTrust: tls.ServerTrust{Variant: tls.CertificateAuthorityServerTrust{
				Certificate: stored.Base().Key,
			}},
		}}},
	}}
}

// serveTLS serves the routes of c over TLS until the spec ends. A nil cfg takes the
// certificate of httptest, which is for 127.0.0.1.
func (c *runningCore) serveTLS(cfg *cryptotls.Config) *httptest.Server {
	GinkgoHelper()
	s := httptest.NewUnstartedServer(c.server.Config.Handler)
	s.TLS = cfg
	s.StartTLS()
	DeferCleanup(s.Close)
	return s
}

// selfSigned returns a certificate for the host with the given address that is valid
// until end.
func selfSigned(host string, end time.Time) cryptotls.Certificate {
	GinkgoHelper()
	key := MustSucceed(ecdsa.GenerateKey(elliptic.P256(), rand.Reader))
	unsigned := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		IPAddresses:  []net.IP{net.ParseIP(host)},
		NotAfter:     end,
	}
	der := MustSucceed(
		x509.CreateCertificate(rand.Reader, unsigned, unsigned, &key.PublicKey, key),
	)
	return cryptotls.Certificate{
		Certificate: [][]byte{der},
		PrivateKey:  key,
		Leaf:        MustSucceed(x509.ParseCertificate(der)),
	}
}

// answer stores a link of c to Core B, which opens it.
func (c *runningCore) answer(ctx context.Context) link.Key {
	GinkgoHelper()
	return c.create(ctx, "Core B", link.Route{Variant: link.AnswerRoute{User: c.user}})
}

// keepAnswering stores a link of c to Core B and keeps it. It returns once c takes the
// connection of Core B, which never dials again after a refusal: its clock stands.
func (c *runningCore) keepAnswering(ctx context.Context) link.Key {
	GinkgoHelper()
	key := c.answer(ctx)
	c.keep()
	Eventually(func() error {
		_, err := c.get(ctx, key, "/name")
		return err
	}).Should(MatchError(ContainSubstring("Core B: the link is down")))
	return key
}

func (c *runningCore) apply(ctx context.Context, key link.Key, acts ...link.Action) {
	GinkgoHelper()
	Expect(c.db.WithTx(ctx, func(tx gorp.Tx) error {
		return c.link.NewWriter(tx).Apply(ctx, key, acts...)
	})).To(Succeed())
}

func (c *runningCore) remove(ctx context.Context, key link.Key) {
	GinkgoHelper()
	Expect(c.db.WithTx(ctx, func(tx gorp.Tx) error {
		return c.link.NewWriter(tx).Delete(ctx, key)
	})).To(Succeed())
}

// store stores st as c would have before a restart.
func (c *runningCore) store(ctx context.Context, st link.Status) {
	GinkgoHelper()
	Expect(c.db.WithTx(ctx, func(tx gorp.Tx) error {
		return c.status.NewWriter(tx).Set(ctx, &st)
	})).To(Succeed())
}

func (c *runningCore) statusOf(ctx context.Context, key link.Key) (link.Status, error) {
	var s link.Status
	err := c.status.NewRetrieve[link.StatusDetails]().
		Where(status.MatchOwners[link.StatusDetails](link.ResourceID(key))).
		Entry(&s).
		Exec(ctx, c.db)
	return s, err
}

// get returns what the other Core of the link answers at path.
func (c *runningCore) get(
	ctx context.Context,
	key link.Key,
	path string,
) (string, error) {
	var body strings.Builder
	err := c.copyFrom(ctx, key, path, &body)
	return body.String(), err
}

// copyFrom copies what the other Core of the link answers at path to dst.
func (c *runningCore) copyFrom(
	ctx context.Context,
	key link.Key,
	path string,
	dst io.Writer,
) error {
	session, err := c.link.Session(ctx, key)
	if err != nil {
		return err
	}
	defer session.Close()
	body, err := session.Download(ctx, path, "text/plain", struct{}{})
	if err != nil {
		return err
	}
	_, err = io.Copy(dst, body)
	return errors.Combine(err, body.Close())
}

// writerFunc is an io.Writer that calls itself.
type writerFunc func(p []byte) (int, error)

// Write implements io.Writer.
func (f writerFunc) Write(p []byte) (int, error) { return f(p) }

func beConnected() OmegaMatcher { return beConnectedTo(version.Get()) }

// beConnectedTo matches the status of a link to a Core that runs release.
func beConnectedTo(release string) OmegaMatcher {
	return SatisfyAll(
		HaveField("Variant", status.VariantSuccess),
		HaveField("Message", "Connected"),
		HaveField("Details.State", link.StateConnected),
		HaveField("Details.Version", HaveValue(Equal(release))),
	)
}

// beDown matches the status of a link that can open again on its own.
func beDown(reason string) OmegaMatcher {
	return notConnected(status.VariantWarning, reason)
}

// needRepair matches the status of a link that stays down until a person repairs it.
func needRepair(reason string) OmegaMatcher {
	return notConnected(status.VariantError, reason)
}

func notConnected(variant status.Variant, reason string) OmegaMatcher {
	return SatisfyAll(
		HaveField("Variant", variant),
		HaveField("Message", "Not connected"),
		HaveField("Details.State", link.StateDisconnected),
		HaveField("Description", ContainSubstring(reason)),
	)
}

// passOnlyUpdate matches the status of a link that is up to the Core with the given
// name, which has the release 9.41.0. The Core with the name here reports it.
func passOnlyUpdate(name, here string) OmegaMatcher {
	const release = "9.41.0"
	return SatisfyAll(
		HaveField("Variant", status.VariantWarning),
		HaveField("Message", "Needs an update"),
		HaveField("Description", name+" runs "+release+" and "+here+" runs "+
			version.Get()+". Between two minor releases, a link passes only an "+
			"update. Update the Core that has the older release."),
		HaveField("Details.State", link.StateOtherRelease),
		HaveField("Details.Version", HaveValue(Equal(release))),
	)
}

// beConnecting matches the status of a link that its Core has not tried yet.
func beConnecting() OmegaMatcher {
	return SatisfyAll(
		HaveField("Variant", status.VariantLoading),
		HaveField("Message", "Connecting"),
		HaveField("Details.State", link.StateConnecting),
		HaveField("Description", BeEmpty()),
	)
}

// haveCluster matches the status of a link that was last in contact with c.
func haveCluster(c *runningCore) OmegaMatcher {
	return HaveField("Details.Cluster", HaveValue(Equal(c.cluster)))
}

// identities are the logins of a Core that checks them as a real one does.
type identities struct {
	core *runningCore
	keys *apikey.Service
	// verdicts gets what the Core says to each caller of a route that needs a login.
	verdicts chan error
}

// openIdentities lets people log in to c. Call it before the first call to c.
func openIdentities(ctx SpecContext, c *runningCore) *identities {
	GinkgoHelper()
	i := &identities{
		core:     c,
		keys:     MustOpen(apikey.OpenService(ctx, apikey.ServiceConfig{DB: c.db})),
		verdicts: make(chan error, 1),
	}
	sessions := MustOpen(auth.OpenService(ctx, auth.ServiceConfig{
		DB: c.db, Authenticators: auth.Authenticators{APIKey: i.keys},
	}))
	router := MustSucceed(fhttp.NewRouter(fhttp.RouterConfig{
		Errors: errors.NewCodec(auth.ErrorProvider(), freighter.ErrorProvider()),
	}))
	router.NewUnaryServer[string, string]("/identity/login").BindHandler(
		func(ctx context.Context, key string) (string, error) {
			_, token, err := sessions.LogIn(ctx, auth.Proof{Variant: auth.APIKeyProof{
				APIKeyCredentials: auth.APIKeyCredentials{Key: key},
			}}, nil)
			return token, err
		},
	)
	check := freighter.MiddlewareFunc(func(
		ctx freighter.Context,
		next freighter.Next,
	) (freighter.Context, error) {
		header, _ := ctx.Get("Authorization")
		token := strings.TrimPrefix(fmt.Sprint(header), "Bearer ")
		_, err := sessions.Authenticate(ctx, token)
		i.verdicts <- err
		if err != nil {
			return ctx, err
		}
		return next(ctx)
	})
	unary := router.NewUnaryServer[string, string]("/identity/unary")
	unary.Use(check)
	unary.BindHandler(func(_ context.Context, req string) (string, error) {
		return req, nil
	})
	stream := router.NewStreamServer[string, string]("/identity/stream")
	stream.Use(check)
	stream.BindHandler(
		func(context.Context, freighter.ServerStream[string, string]) error {
			return nil
		},
	)
	StartRun(router.Run)
	c.identity = router
	return i
}

// key returns a new API key of u.
func (i *identities) key(ctx context.Context, u user.Key) string {
	GinkgoHelper()
	var key string
	Expect(i.core.db.WithTx(ctx, func(tx gorp.Tx) (err error) {
		_, key, err = i.keys.NewWriter(tx).Create(
			ctx, user.ResourceID(u), "script", apikey.Expiry{},
		)
		return err
	})).To(Succeed())
	return key
}

// identityCaller calls the routes of identities over t.
type identityCaller struct {
	*identities
	t   http.RoundTripper
	url string
}

// logIn returns the token of a login with key.
func (c identityCaller) logIn(ctx context.Context, key string) (string, error) {
	GinkgoHelper()
	client := MustSucceed(fhttp.NewClient(fhttp.ClientConfig{
		Transport: c.t, URL: c.url,
		Errors: errors.NewCodec(auth.ErrorProvider(), freighter.ErrorProvider()),
	}))
	return client.Send[string, string](ctx, "/identity/login", "", key)
}

// call returns what the Core says to a unary call with token.
func (c identityCaller) call(ctx context.Context, token string) error {
	GinkgoHelper()
	req := MustSucceed(http.NewRequestWithContext(
		ctx, http.MethodPost, c.url+"/identity/unary", strings.NewReader(`"hi"`),
	))
	req.Header.Set("Content-Type", json.Codec.ContentType())
	return c.send(req, token)
}

// stream returns what the Core says to a stream with token.
func (c identityCaller) stream(ctx context.Context, token string) error {
	GinkgoHelper()
	req := MustSucceed(http.NewRequestWithContext(
		ctx, http.MethodGet, c.url+"/identity/stream", http.NoBody,
	))
	for name, value := range map[string]string{
		"Connection":            "Upgrade",
		"Upgrade":               "websocket",
		"Sec-WebSocket-Version": "13",
		"Sec-WebSocket-Key":     "dGhlIHNhbXBsZSBub25jZQ==",
		"Content-Type":          json.Codec.ContentType(),
	} {
		req.Header.Set(name, value)
	}
	return c.send(req, token)
}

func (c identityCaller) send(req *http.Request, token string) (verdict error) {
	GinkgoHelper()
	req.Header.Set("Authorization", "Bearer "+token)
	Expect(copyAnswer(c.t, req, io.Discard)).To(Succeed())
	Eventually(c.verdicts).Should(Receive(&verdict))
	return verdict
}

// linkCaller calls the routes of identities over a link.
type linkCaller struct {
	*identities
	link *link.Service
	key  link.Key
}

// session opens a session that sends token with each call.
func (c linkCaller) session(ctx context.Context, token string) *link.Session {
	GinkgoHelper()
	c.core.guests.give(token)
	return MustSucceed(c.link.Session(ctx, c.key))
}

// logIn returns the token of a login with key.
func (c linkCaller) logIn(ctx context.Context, key string) (string, error) {
	GinkgoHelper()
	s := c.session(ctx, "none")
	defer s.Close()
	return s.Send[string, string](ctx, "/identity/login", key)
}

// call returns the error of a unary call with token.
func (c linkCaller) call(ctx context.Context, token string) error {
	GinkgoHelper()
	s := c.session(ctx, token)
	defer s.Close()
	_, err := s.Send[string, string](ctx, "/identity/unary", "hi")
	Eventually(c.verdicts).Should(Receive())
	return err
}

// stream returns the error of a stream with token.
func (c linkCaller) stream(ctx context.Context, token string) error {
	GinkgoHelper()
	s := c.session(ctx, token)
	defer s.Close()
	stream, err := s.Stream[string, string](ctx, "/identity/stream", json.Codec)
	Eventually(c.verdicts).Should(Receive())
	if err != nil {
		return err
	}
	Expect(stream.Receive()).Error().To(MatchError(io.EOF))
	return nil
}

// closeSilently ends the link service of c and its connections, as a Core that fails
// does.
func closeSilently(c *runningCore) {
	GinkgoHelper()
	Expect(c.link.Close()).To(Succeed())
	Expect(c.link.Listener().Close()).To(Succeed())
}

// endConnection matches the status of a link whose connection ended for no known cause.
func endConnection(name string) OmegaMatcher {
	return beDown("The connection to " + name + " ended")
}

// beWaiting matches the status of a link that Core B opens, and has not opened since
// this Core started.
func beWaiting() OmegaMatcher {
	return beDown("Core B has not connected yet. " + openedBy("Core B"))
}

// endAnswered matches the status of a link that the Core with the given name opens, and
// whose connection ended for no known cause.
func endAnswered(name string) OmegaMatcher {
	return HaveField("Description", "The connection to "+name+" ended. "+
		openedBy(name))
}

// beShutDown matches the status of a link to the Core with the given name, which said
// that it shut down.
func beShutDown(name string) OmegaMatcher {
	return beShutDownWith(name, againWhenOn(name))
}

// shutDownAnswered matches beShutDown for a link that the other Core opens.
func shutDownAnswered(name string) OmegaMatcher {
	return beShutDownWith(name, opensWhenOn(name))
}

// againWhenOn is the end of the status of a link that this Core opens to the Core with
// the given name, which shut down.
func againWhenOn(name string) string {
	return "This link opens again on its own when " + name + " is on."
}

// opensWhenOn is the end of the status of a link that the Core with the given name
// opens, and which shut down.
func opensWhenOn(name string) string {
	return "It opens this link again when it is on. If the link then stays closed, " +
		"look at it on " + name + "."
}

// openedBy is the end of the status of a closed link that the Core with the given name
// opens.
func openedBy(name string) string {
	return name + " opens this link. If it stays closed, look at the link on " + name +
		"."
}

func beShutDownWith(name, next string) OmegaMatcher {
	return SatisfyAll(
		HaveField("Variant", status.VariantDisabled),
		HaveField("Message", "Shut down"),
		HaveField("Description", name+" said that it shut down. "+next),
		HaveField("Details.State", link.StateShutDown),
		HaveField("Details.Version", HaveValue(Equal(version.Get()))),
	)
}

var _ = Describe("Connections", func() {
	var a, b *runningCore
	BeforeEach(func(ctx SpecContext) {
		a, b = openCore(ctx, "Core A"), openCore(ctx, "Core B")
	})

	// waitOf returns how long b waits before it dials again.
	waitOf := func() time.Duration {
		GinkgoHelper()
		Eventually(b.clock.Deadlines).Should(HaveLen(1))
		return b.clock.Deadlines()[0].Sub(b.clock.Now())
	}

	Describe("Run", func() {
		It("Should connect a stored link and show it", func(ctx SpecContext) {
			key := b.dial(ctx, a, "Core A", false)
			b.keep()
			Eventually(b.statusOf).WithArguments(ctx, key).Should(beConnected())
			Expect(b.get(ctx, key, "/name")).To(Equal("Core A"))
		})

		It("Should connect a link that is created later", func(ctx SpecContext) {
			b.keep()
			key := b.dial(ctx, a, "Core A", false)
			Eventually(b.statusOf).WithArguments(ctx, key).Should(beConnected())
		})

		It("Should let both Cores call when the Core that dials serves its API",
			func(ctx SpecContext) {
				toB := a.keepAnswering(ctx)
				Expect(a.statusOf(ctx, toB)).To(beWaiting())
				toA := b.dial(ctx, a, "Core A", true)
				b.keep()
				Eventually(b.statusOf).WithArguments(ctx, toA).
					Should(SatisfyAll(beConnected(), haveCluster(a)))
				Eventually(a.statusOf).WithArguments(ctx, toB).
					Should(SatisfyAll(beConnected(), haveCluster(b)))
				Expect(a.get(ctx, toB, "/name")).To(Equal("Core B"))
				Expect(b.get(ctx, toA, "/name")).To(Equal("Core A"))
			})

		DescribeTable("Should let the other Core act as the user of the link only",
			func(ctx SpecContext, isDialed bool) {
				toB := a.keepAnswering(ctx)
				toA := b.dial(ctx, a, "Core A", true)
				var dialing link.Link
				Expect(b.link.NewRetrieve().Where(link.MatchKeys(toA)).Entry(&dialing).
					Exec(ctx, b.db)).To(Succeed())
				route, ok := dialing.Route.Variant.(link.DialRoute)
				Expect(ok).To(BeTrue())
				called, calling, key, own := b, a, toB, *route.User
				if isDialed {
					called, calling, key, own = a, b, toA, a.user
				}
				people := openIdentities(ctx, called)
				b.keep()
				Eventually(calling.statusOf).WithArguments(ctx, key).
					Should(beConnected())
				direct := &http.Transport{}
				DeferCleanup(direct.CloseIdleConnections)
				onLink := linkCaller{identities: people, link: calling.link, key: key}
				nearby := identityCaller{
					identities: people, t: direct, url: called.server.URL,
				}

				By("Taking the logins and the calls of the user of the link")
				token := MustSucceed(onLink.logIn(ctx, people.key(ctx, own)))
				Expect(onLink.call(ctx, token)).To(Succeed())
				Expect(onLink.stream(ctx, token)).To(Succeed())

				By("Refusing a login of someone else")
				other := uuid.New()
				Expect(called.db.WithTx(ctx, func(tx gorp.Tx) error {
					createUser(ctx, tx, other)
					return nil
				})).To(Succeed())
				otherKey := people.key(ctx, other)
				Expect(onLink.logIn(ctx, otherKey)).Error().
					To(MatchError(auth.ErrInvalidCredentials))

				By(
					"Refusing a token of someone else that is good on another connection",
				)
				token = MustSucceed(nearby.logIn(ctx, otherKey))
				Expect(onLink.call(ctx, token)).To(MatchError(auth.ErrInvalidToken))
				Expect(onLink.stream(ctx, token)).To(MatchError(auth.ErrInvalidToken))
				Expect(nearby.call(ctx, token)).To(Succeed())
				Expect(nearby.stream(ctx, token)).To(Succeed())
			},
			Entry("when it dialed", true),
			Entry("when it was dialed", false),
		)

		It("Should log in with its name and no permission", func(ctx SpecContext) {
			key := b.dial(ctx, a, "Core A", false)
			b.keep()
			Eventually(b.statusOf).WithArguments(ctx, key).Should(beConnected())
			Expect(a.scope.Load()).To(HaveValue(SatisfyAll(
				HaveField("Name", "Core B"), HaveField("Permissions", BeEmpty()),
			)))
		})

		DescribeTable("Should refuse a session and leave none open on the other Core",
			func(ctx SpecContext, change func(), reason string) {
				change()
				key := b.dial(ctx, a, "Core A", false)
				b.keep()
				Eventually(b.statusOf).WithArguments(ctx, key).Should(beDown(reason))
				Expect(a.logins.Load()).To(BeEquivalentTo(1))
				Expect(a.token.Load()).To(HaveValue(Equal("none")))
			},
			Entry("that is not narrowed", func() { a.scoped = false },
				"the other Core opened a session with too many rights"),
			Entry("of the key of a rack", func() { a.user = uuid.Nil() },
				"the API key of the link is not the key of a user"),
		)

		Describe("A Core of another minor release", func() {
			// reason is what a refused call says.
			reason := "Core A runs 9.41.0 and this Core runs " + version.Get()
			updated := func(ctx context.Context, key link.Key, release string) func() (
				link.Status, error,
			) {
				a.version.Store(&release)
				a.line.cut()
				return func() (link.Status, error) {
					b.clock.Advance(maxWait)
					return b.statusOf(ctx, key)
				}
			}

			It("Should be connected and take no other call than for an update",
				func(ctx SpecContext) {
					a.version.Store(new("9.41.0"))
					key := b.dial(ctx, a, "Core A", false)
					b.keep()
					Eventually(b.statusOf).WithArguments(ctx, key).
						Should(passOnlyUpdate("Core A", "Core B"))
					Expect(b.get(ctx, key, "/name")).Error().To(SatisfyAll(
						MatchError(link.ErrDown), MatchError(HavePrefix(reason)),
					))
				})

			It("Should be connected when it opened the link", func(ctx SpecContext) {
				b.version.Store(new("9.41.0"))
				key := a.answer(ctx)
				a.keep()
				b.dial(ctx, a, "Core A", true)
				b.keep()
				Eventually(a.statusOf).WithArguments(ctx, key).
					Should(passOnlyUpdate("Core B", "Core A"))
				Expect(a.get(ctx, key, "/name")).Error().
					To(MatchError(ContainSubstring("Core B runs 9.41.0")))
			})

			It("Should take each call again after its update", func(ctx SpecContext) {
				a.version.Store(new("9.41.0"))
				key := b.dial(ctx, a, "Core A", false)
				b.keep()
				Eventually(b.statusOf).WithArguments(ctx, key).
					Should(passOnlyUpdate("Core A", "Core B"))
				Eventually(updated(ctx, key, version.Get())).Should(beConnected())
				Expect(b.get(ctx, key, "/name")).To(Equal("Core A"))
			})

			It("Should take only an update after it got its release",
				func(ctx SpecContext) {
					key := b.dial(ctx, a, "Core A", false)
					b.keep()
					Eventually(b.statusOf).WithArguments(ctx, key).
						Should(beConnected())
					Eventually(updated(ctx, key, "9.41.0")).
						Should(passOnlyUpdate("Core A", "Core B"))
					Expect(b.get(ctx, key, "/name")).Error().
						To(MatchError(HavePrefix(reason)))
				})

			It("Should say that it shut down", func(ctx SpecContext) {
				a.version.Store(new("9.41.0"))
				key := b.dial(ctx, a, "Core A", false)
				b.keep()
				Eventually(b.statusOf).WithArguments(ctx, key).
					Should(passOnlyUpdate("Core A", "Core B"))
				a.link.Leave()
				Eventually(b.statusOf).WithArguments(ctx, key).
					Should(SatisfyAll(
						HaveField("Message", "Shut down"),
						HaveField("Details.State", link.StateShutDown),
						HaveField("Details.Version", HaveValue(Equal("9.41.0"))),
					))
			})

			It("Should name both releases when it refuses the link",
				func(ctx SpecContext) {
					a.version.Store(new("9.41.0"))
					a.connecting = func(w http.ResponseWriter, _ *http.Request) {
						a.refuse(w, errors.New("an answer of another release"))
					}
					key := b.dial(ctx, a, "Core A", false)
					b.keep()
					Eventually(b.statusOf).WithArguments(ctx, key).
						Should(SatisfyAll(
							beDown("Core A runs 9.41.0 and Core B runs "+version.Get()),
							beDown("an answer of another release"),
						))
				})

			It("Should say that it refused the API key", func(ctx SpecContext) {
				a.version.Store(new("9.41.0"))
				a.apiKey = "another key"
				key := b.dial(ctx, a, "Core A", false)
				b.keep()
				Eventually(b.statusOf).WithArguments(ctx, key).
					Should(needRepair("Core A refused the API key"))
			})
		})

		// anotherPatch returns another patch of the release of this Core.
		anotherPatch := func() string {
			parts := strings.SplitN(version.Get(), ".", 3)
			return parts[0] + "." + parts[1] + ".99"
		}

		It("Should show the last contact, and since when the state holds", func(
			ctx SpecContext,
		) {
			a.apiKey = "another key"
			key := b.dial(ctx, a, "Core A", false)
			b.keep()
			waitOf()
			first := MustSucceed(b.statusOf(ctx, key))
			Expect(first).To(needRepair("refused the API key"))
			release := anotherPatch()
			a.version.Store(&release)
			b.clock.Advance(waitOf())
			first.Details.Version = &release
			Eventually(b.statusOf).WithArguments(ctx, key).Should(Equal(first))
		})

		It("Should keep since when a link is away when it turns into an error", func(
			ctx SpecContext,
		) {
			key := b.dial(ctx, a, "Core A", false)
			b.keep()
			Eventually(b.statusOf).WithArguments(ctx, key).Should(beConnected())
			a.apiKey = "another key"
			a.token.Store(new("none"))
			a.line.cut()
			Eventually(b.statusOf).WithArguments(ctx, key).Should(beDown("ended"))
			lost := MustSucceed(b.statusOf(ctx, key)).Time
			b.clock.Advance(waitOf())
			Eventually(b.statusOf).WithArguments(ctx, key).Should(SatisfyAll(
				needRepair("Core A refused the API key"), HaveField("Time", lost),
			))
		})

		It("Should accept another patch of its release", func(ctx SpecContext) {
			release := anotherPatch()
			a.version.Store(new(release))
			key := b.dial(ctx, a, "Core A", false)
			b.keep()
			Eventually(b.statusOf).WithArguments(ctx, key).
				Should(beConnectedTo(release))
		})

		It("Should say why the other Core refused", func(ctx SpecContext) {
			key := b.dial(ctx, a, "Core A", true)
			b.keep()
			Eventually(b.statusOf).WithArguments(ctx, key).
				Should(beDown("no link of this Core answers the user"))
		})

		It("Should wait longer before each try, and at most 10 seconds",
			func(ctx SpecContext) {
				a.apiKey = "another key"
				b.dial(ctx, a, "Core A", false)
				b.keep()
				for _, seconds := range []int{1, 2, 4, 8, 10, 10} {
					wait := time.Duration(seconds) * time.Second
					Expect(waitOf()).To(Equal(wait))
					b.clock.Advance(wait)
				}
			})

		It("Should log in once for all its tries", func(ctx SpecContext) {
			b.dial(ctx, a, "Core A", true)
			b.keep()
			for range 4 {
				b.clock.Advance(waitOf())
			}
			Expect(a.logins.Load()).To(BeEquivalentTo(1))
		})

		It("Should end the login that shows which Core opened the link",
			func(ctx SpecContext) {
				toB := a.keepAnswering(ctx)
				b.dial(ctx, a, "Core A", true)
				b.keep()
				Eventually(a.statusOf).WithArguments(ctx, toB).Should(beConnected())
				Expect(b.logins.Load()).To(BeEquivalentTo(1))
				Expect(b.token.Load()).To(HaveValue(Equal("none")))
			})

		DescribeTable("Should log in again in the same try after a session",
			func(ctx SpecContext, ended error) {
				a.ended = ended
				key := b.dial(ctx, a, "Core A", false)
				b.keep()
				Eventually(b.statusOf).WithArguments(ctx, key).Should(beConnected())
				a.token.Store(new("none"))
				a.line.cut()
				Eventually(b.statusOf).WithArguments(ctx, key).Should(beDown(""))
				// One try is enough, so no status shows the ended session.
				b.clock.Advance(waitOf())
				Eventually(b.statusOf).WithArguments(ctx, key).Should(beConnected())
				Expect(a.logins.Load()).To(BeEquivalentTo(2))
				Expect(a.refusals.Load()).To(BeEquivalentTo(1))
			},
			Entry("that expired", auth.ErrExpiredToken),
			Entry("that the other Core ended", auth.ErrInvalidToken),
		)

		It("Should show at once that the other Core took back the API key", func(
			ctx SpecContext,
		) {
			key := b.dial(ctx, a, "Core A", false)
			b.keep()
			Eventually(b.statusOf).WithArguments(ctx, key).Should(beConnected())
			a.apiKey = "another key"
			a.token.Store(new("none"))
			a.line.cut()
			Eventually(b.statusOf).WithArguments(ctx, key).Should(beDown("ended"))
			b.clock.Advance(waitOf())
			Eventually(b.statusOf).WithArguments(ctx, key).
				Should(needRepair("Core A refused the API key"))
			// It waits for the clock, so it tries the key once and not in a loop.
			waitOf()
			Expect(a.refusals.Load()).To(BeEquivalentTo(1))
			Expect(a.denials.Load()).To(BeEquivalentTo(1))
		})

		It("Should open again on its own when its user is enabled", func(
			ctx SpecContext,
		) {
			key := b.dial(ctx, a, "Core A", false)
			b.keep()
			Eventually(b.statusOf).WithArguments(ctx, key).Should(beConnected())
			a.guests.fail(auth.ErrUserDisabled)
			a.token.Store(new("none"))
			a.line.cut()
			Eventually(b.statusOf).WithArguments(ctx, key).Should(beDown("ended"))
			b.clock.Advance(waitOf())
			Eventually(b.statusOf).WithArguments(ctx, key).
				Should(needRepair("The user of this link is disabled on Core A."))
			a.guests.fail(nil)
			b.clock.Advance(waitOf())
			Eventually(b.statusOf).WithArguments(ctx, key).Should(beConnected())
		})

		It("Should log in once per try when the other Core takes no session", func(
			ctx SpecContext,
		) {
			a.connecting = func(w http.ResponseWriter, _ *http.Request) {
				a.refuse(w, auth.ErrInvalidToken)
			}
			b.dial(ctx, a, "Core A", false)
			b.keep()
			for try := range 3 {
				wait := waitOf()
				Expect(a.logins.Load()).To(BeEquivalentTo(try + 1))
				b.clock.Advance(wait)
			}
		})

		It("Should log in with a new secret at once", func(ctx SpecContext) {
			a.apiKey = "new key"
			key := b.dial(ctx, a, "Core A", false)
			b.keep()
			// The next try with the refused key waits for the clock, which stands
			// still.
			Expect(waitOf()).To(Equal(time.Second))
			var changed secret.Key
			Expect(b.db.WithTx(ctx, func(tx gorp.Tx) error {
				changed = b.storeSecret(ctx, tx, "new key")
				return nil
			})).To(Succeed())
			b.apply(ctx, key, link.NewSetAction(link.SetPayload{
				Path: []string{"secret"}, Value: changed,
			}))
			Eventually(b.statusOf).WithArguments(ctx, key).Should(beConnected())
			Expect(a.logins.Load()).To(BeEquivalentTo(1))
		})

		It("Should log in with a file secret of the Core's own rack", func(
			ctx SpecContext,
		) {
			a.apiKey = "file key"
			l := link.Link{Name: "Core A", Route: link.Route{Variant: link.DialRoute{
				Address:   addressOf(a.server),
				Transport: tls.Transport{Variant: tls.PlaintextTransport{}},
			}}}
			Expect(b.db.WithTx(ctx, func(tx gorp.Tx) error {
				l.Secret = b.createFileSecret(ctx, tx, b.cfg.Rack)
				return b.link.NewWriter(tx).Create(ctx, &l)
			})).To(Succeed())
			b.keep()
			Eventually(b.statusOf).WithArguments(ctx, l.Key).Should(beConnected())
		})

		It("Should connect once it can read the links again", func(ctx SpecContext) {
			key := b.dial(ctx, a, "Core A", false)
			b.disk.failing.Store(true)
			b.keep()
			Expect(waitOf()).To(Equal(time.Second))
			b.disk.failing.Store(false)
			b.clock.Advance(time.Second)
			Eventually(b.statusOf).WithArguments(ctx, key).Should(beConnected())
		})

		It(
			"Should not stay connected in its status while a new address does not answer",
			func(ctx SpecContext) {
				silent := MustOpen(net.Listen("tcp", "127.0.0.1:0"))
				key := b.dial(ctx, a, "Core A", false)
				b.keep()
				Eventually(b.statusOf).WithArguments(ctx, key).Should(beConnected())
				b.apply(ctx, key, link.NewSetAction(link.SetPayload{
					Path:  []string{"route", "address"},
					Value: MustSucceed(xnet.Parse(silent.Addr().String())),
				}))
				Eventually(b.statusOf).WithArguments(ctx, key).Should(beConnecting())
			},
		)

		It("Should be connecting only until its first try ends", func(
			ctx SpecContext,
		) {
			a.server.Close()
			key := b.dial(ctx, a, "Core A", false)
			Expect(b.statusOf(ctx, key)).To(beConnecting())
			b.keep()
			for range 3 {
				wait := waitOf()
				Expect(b.statusOf(ctx, key)).To(beDown("cannot reach"))
				b.clock.Advance(wait)
			}
			waitOf()
			Expect(b.statusOf(ctx, key)).To(SatisfyAll(
				beDown("cannot reach"), HaveField("Details.Cluster", BeNil()),
			))
		})

		It("Should be connecting again after a start, with the last contact", func(
			ctx SpecContext,
		) {
			silent := MustSucceed(net.Listen("tcp", "127.0.0.1:0"))
			key := b.create(ctx, "Core A", link.Route{Variant: link.DialRoute{
				Address:   MustSucceed(xnet.Parse(silent.Addr().String())),
				Transport: tls.Transport{Variant: tls.PlaintextTransport{}},
			}})
			b.store(ctx, link.Status{
				Owner:   new(link.ResourceID(key)),
				Name:    "Core A",
				Time:    telem.Now(),
				Variant: status.VariantSuccess,
				Message: "Connected",
				Details: link.StatusDetails{
					Link: key, State: link.StateConnected, Version: new("0.63.0"),
					Cluster: &a.cluster,
				},
			})
			b.keep()
			lastContact := SatisfyAll(
				haveCluster(a),
				HaveField("Details.Version", HaveValue(Equal("0.63.0"))),
			)
			Eventually(b.statusOf).WithArguments(ctx, key).
				Should(SatisfyAll(beConnecting(), lastContact))
			Expect(silent.Close()).To(Succeed())
			Eventually(b.statusOf).WithArguments(ctx, key).
				Should(SatisfyAll(beDown(""), lastContact))
		})

		It("Should not be connecting when the other Core opens the link", func(
			ctx SpecContext,
		) {
			key := a.answer(ctx)
			Expect(a.statusOf(ctx, key)).To(beDown(""))
			a.keep()
			Eventually(a.statusOf).WithArguments(ctx, key).
				Should(beWaiting())
		})

		It(
			"Should name itself and the address at which it cannot reach the other one",
			func(
				ctx SpecContext,
			) {
				a.server.Close()
				key := b.dial(ctx, a, "Core A", false)
				b.keep()
				address := a.server.Listener.Addr().String()
				Eventually(b.statusOf).WithArguments(ctx, key).
					Should(HaveField("Description", "Core B cannot reach Core A at "+
						address+". Check the address, and that Core A is on."))
			},
		)

		DescribeTable("Should say what to do about a link that is down",
			func(ctx SpecContext, prepare, fail func(), want OmegaMatcher) {
				prepare()
				key := b.dial(ctx, a, "Core A", false)
				b.keep()
				if fail != nil {
					Eventually(b.statusOf).WithArguments(ctx, key).
						Should(beConnected())
					fail()
				}
				Eventually(b.statusOf).WithArguments(ctx, key).
					Should(want)
			},
			Entry(
				"when the other Core refuses the key",
				func() { a.apiKey = "another key" },
				nil,
				needRepair("Core A refused the API key of this link. Give the link a "+
					"new API key."),
			),
			Entry(
				"when the user of the link is disabled",
				func() { a.guests.fail(auth.ErrUserDisabled) },
				nil,
				needRepair("The user of this link is disabled on Core A. This link "+
					"opens again on its own when the user is enabled."),
			),
			Entry("when the other Core closes the connection before the link is open",
				func() { a.connecting = cutUpgrade }, nil,
				beDown("The connection to Core A ended. It opens again on its own.")),
			Entry("when the connection ends",
				func() {}, func() { a.line.cut() },
				beDown("The connection to Core A ended. It opens again on its own.")),
		)

		DescribeTable("Should say what to do about a link over TLS that is down",
			func(
				ctx SpecContext,
				route func(context.Context) link.Route,
				want OmegaMatcher,
			) {
				key := b.create(ctx, "Core A", route(ctx))
				b.keep()
				Eventually(b.statusOf).WithArguments(ctx, key).
					Should(want)
			},
			Entry(
				"when this Core does not trust the certificate",
				func(ctx context.Context) link.Route {
					other := selfSigned("127.0.0.1", time.Now().Add(time.Hour))
					return b.overTLS(ctx, a.serveTLS(nil), other.Leaf)
				},
				needRepair(
					"Core B does not trust the certificate of Core A. Add the CA "+
						"certificate of Core A to this link.",
				),
			),
			Entry(
				"when the certificate is for another address",
				func(ctx context.Context) link.Route {
					c := selfSigned("10.0.0.2", time.Now().Add(time.Hour))
					return b.overTLS(ctx, a.serveTLS(&cryptotls.Config{
						Certificates: []cryptotls.Certificate{c},
					}), c.Leaf)
				},
				needRepair(
					"The certificate of Core A is for another address. Give this "+
						"link an address in the certificate, or Core A a certificate for "+
						"this address.",
				),
			),
			Entry(
				"when the certificate has expired",
				func(ctx context.Context) link.Route {
					c := selfSigned("127.0.0.1", time.Now().Add(-time.Hour))
					return b.overTLS(ctx, a.serveTLS(&cryptotls.Config{
						Certificates: []cryptotls.Certificate{c},
					}), c.Leaf)
				},
				needRepair(
					"The certificate of Core A is not valid now. Renew it, and check "+
						"the clocks of both Cores.",
				),
			),
			Entry(
				"when the port has no TLS",
				func(ctx context.Context) link.Route {
					c := selfSigned("127.0.0.1", time.Now().Add(time.Hour))
					return b.overTLS(ctx, a.server, c.Leaf)
				},
				needRepair(
					"The port of Core A does not use TLS. Check the port, or set the "+
						"encryption of this link to None.",
				),
			),
			Entry("when the other Core refuses the version of TLS",
				func(ctx context.Context) link.Route {
					s := a.serveTLS(&cryptotls.Config{
						MinVersion: cryptotls.VersionTLS10,
						MaxVersion: cryptotls.VersionTLS11,
					})
					return b.overTLS(ctx, s, s.Certificate())
				},
				beDown("remote error: tls: protocol version not supported")),
		)

		It("Should say that the other Core uses TLS when the link does not", func(
			ctx SpecContext,
		) {
			s := httptest.NewServer(http.HandlerFunc(func(
				w http.ResponseWriter, r *http.Request,
			) {
				http.Redirect(
					w, r, "https://"+r.Host+r.RequestURI, http.StatusMovedPermanently,
				)
			}))
			DeferCleanup(s.Close)
			key := b.create(ctx, "Core A", link.Route{Variant: link.DialRoute{
				Address:   addressOf(s),
				Transport: tls.Transport{Variant: tls.PlaintextTransport{}},
			}})
			b.keep()
			Eventually(b.statusOf).WithArguments(ctx, key).Should(
				needRepair("Core A uses TLS. Set this link to TLS."),
			)
		})

		It("Should use its new name from the next report on", func(ctx SpecContext) {
			a.server.Close()
			key := b.dial(ctx, a, "Core A", false)
			b.keep()
			description := func(start string) OmegaMatcher {
				return HaveField("Description", HavePrefix(start))
			}
			Eventually(b.statusOf).WithArguments(ctx, key).
				Should(description("Core B cannot reach Core A at "))
			Expect(b.db.WithTx(ctx, func(tx gorp.Tx) error {
				return b.core.NewWriter(tx).Rename(ctx, "Test control")
			})).To(Succeed())
			Eventually(func() (link.Status, error) {
				b.clock.Advance(maxWait)
				return b.statusOf(ctx, key)
			}).Should(description("Test control cannot reach Core A at "))
		})

		It("Should say this Core while it has no name", func(ctx SpecContext) {
			a.server.Close()
			key := b.dial(ctx, a, "Core A", false)
			Expect(b.db.WithTx(ctx, func(tx gorp.Tx) error {
				return gorp.NewDelete[core.Key, *core.Core]().Exec(ctx, tx)
			})).To(Succeed())
			b.keep()
			Eventually(b.statusOf).WithArguments(ctx, key).Should(HaveField(
				"Description", HavePrefix("This Core cannot reach Core A at "),
			))
		})

		DescribeTable("Should say that this Core has no name",
			func(ctx SpecContext, release string) {
				a.version.Store(&release)
				key := b.dial(ctx, a, "Core A", false)
				Expect(b.db.WithTx(ctx, func(tx gorp.Tx) error {
					return gorp.NewDelete[core.Key, *core.Core]().Exec(ctx, tx)
				})).To(Succeed())
				b.keep()
				Eventually(b.statusOf).WithArguments(ctx, key).
					Should(needRepair("This Core has no name. Name it first."))
			},
			Entry("to a Core of its release", version.Get()),
			Entry("to a Core of another release", "9.41.0"),
		)

		It("Should connect over TLS", func(ctx SpecContext) {
			s := a.serveTLS(nil)
			key := b.create(ctx, "Core A", b.overTLS(ctx, s, s.Certificate()))
			b.keep()
			Eventually(b.statusOf).WithArguments(ctx, key).Should(beConnected())
			Expect(b.get(ctx, key, "/name")).To(Equal("Core A"))
		})

		Describe("To a Core that serves its API only over TLS", func() {
			var secure *runningCore
			BeforeEach(func(ctx SpecContext) {
				secure = openCore(
					ctx, "Core C", link.ServiceConfig{PlaintextServed: new(false)},
				)
			})

			It("Should not connect over plain TCP", func(ctx SpecContext) {
				key := b.dial(ctx, secure, "Core C", false)
				b.keep()
				Eventually(b.statusOf).WithArguments(ctx, key).
					Should(needRepair("Core C uses TLS. Set this link to TLS."))
			})

			It("Should connect over TLS", func(ctx SpecContext) {
				s := secure.serveTLS(nil)
				key := b.create(ctx, "Core C", b.overTLS(ctx, s, s.Certificate()))
				b.keep()
				Eventually(b.statusOf).WithArguments(ctx, key).Should(beConnected())
				Expect(b.get(ctx, key, "/name")).To(Equal("Core C"))
			})
		})

		It("Should write one status for tries that fail for one cause",
			func(ctx SpecContext) {
				a.server.Close()
				key := b.dial(ctx, a, "Core A", false)
				b.keep()
				Expect(waitOf()).To(Equal(time.Second))
				first := MustSucceed(b.statusOf(ctx, key))
				Expect(first).To(beDown("cannot reach"))
				for range 3 {
					b.clock.Advance(waitOf())
				}
				Expect(waitOf()).To(Equal(8 * time.Second))
				Expect(b.statusOf(ctx, key)).To(Equal(first))
			})

		DescribeTable("Should connect again after the connection ends",
			func(ctx SpecContext, lived, wait time.Duration) {
				a.guests.refuseKey()
				key := b.dial(ctx, a, "Core A", false)
				b.keep()
				Expect(waitOf()).To(Equal(time.Second))
				a.guests.takeKey()
				b.clock.Advance(time.Second)
				Eventually(b.statusOf).WithArguments(ctx, key).Should(beConnected())
				b.clock.Advance(lived)
				a.line.cut()
				Eventually(b.statusOf).WithArguments(ctx, key).
					Should(SatisfyAll(beDown(""), haveCluster(a)))
				Expect(waitOf()).To(Equal(wait))
				// Core A can need a moment to see the cut, and refuses a try until
				// then.
				Eventually(func() (link.Status, error) {
					b.clock.Advance(maxWait)
					return b.statusOf(ctx, key)
				}).Should(beConnected())
			},
			Entry("soon, when it had settled", 10*time.Second, time.Second),
			Entry("later, when it ended at once", 9*time.Second, 2*time.Second),
		)

		// call sends a request over a link of b that a holds, and returns its error.
		call := func(ctx SpecContext, key link.Key) <-chan error {
			GinkgoHelper()
			ended := make(chan error, 1)
			go func() {
				_, err := b.get(ctx, key, "/hold")
				ended <- err
			}()
			Eventually(a.held).Should(Receive())
			return ended
		}

		It("Should keep a link connected through a new name", func(ctx SpecContext) {
			key := b.dial(ctx, a, "Core A", false)
			b.keep()
			Eventually(b.statusOf).WithArguments(ctx, key).Should(beConnected())
			ended := call(ctx, key)
			b.apply(ctx, key, link.NewSetAction(link.SetPayload{
				Path: []string{"name"}, Value: "Core C",
			}))
			Consistently(ended).ShouldNot(Receive())
			Expect(b.get(ctx, key, "/name")).To(Equal("Core A"))
			a.line.cut()
			Eventually(ended).Should(Receive(
				MatchError(ContainSubstring("the link to Core C ended")),
			))
		}, SpecTimeout(20*time.Second))

		It("Should keep a new name when a report began before the rename",
			func(ctx SpecContext) {
				key := b.dial(ctx, a, "Core A", false)
				b.keep()
				Eventually(b.statusOf).WithArguments(ctx, key).Should(beConnected())
				gate := make(chan struct{})
				b.clock.gate.Store(&gate)
				a.line.cut()
				Eventually(b.clock.gate.Load).Should(BeNil())
				b.apply(ctx, key, link.NewSetAction(link.SetPayload{
					Path: []string{"name"}, Value: "Core C",
				}))
				close(gate)
				Eventually(b.statusOf).WithArguments(ctx, key).Should(SatisfyAll(
					HaveField("Message", "Not connected"),
					HaveField("Name", "Core C"),
				))
			}, SpecTimeout(20*time.Second))

		It("Should connect again with a new secret", func(ctx SpecContext) {
			key := b.dial(ctx, a, "Core A", false)
			b.keep()
			Eventually(b.statusOf).WithArguments(ctx, key).Should(beConnected())
			ended := call(ctx, key)
			var changed secret.Key
			Expect(b.db.WithTx(ctx, func(tx gorp.Tx) error {
				changed = b.createSecret(ctx, tx)
				return nil
			})).To(Succeed())
			b.apply(ctx, key, link.NewSetAction(link.SetPayload{
				Path: []string{"secret"}, Value: changed,
			}))
			Eventually(ended).Should(Receive(MatchError(freighter.ErrInterrupted)))
			Eventually(func() (string, error) {
				return b.get(ctx, key, "/name")
			}).Should(Equal("Core A"))
		}, SpecTimeout(20*time.Second))

		It("Should pass calls over the other links while one ends slowly",
			func(ctx SpecContext) {
				c := openCore(ctx, "Core C")
				toA := b.dial(ctx, a, "Core A", false)
				toC := b.dial(ctx, c, "Core C", false)
				b.keep()
				for _, key := range []link.Key{toA, toC} {
					Eventually(b.statusOf).WithArguments(ctx, key).
						Should(beConnected())
				}
				ended := call(ctx, toA)
				gate := make(chan struct{})
				DeferCleanup(func() { close(gate) })
				b.clock.gate.Store(&gate)
				b.remove(ctx, toA)
				Eventually(ended).Should(Receive(MatchError(freighter.ErrInterrupted)))
				named := make(chan string, 1)
				go func() {
					defer GinkgoRecover()
					named <- MustSucceed(b.get(ctx, toC, "/name"))
				}()
				Eventually(named).Should(Receive(Equal("Core C")))
			}, SpecTimeout(20*time.Second))

		It("Should end the connection of a link that is deleted",
			func(ctx SpecContext) {
				toB := a.keepAnswering(ctx)
				toA := b.dial(ctx, a, "Core A", true)
				b.keep()
				Eventually(a.statusOf).WithArguments(ctx, toB).Should(beConnected())
				b.remove(ctx, toA)
				Eventually(func() error {
					_, err := b.get(ctx, toA, "/name")
					return err
				}).Should(MatchError(link.ErrDown))
				Eventually(a.statusOf).WithArguments(ctx, toB).Should(beDown(""))
			})
	})

	Describe("Connected", func() {
		It("Should tell each connection of a link once, and no end of one", func(
			ctx SpecContext,
		) {
			// ups records the links that came up on c.
			ups := func(c *runningCore) func() []link.Key {
				var (
					mu   sync.Mutex
					keys []link.Key
				)
				DeferCleanup(c.link.Connected().OnChange(
					func(_ context.Context, key link.Key) {
						mu.Lock()
						defer mu.Unlock()
						keys = append(keys, key)
					},
				))
				return func() []link.Key {
					mu.Lock()
					defer mu.Unlock()
					return slices.Clone(keys)
				}
			}
			onA, onB := ups(a), ups(b)
			toB := a.keepAnswering(ctx)
			toA := b.dial(ctx, a, "Core A", true)
			b.keep()
			Eventually(onA).Should(Equal([]link.Key{toB}))
			Eventually(onB).Should(Equal([]link.Key{toA}))
			Eventually(a.statusOf).WithArguments(ctx, toB).Should(beConnected())
			Eventually(b.statusOf).WithArguments(ctx, toA).Should(beConnected())

			a.line.cut()
			Eventually(a.statusOf).WithArguments(ctx, toB).
				ShouldNot(beConnected())
			Eventually(b.statusOf).WithArguments(ctx, toA).
				ShouldNot(beConnected())
			Expect(onA()).To(Equal([]link.Key{toB}))
			Expect(onB()).To(Equal([]link.Key{toA}))

			b.clock.Advance(waitOf())
			Eventually(onA).Should(Equal([]link.Key{toB, toB}))
			Eventually(onB).Should(Equal([]link.Key{toA, toA}))
		})
	})

	Describe("Traffic", func() {
		It("Should tell the copies of the last 10 seconds of each connected link", func(
			ctx SpecContext,
		) {
			toB := a.keepAnswering(ctx)
			a.link.CountSent(toB, telem.Kilobyte)
			Expect(a.link.Traffic()).To(BeEmpty())
			toA := b.dial(ctx, a, "Core A", true)
			b.keep()
			Eventually(a.statusOf).WithArguments(ctx, toB).Should(beConnected())
			Eventually(b.statusOf).WithArguments(ctx, toA).Should(beConnected())
			Eventually(b.link.Traffic).Should(ConsistOf(And(
				HaveField("Link", toA),
				HaveField("Delay", And(
					BeNumerically(">", 0), BeNumerically("<", telem.Second),
				)),
			)))

			b.link.CountSent(toA, 20*telem.Kilobyte)
			b.link.CountSent(toA, 10*telem.Kilobyte)
			b.link.CountReceived(toA, 50*telem.Kilobyte)
			b.link.CountSent(uuid.New(), telem.Gigabyte)
			b.link.CountReceived(uuid.New(), telem.Gigabyte)
			rates := func(sent, received telem.Size) OmegaMatcher {
				return ConsistOf(And(
					HaveField("Sent", sent), HaveField("Received", received),
				))
			}
			Expect(b.link.Traffic()).To(rates(0, 0))
			b.clock.Advance(time.Second)
			Expect(b.link.Traffic()).To(rates(3*telem.Kilobyte, 5*telem.Kilobyte))
			b.clock.Advance(9 * time.Second)
			b.link.CountSent(toA, 10*telem.Kilobyte)
			Expect(b.link.Traffic()).To(rates(3*telem.Kilobyte, 5*telem.Kilobyte))
			b.clock.Advance(time.Second)
			Expect(b.link.Traffic()).To(rates(telem.Kilobyte, 0))

			a.line.cut()
			Eventually(b.link.Traffic).Should(BeEmpty())
		})
	})

	Describe("Leave", func() {
		DescribeTable("the status on the other Core, whoever dialed",
			func(ctx SpecContext, isDialer bool, end func(*runningCore), want func(
				name string,
			) OmegaMatcher,
			) {
				ends, sees, name := a, b, "Core A"
				var key link.Key
				if isDialer {
					ends, sees, name = b, a, "Core B"
					key = a.keepAnswering(ctx)
					b.dial(ctx, a, "Core A", true)
				} else {
					key = b.dial(ctx, a, "Core A", false)
				}
				b.keep()
				Eventually(sees.statusOf).WithArguments(ctx, key).
					Should(beConnected())
				end(ends)
				Eventually(sees.statusOf).WithArguments(ctx, key).Should(want(name))
			},
			Entry("a Core that answered shuts down",
				false, func(c *runningCore) { c.link.Leave() }, beShutDown),
			Entry("a Core that dialed shuts down",
				true, func(c *runningCore) { c.link.Leave() }, shutDownAnswered),
			Entry("a Core that answered closes and says nothing",
				false, closeSilently, endConnection),
			Entry("a Core that dialed closes and says nothing",
				true, closeSilently, endAnswered),
		)

		DescribeTable("Should say why a Core that shut down refuses when it comes back",
			func(ctx SpecContext, change func(), want OmegaMatcher, release string) {
				key := b.dial(ctx, a, "Core A", false)
				b.keep()
				Eventually(b.statusOf).WithArguments(ctx, key).Should(beConnected())
				a.link.Leave()
				Eventually(b.statusOf).WithArguments(ctx, key).
					Should(beShutDown("Core A"))
				change()
				Eventually(func() (link.Status, error) {
					b.clock.Advance(maxWait)
					return b.statusOf(ctx, key)
				}).Should(SatisfyAll(
					want,
					HaveField("Details.Version", HaveValue(Equal(release))),
				))
			},
			Entry("another release", func() {
				a.version.Store(new("9.41.0"))
				a.connecting = func(w http.ResponseWriter, _ *http.Request) {
					a.refuse(w, errors.New("an answer of another release"))
				}
			}, beDown("Core A runs 9.41.0"), "9.41.0"),
			Entry("the API key", func() {
				a.apiKey = "another key"
				a.token.Store(new("none"))
			}, needRepair("Core A refused the API key"), version.Get()),
		)

		DescribeTable("Should keep the status",
			func(ctx SpecContext, isOff bool) {
				key := b.dial(ctx, a, "Core A", false)
				b.keep()
				Eventually(b.statusOf).WithArguments(ctx, key).Should(beConnected())
				a.link.Leave()
				if isOff {
					a.server.Close()
				}
				Eventually(b.statusOf).WithArguments(ctx, key).
					Should(beShutDown("Core A"))
				first := MustSucceed(b.statusOf(ctx, key))
				for range 3 {
					b.clock.Advance(waitOf())
				}
				waitOf()
				Expect(b.statusOf(ctx, key)).To(Equal(first))
			},
			Entry("while the Core is off", true),
			Entry("while the Core shuts down and still opens connections", false),
		)

		DescribeTable("Should say goodbye while the last connection is on its way out",
			func(ctx SpecContext, query string) {
				a.keepAnswering(ctx)
				goodbye := a.visit(ctx, "")
				a.visit(ctx, "?serve=true")
				left := make(chan struct{})
				go func() {
					defer close(left)
					a.link.Leave()
				}()
				Eventually(goodbye).Should(BeClosed())
				next := MustSucceed(conn.Dial(ctx, conn.DialConfig{
					Address: a.server.Listener.Addr().String(),
					URL:     "/api/v1/link/connect" + query,
					Header: http.Header{
						"Authorization": {"Bearer " + *a.token.Load()},
					},
					Errors: errors.NewCodec(validate.ErrorProvider()),
				}))
				ended := make(chan error, 1)
				go func() {
					ended <- conn.NewCaller(alamos.Instrumentation{}).
						Use(
							next, func(conn.Calls) error { return nil }, func() {},
						)
				}()
				Eventually(ended).WithTimeout(10 * time.Second).
					Should(Receive(MatchError(conn.ErrShutDown)))
				Eventually(left).Should(BeClosed())
			},
			Entry("to a Core that calls this one", ""),
			Entry("to a Core that this one calls", "?serve=true"),
		)

		It("Should show the new name of a link while the Core is off", func(
			ctx SpecContext,
		) {
			key := b.dial(ctx, a, "Core A", false)
			b.keep()
			Eventually(b.statusOf).WithArguments(ctx, key).Should(beConnected())
			a.link.Leave()
			a.server.Close()
			Eventually(b.statusOf).WithArguments(ctx, key).Should(beShutDown("Core A"))
			b.apply(ctx, key, link.NewSetAction(link.SetPayload{
				Path: []string{"name"}, Value: "Core C",
			}))
			Eventually(func() (link.Status, error) {
				b.clock.Advance(maxWait)
				return b.statusOf(ctx, key)
			}).Should(SatisfyAll(beShutDown("Core C"), HaveField("Name", "Core C")))
		})

		It("Should show the goodbye when both Cores call and all connections end",
			func(ctx SpecContext) {
				a.keepAnswering(ctx)
				key := b.dial(ctx, a, "Core A", true)
				b.keep()
				Eventually(b.statusOf).WithArguments(ctx, key).Should(beConnected())
				// A Core that has not begun to serve the link cannot say goodbye.
				Expect(b.get(ctx, key, "/name")).To(Equal("Core A"))
				a.link.Leave()
				a.line.cut()
				Eventually(b.statusOf).WithArguments(ctx, key).
					Should(beShutDown("Core A"))
			})

		// storeShutDown stores the status that c kept from before a restart, of a link
		// to the Core with the given name. The description ends with next.
		storeShutDown := func(
			ctx context.Context,
			c *runningCore,
			key link.Key,
			name, next string,
		) link.Status {
			GinkgoHelper()
			st := link.Status{
				Owner:       new(link.ResourceID(key)),
				Name:        name,
				Time:        telem.Now(),
				Variant:     status.VariantDisabled,
				Message:     "Shut down",
				Description: name + " said that it shut down. " + next,
				Details: link.StatusDetails{
					Link: key, State: link.StateShutDown, Version: new("0.63.0"),
				},
			}
			c.store(ctx, st)
			return MustSucceed(c.statusOf(ctx, key))
		}

		DescribeTable("Should warn when a Core that shut down opens the link again",
			func(ctx SpecContext, connecting http.HandlerFunc, want OmegaMatcher) {
				a.connecting = connecting
				key := b.dial(ctx, a, "Core A", false)
				storeShutDown(ctx, b, key, "Core A", againWhenOn("Core A"))
				b.keep()
				// A Core that answers no call has ten seconds.
				Eventually(b.statusOf).WithTimeout(20*time.Second).
					WithArguments(ctx, key).Should(want)
			},
			Entry("and goes silent", openSilently,
				beDown("The connection to Core A ended")),
			Entry("and answers no call",
				func(w http.ResponseWriter, r *http.Request) {
					a.isStuck.Store(true)
					a.connect(w, r)
				}, beDown("Core A did not answer in time. This link opens again")),
			Entry("and runs another release by then",
				func(w http.ResponseWriter, r *http.Request) {
					a.version.Store(new("9.41.0"))
					a.connect(w, r)
				}, passOnlyUpdate("Core A", "Core B")),
		)

		It("Should keep the status over a restart of a Core that answers", func(
			ctx SpecContext,
		) {
			key := a.answer(ctx)
			before := storeShutDown(ctx, a, key, "Core B", opensWhenOn("Core B"))
			a.keep()
			Eventually(func() error {
				_, err := a.get(ctx, key, "/name")
				return err
			}).Should(MatchError(ContainSubstring("Core B: the link is down")))
			Expect(a.statusOf(ctx, key)).To(Equal(before))
		})

		It("Should keep the status over a restart of a Core that dials", func(
			ctx SpecContext,
		) {
			a.server.Close()
			key := b.dial(ctx, a, "Core A", false)
			before := storeShutDown(ctx, b, key, "Core A", againWhenOn("Core A"))
			b.keep()
			for range 3 {
				b.clock.Advance(waitOf())
			}
			waitOf()
			Expect(b.statusOf(ctx, key)).To(Equal(before))
		})

		// connectUnstored connects b to a while a can store nothing, then lets a store
		// again. It returns the link of a, and since when it is connected.
		connectUnstored := func(ctx context.Context) (link.Key, telem.TimeStamp) {
			GinkgoHelper()
			key := a.answer(ctx)
			a.keep()
			Eventually(a.statusOf).WithArguments(ctx, key).
				Should(beWaiting())
			a.disk.isFull.Store(true)
			b.dial(ctx, a, "Core A", true)
			b.keep()
			// The link stays connected, so nothing else reports on it.
			Eventually(a.disk.refused.Load).Should(BeEquivalentTo(2))
			Eventually(a.clock.Deadlines).Should(HaveLen(1))
			a.disk.isFull.Store(false)
			return key, telem.NewTimeStamp(a.clock.Now())
		}

		It("Should store a status later when its write fails", func(ctx SpecContext) {
			key, since := connectUnstored(ctx)
			a.clock.Advance(maxWait)
			Eventually(a.statusOf).WithArguments(ctx, key).Should(SatisfyAll(
				beConnected(), HaveField("Time", since),
			))
		})

		It("Should open a new link while a status waits for its next write", func(
			ctx SpecContext,
		) {
			connectUnstored(ctx)
			key := a.dial(ctx, b, "Core C", false)
			Eventually(a.statusOf).WithArguments(ctx, key).Should(beConnected())
		})

		It("Should correct the text of a stored status and keep since when it holds",
			func(ctx SpecContext) {
				key := a.answer(ctx)
				stored := MustSucceed(a.statusOf(ctx, key))
				stored.Message = "Away"
				a.store(ctx, stored)
				a.keep()
				Eventually(a.statusOf).WithArguments(ctx, key).Should(SatisfyAll(
					beWaiting(),
					HaveField("Time", stored.Time),
				))
			})

		It("Should not say that another address shut down", func(ctx SpecContext) {
			silent := MustOpen(net.Listen("tcp", "127.0.0.1:0"))
			key := b.dial(ctx, a, "Core A", false)
			b.keep()
			Eventually(b.statusOf).WithArguments(ctx, key).Should(beConnected())
			a.link.Leave()
			Eventually(b.statusOf).WithArguments(ctx, key).Should(beShutDown("Core A"))
			b.apply(ctx, key, link.NewSetAction(link.SetPayload{
				Path:  []string{"route", "address"},
				Value: MustSucceed(xnet.Parse(silent.Addr().String())),
			}))
			Eventually(b.statusOf).WithArguments(ctx, key).Should(SatisfyAll(
				beConnecting(),
				HaveField("Details.Version", BeNil()),
				HaveField("Details.Cluster", BeNil()),
			))
		})
	})

	Describe("Accept", func() {
		// request asks a for a connection over which the caller serves its API.
		request := func(ctx context.Context) error {
			GinkgoHelper()
			req := httptest.NewRequestWithContext(
				ctx, http.MethodGet, "/api/v1/link/connect?serve=true", http.NoBody,
			)
			return a.link.Accept(httptest.NewRecorder(), req, a.user)
		}
		// waitToEnter makes a request that waits for the last connection to end.
		waitToEnter := func(ctx context.Context) <-chan error {
			GinkgoHelper()
			accepted := make(chan error, 1)
			go func() {
				defer GinkgoRecover()
				accepted <- request(ctx)
			}()
			Eventually(a.clock.Deadlines).Should(HaveLen(1))
			return accepted
		}

		It("Should refuse a user that no link answers", func(ctx SpecContext) {
			a.keep()
			Expect(request(ctx)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("no link of this Core answers the user")),
			))
		})

		It("Should wait for the last connection of a link to end", func(
			ctx SpecContext,
		) {
			toB := a.keepAnswering(ctx)
			key := b.dial(ctx, a, "Core A", true)
			b.keep()
			Eventually(a.statusOf).WithArguments(ctx, toB).Should(beConnected())
			accepted := waitToEnter(ctx)
			b.remove(ctx, key)
			// This Core lets the user in, then finds that the request has no protocol.
			Eventually(accepted).Should(Receive(
				MatchError(ContainSubstring("upgrade: must be")),
			))
		})

		It("Should refuse a second connection of one link", func(ctx SpecContext) {
			toB := a.keepAnswering(ctx)
			b.dial(ctx, a, "Core A", true)
			b.keep()
			Eventually(a.statusOf).WithArguments(ctx, toB).Should(beConnected())
			accepted := waitToEnter(ctx)
			a.clock.Advance(2 * time.Second)
			Eventually(accepted).Should(Receive(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("another Core is connected as this user")),
			)))
			Expect(a.statusOf(ctx, toB)).To(beConnected())
		})
	})

	Describe("Calls", func() {
		It("Should fail with ErrDown for a link that does not exist",
			func(ctx SpecContext) {
				Expect(b.get(ctx, uuid.New(), "/name")).
					Error().To(MatchError(link.ErrDown))
			})

		It("Should name the Core that it cannot reach", func(ctx SpecContext) {
			key := a.keepAnswering(ctx)
			Expect(a.get(ctx, key, "/name")).Error().To(SatisfyAll(
				MatchError(link.ErrDown),
				MatchError(ContainSubstring("Core B: the link is down")),
				Not(MatchError(freighter.ErrInterrupted)),
			))
		})

		It("Should say that a Core may have acted on a call when the link ends",
			func(ctx SpecContext) {
				key := b.dial(ctx, a, "Core A", false)
				b.keep()
				Eventually(b.statusOf).WithArguments(ctx, key).Should(beConnected())
				failed := make(chan error, 1)
				go func() {
					_, err := b.get(ctx, key, "/hold")
					failed <- err
				}()
				Eventually(a.held).Should(Receive())
				a.line.cut()
				Eventually(failed).Should(Receive(SatisfyAll(
					MatchError(freighter.ErrInterrupted),
					Not(MatchError(link.ErrDown)),
					MatchError("the link to Core A ended during the call, so Core A "+
						"may have acted on it"),
				)))
			})

		DescribeTable("Should fail when the end of the link cuts an answer",
			func(ctx SpecContext, header, half string) {
				a.half.Store(new(
					"HTTP/1.1 200 OK\r\n" + header + "\r\n\r\n" + half,
				))
				key := b.dial(ctx, a, "Core A", false)
				b.keep()
				Eventually(b.statusOf).WithArguments(ctx, key).Should(beConnected())
				var got strings.Builder
				Expect(b.copyFrom(ctx, key, "/half", writerFunc(
					func(p []byte) (int, error) {
						a.line.cut()
						return got.Write(p)
					},
				))).To(MatchError(freighter.ErrInterrupted))
				Expect(got.String()).To(Equal("done"))
			},
			Entry("with a length", "Content-Length: 8", "done"),
			Entry("in chunks", "Transfer-Encoding: chunked", "4\r\ndone\r\n"),
			Entry("that lasts until the server closes", "Connection: close", "done"),
		)
	})

	Describe("Listener", func() {
		It("Should end with net.ErrClosed when it is closed", func() {
			l := a.link.Listener()
			Expect(l.Close()).To(Succeed())
			Expect(l.Accept()).Error().To(MatchError(net.ErrClosed))
		})
	})
})

var _ = Describe("ErrorProvider", func() {
	codec := errors.NewCodec(link.ErrorProvider())
	DescribeTable("Should keep an error, its type, and its text over the wire",
		func(sent errors.Payload) {
			err := codec.Decode(sent)
			Expect(err).To(SatisfyAll(
				MatchError(link.ErrDown), MatchError(sent.Data),
			))
			Expect(codec.Encode(err, false)).To(Equal(sent))
		},
		Entry("down", codec.Encode(link.ErrDown, false)),
		Entry("down, with the Core",
			codec.Encode(errors.Wrap(link.ErrDown, "Core A"), false)),
		Entry("down, with a cause in other words",
			errors.Payload{Type: "sy.link.down", Data: "Core A refused the key"}),
		Entry("another release",
			errors.Payload{Type: "sy.link.release", Data: "Core A runs 0.64.0"}),
	)

	DescribeTable("Should tell a link with no connection from other causes",
		func(err error, isDisconnected bool) {
			Expect(link.IsDisconnected(err)).To(Equal(isDisconnected))
		},
		Entry("no connection", errors.Wrap(link.ErrDown, "Core A"), true),
		Entry("a refused key", codec.Decode(errors.Payload{
			Type: "sy.link.down", Data: "Core A refused the key",
		}), false),
		Entry("another release", codec.Decode(errors.Payload{
			Type: "sy.link.release", Data: "Core A runs 0.64.0",
		}), false),
		Entry("an error of the other Core", validate.ErrValidation, false),
		Entry("no error", nil, false),
	)

	It("Should leave other errors to other providers", func() {
		Expect(codec.Encode(validate.ErrValidation, false).Type).
			ToNot(HavePrefix("sy.link"))
	})
})
