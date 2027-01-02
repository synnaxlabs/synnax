// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package link

import (
	"context"
	"crypto/tls"
	"maps"
	"net"
	nethttp "net/http"
	"reflect"
	"slices"
	"sync"
	"sync/atomic"
	"time"
	"uuid"

	"github.com/samber/lo"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/freighter/http"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/synnax/pkg/service/link/conn"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	svctls "github.com/synnaxlabs/synnax/pkg/service/tls"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/synnax/pkg/version"
	"github.com/synnaxlabs/x/breaker"
	"github.com/synnaxlabs/x/errors"
	xnet "github.com/synnaxlabs/x/net"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	xtime "github.com/synnaxlabs/x/time"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
	"golang.org/x/sync/errgroup"
)

const (
	// defaultPort is the port of a Core whose address names none.
	defaultPort = 9090
	// maxRetryInterval is the longest wait before a Core dials again, and the wait
	// before it writes a status again.
	maxRetryInterval = 10 * time.Second
	// settleTime is how long a link must live before the wait starts again at its
	// shortest. A Core that accepts and ends at once would get a try each second.
	settleTime = 10 * time.Second
	// openTimeout bounds each attempt to open a link.
	openTimeout = 10 * time.Second
	// leaveTimeout is how long a new connection waits for the last one of its user to
	// end. A connection whose line was cut ends within a second.
	leaveTimeout = 2 * time.Second
	// serveParam is the query parameter of a connection over which the Core that dials
	// serves its API.
	serveParam = "serve"
)

// peer keeps one stored link connected while Run holds it.
type peer struct {
	// link gets a new name while the peer lives. A new route or secret ends the peer.
	link   atomic.Pointer[Link]
	caller *conn.Caller
	// ctx ends when the link changes, when it is deleted, or when Run ends.
	ctx    context.Context
	cancel context.CancelFunc
	// refusal is the releaseError for each call that updatePaths does not hold, or nil
	// for a Core of the same minor release.
	refusal atomic.Pointer[error]
	// token is the login for each try to dial, until the other Core refuses it. Only
	// the goroutine that dials uses it. A login for each try would store a session on
	// the other Core each time.
	token string
	// reporting guards reported and isUnstored.
	reporting sync.Mutex
	// reported is the last status of the link.
	reported Status
	// isUnstored is true when the last write of reported failed.
	isUnstored bool
	// version and cluster are the version and the cluster key of the other Core at the
	// last contact, or nil. Only the goroutine that reports uses them.
	version *string
	cluster *uuid.UUID
	// done closes when the peer dials no more. It is nil when the other Core dials.
	done chan struct{}
	// guests are the sessions of the people here on the other Core.
	guests guests
	// sent and received count the bytes of copies over the link.
	sent, received meter
}

// canHold reports whether p can stay connected for l.
func (p *peer) canHold(l Link) bool {
	held := p.link.Load()
	return held.Secret == l.Secret && reflect.DeepEqual(held.Route, l.Route)
}

// Run keeps each stored link connected until ctx ends. Call it once.
func (s *Service) Run(ctx context.Context) error {
	s.notify()
	defer s.table.Observe().OnChange(func(
		context.Context,
		gorp.TxReader[Key, *Link],
	) {
		s.notify()
	})()
	retry, err := s.newRetry()
	if err != nil {
		return err
	}
	var dialing sync.WaitGroup
	defer dialing.Wait()
	defer s.keep(ctx, &dialing, nil)
	stop := func() bool { return false }
	defer func() { stop() }()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-s.changed:
			stop()
		}
		var links []Link
		if err := s.NewRetrieve().Entries(&links).Exec(ctx, s.cfg.DB); err != nil {
			if ctx.Err() != nil {
				return nil
			}
			s.cfg.L.Error("failed to read the links", zap.Error(err))
			if !retry.Wait(ctx) {
				return nil
			}
			s.notify()
			continue
		}
		retry.Reset()
		s.keep(ctx, &dialing, links)
		if err := s.storeStatuses(); err != nil {
			s.cfg.L.Error("failed to set the status of a link again", zap.Error(err))
			// A wait here would hold up the next change of the links.
			stop = s.cfg.Clock.RunAt(
				s.cfg.Clock.Now().Add(maxRetryInterval), s.notify,
			).Stop
		}
	}
}

