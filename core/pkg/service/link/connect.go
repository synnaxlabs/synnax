// Copyright 2026 Synnax Labs, Inc.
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
	"net"
	nethttp "net/http"
	"reflect"
	"sync"
	"time"

	"github.com/synnaxlabs/freighter/http"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/synnax/pkg/service/link/conn"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	svctls "github.com/synnaxlabs/synnax/pkg/service/tls"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/synnax/pkg/version"
	"github.com/synnaxlabs/x/breaker"
	"github.com/synnaxlabs/x/errors"
	xnet "github.com/synnaxlabs/x/net"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
	"golang.org/x/sync/errgroup"
)

const (
	// defaultPort is the port of a Core whose address names none.
	defaultPort = 9090
	// maxRetryInterval is the longest wait before a Core dials again.
	maxRetryInterval = 30 * time.Second
	// openTimeout bounds each attempt to open a link.
	openTimeout = 10 * time.Second
	// serveParam is the query parameter of a connection over which the Core that dials
	// serves its API.
	serveParam = "serve"
	// messageDown is the message of the status of a link that is not connected.
	messageDown = "Not connected"
)

// peer keeps one stored link connected while Run holds it.
type peer struct {
	link   Link
	caller *conn.Caller
	// ctx ends when the link changes, when it is deleted, or when Run ends.
	ctx    context.Context
	cancel context.CancelFunc
	// open holds the one connection of the caller.
	open sync.Mutex
	// done closes when the peer dials no more.
	done chan struct{}
}

// Run keeps each stored link connected until ctx ends. Call it once.
func (s *Service) Run(ctx context.Context) error {
	changed := make(chan struct{}, 1)
	changed <- struct{}{}
	defer s.table.Observe().OnChange(func(
		context.Context,
		gorp.TxReader[Key, *Link],
	) {
		select {
		case changed <- struct{}{}:
		default:
		}
	})()
	defer s.keep(ctx, nil)
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-changed:
		}
		var links []Link
		if err := s.NewRetrieve().Entries(&links).Exec(ctx, s.cfg.DB); err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return errors.Wrap(err, "read the links")
		}
		s.keep(ctx, links)
	}
}

// keep starts a peer for each link that is new or changed, and stops every other one
// that is not in links.
func (s *Service) keep(ctx context.Context, links []Link) {
	wanted := make(map[Key]Link, len(links))
	for _, l := range links {
		wanted[l.Key] = l
	}
	s.peers.Lock()
	defer s.peers.Unlock()
	for key, p := range s.peers.byKey {
		if l, ok := wanted[key]; ok && reflect.DeepEqual(l, p.link) {
			delete(wanted, key)
			continue
		}
		p.cancel()
		<-p.done
		delete(s.peers.byKey, key)
	}
	for key, l := range wanted {
		p := &peer{
			link: l, caller: conn.NewCaller(s.cfg.Instrumentation),
			done: make(chan struct{}),
		}
		p.ctx, p.cancel = context.WithCancel(ctx)
		s.peers.byKey[key] = p
		route, isDialing := l.Route.Variant.(DialRoute)
		if !isDialing {
			s.report(p, errWaiting)
			close(p.done)
			continue
		}
		go func() {
			defer close(p.done)
			s.dialUntilStopped(p, route)
		}()
	}
}

func (s *Service) dialUntilStopped(p *peer, route DialRoute) {
	retry, err := breaker.NewBreaker(breaker.Config{
		BaseInterval: time.Second,
		Scale:        2,
		MaxInterval:  maxRetryInterval,
		MaxRetries:   breaker.InfiniteRetries,
	})
	if err != nil {
		s.report(p, err)
		return
	}
	for {
		s.report(p, s.dial(p, route, retry.Reset))
		if !retry.Wait(p.ctx) {
			return
		}
	}
}

// dial opens the link of p and holds it until it ends. It returns why it ended.
func (s *Service) dial(p *peer, route DialRoute, onUp func()) error {
	opening, cancel := context.WithTimeout(p.ctx, openTimeout)
	defer cancel()
	cfg := conn.DialConfig{
		Address: xnet.HostPort(route.Address, defaultPort),
		URL:     connectPath,
		Errors:  s.errs,
	}
	scheme := "http://"
	if t, ok := route.Transport.Variant.(svctls.TLSTransport); ok {
		var err error
		if cfg.TLS, err = svctls.ClientConfig(
			opening, s.cfg.DB, s.cfg.Certificate, t.TLS,
		); err != nil {
			return err
		}
		scheme = "https://"
	}
	token, err := s.introduce(opening, p, scheme+cfg.Address, cfg.TLS)
	if err != nil {
		return err
	}
	cfg.Header = nethttp.Header{"Authorization": {"Bearer " + token}}
	calls, err := conn.Dial(opening, cfg)
	if err != nil {
		return err
	}
	g, ctx := errgroup.WithContext(p.ctx)
	hold := func(c *conn.Conn, use func() error) {
		g.Go(func() error {
			defer context.AfterFunc(ctx, func() { s.close(c) })()
			return use()
		})
	}
	up := func() error {
		onUp()
		s.report(p, nil)
		return nil
	}
	if route.Serve {
		cfg.URL += "?" + serveParam + "=true"
		served, err := conn.Dial(opening, cfg)
		if err != nil {
			return errors.Combine(err, calls.Close())
		}
		hold(served, func() error { return s.listener.Serve(served) })
	}
	hold(calls, func() error { return p.caller.Use(calls, up) })
	return g.Wait()
}