// notify makes Run read the links and store each status that is not stored.
func (s *Service) notify() {
	select {
	case s.changed <- struct{}{}:
	default:
	}
}

// newRetry returns the breaker that waits before this Core tries again.
func (s *Service) newRetry() (breaker.Breaker, error) {
	return breaker.NewBreaker(breaker.Config{
		BaseInterval: time.Second,
		Scale:        2,
		MaxInterval:  maxRetryInterval,
		MaxRetries:   breaker.InfiniteRetries,
		Clock:        s.cfg.Clock,
	})
}

// keep starts a peer for each of links that has none which can hold it, and ends every
// other peer. It does not wait for one that ends, because a dead line can hold it up.
func (s *Service) keep(ctx context.Context, dialing *sync.WaitGroup, links []Link) {
	wanted, ending := s.endPeers(links)
	for key, l := range wanted {
		p := &peer{caller: conn.NewCaller(s.cfg.Instrumentation)}
		p.link.Store(&l)
		p.ctx, p.cancel = context.WithCancel(ctx)
		p.guests.bySession = make(map[auth.SessionKey]*guest)
		ended, isReplacement := ending[key]
		// The status of a link that changed can be about another Core.
		if !isReplacement {
			p.reported = s.storedStatus(ctx, l)
			p.version = p.reported.Details.Version
			p.cluster = p.reported.Details.Cluster
		}
		route, isDialing := l.Route.Variant.(DialRoute)
		// The stored status can still say that the link is connected. Nothing else can
		// report on p before it is in the map.
		if isDialing {
			p.done = make(chan struct{})
		}
		s.report(p, unopened(l))
		s.peers.Lock()
		s.peers.byKey[key] = p
		s.peers.Unlock()
		if !isDialing {
			continue
		}
		dialing.Go(func() {
			defer close(p.done)
			// The other Core refuses a second connection of one link.
			if ended != nil {
				<-ended
			}
			s.dialUntilStopped(p, route)
		})
	}
}

// storedStatus returns the status that this Core stored for l before it started, or a
// zero status.
func (s *Service) storedStatus(ctx context.Context, l Link) Status {
	var st Status
	if err := s.cfg.Status.NewRetrieve[StatusDetails]().
		Where(status.MatchOwners[StatusDetails](l.ResourceID())).
		Entry(&st).
		Exec(ctx, s.cfg.DB); err != nil {
		if errors.Skip(err, query.ErrNotFound) != nil && ctx.Err() == nil {
			s.cfg.L.Error("failed to read the status of a link", zap.Error(err))
		}
		return Status{}
	}
	return st
}

// endPeers ends each peer that can hold none of links. It returns the links that need a
// new peer, and an entry for each ended peer: what closes when it dials no more, or nil
// when the other Core dials.
func (s *Service) endPeers(links []Link) (map[Key]Link, map[Key]<-chan struct{}) {
	wanted := make(map[Key]Link, len(links))
	for _, l := range links {
		wanted[l.Key] = l
	}
	ending := make(map[Key]<-chan struct{})
	s.peers.Lock()
	defer s.peers.Unlock()
	for key, p := range s.peers.byKey {
		if l, ok := wanted[key]; ok && p.canHold(l) {
			p.link.Store(&l)
			delete(wanted, key)
			continue
		}
		p.cancel()
		p.guests.end()
		ending[key] = p.done
		delete(s.peers.byKey, key)
	}
	return wanted, ending
}

func (s *Service) dialUntilStopped(p *peer, route DialRoute) {
	retry, err := s.newRetry()
	if err != nil {
		s.report(p, err)
		return
	}
	for {
		var up time.Time
		s.report(p, s.dial(p, route, func() { up = s.cfg.Clock.Now() }))
		if !up.IsZero() && s.cfg.Clock.Now().Sub(up) >= settleTime {
			retry.Reset()
		}
		if !retry.Wait(p.ctx) {
			return
		}
	}
}

// dial opens the link of p and holds it until it ends. It returns why it ended.
func (s *Service) dial(p *peer, route DialRoute, onUp func()) error {
	opening, cancel := context.WithTimeout(p.ctx, openTimeout)
	defer cancel()
	isLoggedIn := p.token != ""
	cfg, url, err := s.dialConfig(opening, route)
	if err != nil {
		return err
	}
	if err = s.introduce(opening, p, url, cfg.TLS); err != nil {
		return err
	}
	cfg.Header = nethttp.Header{"Authorization": {"Bearer " + p.token}}
	calls, err := conn.Dial(opening, cfg)
	if err != nil {
		if errors.Is(err, auth.ErrAuth) {
			p.token = ""
			if isLoggedIn && isRefusedToken(err) {
				// The session ended since the last connection, so log in again.
				return s.dial(p, route, onUp)
			}
		}
		return err
	}
	g, ctx := errgroup.WithContext(p.ctx)
	hold := func(c *conn.Conn, use func() error) {
		g.Go(func() error {
			defer context.AfterFunc(ctx, func() { s.close(c) })()
			return use()
		})
	}
	check := func(calls conn.Calls) error {
		// A Core that shuts down can still open a connection, but answers no call.
		_, err := s.reach(opening, p, "http://core", calls)
		return err
	}
	up := func() {
		onUp()
		s.reportUp(p)
	}
	if route.User != nil {
		cfg.URL += "?" + serveParam + "=true"
		served, err := conn.Dial(opening, cfg)
		if err != nil {
			return errors.Combine(err, calls.Close())
		}
		hold(
			served,
			func() error { return s.listener.Serve(served, only(*route.User)) },
		)
	}
	var called error
	hold(calls, func() error {
		called = p.caller.Use(calls, check, up)
		return called
	})
	err = g.Wait()
	// A goodbye comes over calls, but the other connection can end first.
	if errors.Is(called, conn.ErrShutDown) {
		return called
	}
	return openedError{err}
}

// dialConfig returns how to connect to the Core that route leads to, and the URL of its
// API.
func (s *Service) dialConfig(
	ctx context.Context,
	route DialRoute,
) (cfg conn.DialConfig, url string, err error) {
	cfg = conn.DialConfig{
		Address: xnet.HostPort(route.Address, defaultPort),
		URL:     connectPath,
		Errors:  s.errs,
	}
	t, ok := route.Transport.Variant.(svctls.TLSTransport)
	if !ok {
		return cfg, "http://" + cfg.Address, nil
	}
	cfg.TLS, err = svctls.ClientConfig(ctx, s.cfg.DB, s.cfg.Certificate, t.TLS)
	if err != nil {
		return conn.DialConfig{}, "", err
	}
	return cfg, "https://" + cfg.Address, nil
}

// introduce checks the release of the Core at url, and logs in to it when p has no
// token.
func (s *Service) introduce(
	ctx context.Context,
	p *peer,
	url string,
	tlsCfg *tls.Config,
) error {
	transport := &nethttp.Transport{TLSClientConfig: tlsCfg}
	defer transport.CloseIdleConnections()
	client, err := s.reach(ctx, p, url, transport)
	if err != nil || p.token != "" {
		return err
	}
	session, err := s.logIn(ctx, p, client)
	p.token = session.token
	return err
}

// reach returns a client of the Core that transport reaches, and limits the calls of p
// when that Core runs another minor release.
func (s *Service) reach(
	ctx context.Context,
	p *peer,
	url string,
	transport nethttp.RoundTripper,
) (*http.Client, error) {
	client, err := http.NewClient(http.ClientConfig{
		Transport: transport, Errors: s.errs, URL: url,
	})
	if err != nil {
		return nil, err
	}
	theirs, err := checkRelease(ctx, client, p.link.Load().Name, version.Get())
	if theirs.NodeVersion != "" {
		p.version = &theirs.NodeVersion
	}
	if theirs.ClusterKey != uuid.Nil() {
		p.cluster = &theirs.ClusterKey
	}
	if _, ok := errors.AsType[releaseError](err); ok {
		p.refusal.Store(&err)
		return client, nil
	}
	if err == nil {
		p.refusal.Store(nil)
	}
	return client, err
}

// logIn logs in to the Core that client calls with the key of the link of p. The
// session can only show which Core this is.
func (s *Service) logIn(
	ctx context.Context,
	p *peer,
	client *http.Client,
) (openedSession, error) {
	name, ok, err := s.cfg.Core.Name(ctx, s.cfg.DB)
	if err != nil {
		return openedSession{}, err
	}
	if !ok {
		return openedSession{}, errNameless
	}
	return s.openSession(
		ctx, client, p.link.Load().Secret, &auth.Scope{Name: name},
	)
}