// introduce checks the release of the Core at url and logs in to it, and returns the
// token.
func (s *Service) introduce(
	ctx context.Context,
	p *peer,
	url string,
	tlsCfg *tls.Config,
) (string, error) {
	transport := &nethttp.Transport{TLSClientConfig: tlsCfg}
	defer transport.CloseIdleConnections()
	return s.logIn(ctx, p, url, transport)
}

// logIn logs in to the Core that transport reaches with the key of the link of p. The
// session can only show which Core this is.
func (s *Service) logIn(
	ctx context.Context,
	p *peer,
	url string,
	transport nethttp.RoundTripper,
) (string, error) {
	client, err := http.NewClient(http.ClientConfig{
		Transport: transport, Errors: s.errs, URL: url,
	})
	if err != nil {
		return "", err
	}
	if err := checkRelease(ctx, client, p.link.Name, version.Get()); err != nil {
		return "", err
	}
	name, ok, err := s.cfg.Core.Name(ctx, s.cfg.DB)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", errNameless
	}
	keys, err := s.cfg.Secret.Reveal(ctx, s.cfg.DB, p.link.Secret)
	if err != nil {
		return "", err
	}
	return logIn(ctx, client, keys[p.link.Secret], auth.Scope{Name: name})
}

// Accept takes the connection that another Core opens with r, and holds it until it
// ends or the context of r does. The other Core logged in as u.
//
// The other Core calls this one over the connection, unless the serve parameter is
// true. This Core then calls the other one, which it allows only for a link that names
// u.
func (s *Service) Accept(
	w nethttp.ResponseWriter,
	r *nethttp.Request,
	u user.Key,
) error {
	if r.URL.Query().Get(serveParam) != "true" {
		c, err := conn.Accept(w, r)
		if err != nil {
			return err
		}
		defer context.AfterFunc(r.Context(), func() { s.close(c) })()
		s.logEnd("another Core disconnected", s.listener.Serve(c))
		return nil
	}
	p, ok := s.answering(u)
	if !ok {
		return validate.PathedError(errors.Wrap(
			validate.ErrValidation, "no link of this Core answers the user",
		), serveParam)
	}
	if !p.open.TryLock() {
		return validate.PathedError(errors.Wrap(
			validate.ErrValidation, "the link is already connected",
		), serveParam)
	}
	defer p.open.Unlock()
	c, err := conn.Accept(w, r)
	if err != nil {
		return err
	}
	defer context.AfterFunc(r.Context(), func() { s.close(c) })()
	defer context.AfterFunc(p.ctx, func() { s.close(c) })()
	err = p.caller.Use(c, func() error {
		ctx, cancel := context.WithTimeout(p.ctx, openTimeout)
		defer cancel()
		if _, err := s.logIn(ctx, p, "http://core", p.caller); err != nil {
			return err
		}
		s.report(p, nil)
		return nil
	})
	s.report(p, err)
	return nil
}

// answering returns the peer of the link that u opens.
func (s *Service) answering(u user.Key) (*peer, bool) {
	s.peers.Lock()
	defer s.peers.Unlock()
	for _, p := range s.peers.byKey {
		if r, ok := p.link.Route.Variant.(AnswerRoute); ok && r.User == u {
			return p, true
		}
	}
	return nil, false
}

// Listener returns the connections over which other Cores call this one. The caller
// must serve them, and close the Listener.
func (s *Service) Listener() net.Listener { return s.listener }

// Transport returns what sends requests to the other Core of the link with key. A
// request fails with ErrDown when it never left this Core, and with an error that wraps
// freighter.ErrInterrupted when the other Core may have acted on it.
func (s *Service) Transport(key Key) nethttp.RoundTripper {
	return transport{svc: s, key: key}
}

type transport struct {
	svc *Service
	key Key
}

// RoundTrip implements http.RoundTripper.
func (t transport) RoundTrip(r *nethttp.Request) (*nethttp.Response, error) {
	t.svc.peers.Lock()
	p, ok := t.svc.peers.byKey[t.key]
	t.svc.peers.Unlock()
	if !ok {
		if r.Body != nil {
			return nil, errors.Combine(ErrDown, r.Body.Close())
		}
		return nil, ErrDown
	}
	res, err := p.caller.RoundTrip(r)
	if err != nil {
		return nil, nameError(err, p.link.Name)
	}
	return res, nil
}

// report sets the status of the link of p: connected, or why it is not.
func (s *Service) report(p *peer, cause error) {
	if p.ctx.Err() != nil {
		return
	}
	st := Status{
		Owner:   new(p.link.ResourceID()),
		Name:    p.link.Name,
		Time:    telem.Now(),
		Variant: status.VariantSuccess,
		Message: "Connected",
		Details: StatusDetails{Link: p.link.Key, Connected: true},
	}
	if cause != nil {
		st.Variant, st.Message = status.VariantWarning, messageDown
		st.Description = cause.Error()
		st.Details.Connected = false
	}
	if err := s.cfg.DB.WithTx(p.ctx, func(tx gorp.Tx) error {
		return s.cfg.Status.NewWriter(tx).Set(p.ctx, &st)
	}); err != nil && p.ctx.Err() == nil {
		s.cfg.L.Error("failed to set the status of a link", zap.Error(err))
	}
}

func (s *Service) close(c *conn.Conn) {
	s.logEnd("failed to close the connection of a link", c.Close())
}

func (s *Service) logEnd(msg string, err error) {
	if err = errors.Skip(err, net.ErrClosed); err != nil {
		s.cfg.L.Info(msg, zap.Error(err))
	}
}