// openSession logs in to the Core that client calls with the API key that the secret
// with key holds.
func (s *Service) openSession(
	ctx context.Context,
	client *http.Client,
	key secret.Key,
	scope *auth.Scope,
) (openedSession, error) {
	keys, err := s.cfg.Secret.Reveal(ctx, s.cfg.DB, key)
	if err != nil {
		return openedSession{}, err
	}
	return logIn(ctx, client, keys[key], scope)
}

// only makes a Core that calls this one over a link act as u and nobody else.
func only(u user.Key) func(context.Context) context.Context {
	return func(ctx context.Context) context.Context {
		return auth.WithSubject(ctx, user.ResourceID(u))
	}
}

// Accept takes the connection that another Core opens with r, and holds it until it
// ends or the context of r does. The other Core logged in as u.
//
// The other Core calls this one over the connection, unless the serve parameter is
// true. This Core then calls the other one, which it allows only for a link that names
// u. Accept returns a validation error when another connection of u that calls the same
// way does not end soon: with one key on two Cores, each would end the connection of
// the other. It returns freighter.ErrRequiresTLS for calls to this Core over a
// connection without TLS, unless ServiceConfig.PlaintextServed is true: this Core would
// close each of them.
// After Leave, Accept only says on each connection that this Core shuts down.
func (s *Service) Accept(
	w nethttp.ResponseWriter,
	r *nethttp.Request,
	u user.Key,
) error {
	isServed := r.URL.Query().Get(serveParam) == "true"
	if !isServed && !*s.cfg.PlaintextServed && !http.UsesTLS(r) {
		return freighter.ErrRequiresTLS
	}
	if s.listener.IsLeaving() {
		// The last connection of u can still be on its way out.
		return s.serve(w, r, u)
	}
	leave, ok := s.enter(r.Context(), visitor{user: u, isServed: isServed})
	if !ok {
		return errors.Wrap(
			validate.ErrValidation, "another Core is connected as this user",
		)
	}
	defer leave()
	if !isServed {
		return s.serve(w, r, u)
	}
	p, ok := s.answering(u)
	if !ok {
		return validate.PathedError(errors.Wrap(
			validate.ErrValidation, "no link of this Core answers the user",
		), serveParam)
	}
	c, err := conn.Accept(w, r, xtime.Uptime)
	if err != nil {
		return err
	}
	defer context.AfterFunc(r.Context(), func() { s.close(c) })()
	defer context.AfterFunc(p.ctx, func() { s.close(c) })()
	var session openedSession
	err = p.caller.Use(c, func(calls conn.Calls) error {
		ctx, cancel := context.WithTimeout(p.ctx, openTimeout)
		defer cancel()
		client, err := s.reach(ctx, p, "http://core", calls)
		if err != nil {
			return err
		}
		session, err = s.logIn(ctx, p, client)
		return err
	}, func() {
		// The login only shows which Core this is.
		s.logOut(p, session)
		s.reportUp(p)
	})
	s.report(p, openedError{err})
	return nil
}

// serve takes the connection that another Core opens with r, over which it calls this
// one as u only, and holds it until it ends or the context of r does.
func (s *Service) serve(
	w nethttp.ResponseWriter,
	r *nethttp.Request,
	u user.Key,
) error {
	c, err := conn.Accept(w, r, xtime.Uptime)
	if err != nil {
		return err
	}
	defer context.AfterFunc(r.Context(), func() { s.close(c) })()
	s.logEnd("another Core disconnected", s.listener.Serve(c, only(u)))
	return nil
}

// visitor names one connection that another Core can have to this one.
type visitor struct {
	user user.Key
	// isServed is true when this Core calls the other one over the connection.
	isServed bool
}

// enter waits for the last connection of v to end, because a Core can open the next one
// before this Core hears of the end. It returns false when v stays connected. The
// caller must call leave when the connection of v ends.
func (s *Service) enter(ctx context.Context, v visitor) (leave func(), ok bool) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer s.cfg.Clock.RunAt(s.cfg.Clock.Now().Add(leaveTimeout), cancel).Stop()
	ended := make(chan struct{})
	for {
		s.visitors.Lock()
		last, isConnected := s.visitors.connected[v]
		if !isConnected {
			s.visitors.connected[v] = ended
		}
		s.visitors.Unlock()
		if !isConnected {
			return func() {
				s.visitors.Lock()
				defer s.visitors.Unlock()
				delete(s.visitors.connected, v)
				close(ended)
			}, true
		}
		select {
		case <-ctx.Done():
			return nil, false
		case <-last:
		}
	}
}

// answering returns the peer of the link that u opens.
func (s *Service) answering(u user.Key) (*peer, bool) {
	s.peers.Lock()
	defer s.peers.Unlock()
	for _, p := range s.peers.byKey {
		if r, ok := p.link.Load().Route.Variant.(AnswerRoute); ok && r.User == u {
			return p, true
		}
	}
	return nil, false
}

// Listener returns the connections over which other Cores call this one. The caller
// must serve them, and close the Listener.
func (s *Service) Listener() net.Listener { return s.listener }

func (s *Service) peer(key Key) (*peer, bool) {
	s.peers.Lock()
	defer s.peers.Unlock()
	p, ok := s.peers.byKey[key]
	return p, ok
}

// updatePaths are the only routes that work between two minor releases. Each later
// release must keep them, and the shapes of their requests and answers.
var updatePaths = set.New(
	checkPath,
	loginPath,
	renewPath,
	logoutPath,
	apiRoot+"installation/retrieve",
	apiRoot+"installation/update",
	apiRoot+"installation/update/resume",
	apiRoot+"installation/update/cancel",
)

// refuse returns why this Core does not send a call to path, or nil.
func (p *peer) refuse(path string) error {
	if refusal := p.refusal.Load(); refusal != nil && !updatePaths.Contains(path) {
		return *refusal
	}
	return nil
}

// RoundTrip implements http.RoundTripper.
func (p *peer) RoundTrip(r *nethttp.Request) (*nethttp.Response, error) {
	// refusal is set before the calls of a connection are here, so read it after them.
	calls := p.caller.Calls()
	if err := p.refuse(r.URL.EscapedPath()); err != nil {
		if r.Body != nil {
			err = errors.Combine(err, r.Body.Close())
		}
		return nil, err
	}
	res, err := calls.RoundTrip(r)
	return res, p.explain(err)
}

// dial opens a connection to the server of the other Core, for a stream. It fails as
// RoundTrip does for a request that never left this Core.
func (p *peer) dial(
	ctx context.Context,
	network, address string,
) (net.Conn, error) {
	// As in RoundTrip, read refusal after the calls.
	calls := p.caller.Calls()
	if refusal := p.refusal.Load(); refusal != nil {
		return nil, *refusal
	}
	c, err := calls.Dial(ctx, network, address)
	return c, p.explain(err)
}

// explain returns the error of a call for its caller: it names the other Core.
func (p *peer) explain(err error) error {
	if err == nil {
		return nil
	}
	return nameError(err, p.link.Load().Name)
}

// reportUp tells that the link of p came up.
func (s *Service) reportUp(p *peer) {
	s.connected.Notify(p.ctx, p.link.Load().Key)
	s.report(p, nil)
}

// report sets the status of the link of p: connected, limited to an update, or why it
// is not connected. The time of a status says since when its state holds, so it stays
// when only the reason changes. A Core that said that it shuts down does not answer, so
// its link stays shut down.
func (s *Service) report(p *peer, cause error) {
	if p.ctx.Err() != nil {
		return
	}
	p.reporting.Lock()
	defer p.reporting.Unlock()
	here, _, err := s.cfg.Core.Name(p.ctx, s.cfg.DB)
	if err != nil && p.ctx.Err() == nil {
		s.cfg.L.Error("failed to read the name of this Core", zap.Error(err))
	}
	if refusal := p.refusal.Load(); refusal != nil {
		switch {
		case cause == nil:
			cause = limitedError{*refusal}
		case wasOpen(cause), isUnanswered(cause),
			errors.IsAny(cause, conn.ErrShutDown, auth.ErrAuth):
			p.refusal.Store(nil)
		default:
			variant, description := describe(cause, *p.link.Load(), here)
			if variant == status.VariantError {
				p.refusal.Store(nil)
			} else {
				// The releases differ, which can explain any other failure.
				_, reason := describe(*refusal, *p.link.Load(), here)
				cause = releaseError{unsentError: unsentError(
					reason + " " + description,
				)}
			}
		}
	}
	if p.reported.Details.State == StateShutDown && isUnanswered(cause) {
		cause = conn.ErrShutDown
	}
	st := newStatus(
		*p.link.Load(), here, telem.NewTimeStamp(s.cfg.Clock.Now()), cause,
	)
	st.Details.Version, st.Details.Cluster = p.version, p.cluster
	if st.Details.State == p.reported.Details.State {
		if !p.isUnstored &&
			st.Variant == p.reported.Variant && st.Message == p.reported.Message &&
			st.Description == p.reported.Description &&
			reflect.DeepEqual(st.Details, p.reported.Details) {
			return
		}
		// Only the text or the last contact is new.
		st.Time = p.reported.Time
	}
	if cause != nil {
		s.cfg.L.Info(
			lo.Ternary(
				st.Details.State == StateOtherRelease,
				"a link passes only an update",
				"a link is not connected",
			),
			zap.String("link", st.Name),
			zap.Error(cause),
		)
	}
	p.reported = st
	if err = s.store(p); err != nil {
		s.cfg.L.Error("failed to set the status of a link", zap.Error(err))
		s.notify()
	}
}

// store writes the status that p reported last. The caller holds p.reporting.
func (s *Service) store(p *peer) error {
	err := s.cfg.DB.WithTx(p.ctx, func(tx gorp.Tx) error {
		// A rename can commit before p holds the new name.
		var stored Link
		if err := s.NewRetrieve().
			Where(MatchKeys(p.reported.Details.Link)).
			Entry(&stored).
			Exec(p.ctx, tx); err != nil {
			return err
		}
		p.reported.Name = stored.Name
		return s.cfg.Status.NewWriter(tx).Set(p.ctx, &p.reported)
	})
	if p.ctx.Err() != nil {
		// Nobody needs the status of a peer that ended.
		err = nil
	}
	p.isUnstored = err != nil
	return err
}

// storeStatuses writes the status of each peer whose last write failed.
func (s *Service) storeStatuses() error {
	s.peers.Lock()
	peers := slices.Collect(maps.Values(s.peers.byKey))
	s.peers.Unlock()
	var err error
	for _, p := range peers {
		p.reporting.Lock()
		if p.isUnstored {
			err = errors.Combine(err, s.store(p))
		}
		p.reporting.Unlock()
	}
	return err
}

// stateAfter returns the state of a link that cause ended or limits, or that is up when
// cause is nil.
func stateAfter(cause error) State {
	_, isLimited := errors.AsType[limitedError](cause)
	switch {
	case cause == nil:
		return StateConnected
	case isLimited:
		return StateOtherRelease
	case errors.Is(cause, conn.ErrShutDown):
		return StateShutDown
	case errors.Is(cause, errConnecting):
		return StateConnecting
	default:
		return StateDisconnected
	}
}

// newStatus returns the status of l since at: up when cause is nil, or what is wrong.
// here is the name of this Core, or empty when it has none.
func newStatus(l Link, here string, at telem.TimeStamp, cause error) Status {
	st := Status{
		Owner:   new(l.ResourceID()),
		Name:    l.Name,
		Time:    at,
		Details: StatusDetails{Link: l.Key, State: stateAfter(cause)},
	}
	switch st.Details.State {
	case StateConnected:
		st.Variant, st.Message = status.VariantSuccess, "Connected"
	case StateConnecting:
		st.Variant, st.Message = status.VariantLoading, "Connecting"
	case StateOtherRelease:
		st.Message = "Needs an update"
		st.Variant, st.Description = describe(cause, l, here)
	case StateShutDown:
		st.Message = "Shut down"
		st.Variant, st.Description = describe(cause, l, here)
	case StateDisconnected:
		fallthrough
	default:
		st.Message = "Not connected"
		st.Variant, st.Description = describe(cause, l, here)
	}
	return st
}

// unopened returns why l is not connected before the first try to open it.
func unopened(l Link) error {
	if _, ok := l.Route.Variant.(DialRoute); ok {
		return errConnecting
	}
	return errWaiting
}

func (s *Service) close(c *conn.Conn) {
	s.logEnd("failed to close the connection of a link", c.Close())
}

func (s *Service) logEnd(msg string, err error) {
	if err = errors.Skip(err, net.ErrClosed); err != nil {
		s.cfg.L.Info(msg, zap.Error(err))
	}
}
