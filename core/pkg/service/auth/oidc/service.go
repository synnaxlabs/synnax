// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package oidc authenticates users through OpenID Connect providers. A user holds one
// [Link] per issuer, and the package implements [auth.Authenticator] for
// [auth.MethodOIDC].
package oidc

import (
	"context"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
	"uuid"

	gooidc "github.com/coreos/go-oidc/v3/oidc"
	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/role"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/lifetime"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	xtime "github.com/synnaxlabs/x/time"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
	"golang.org/x/oauth2"
)

// Provider is an OpenID Connect provider that the Core accepts logins from.
type Provider struct {
	// Name identifies the provider in proofs.
	Name string
	// Issuer is the provider's issuer URL. The Core reads the provider's endpoints from
	// its discovery document.
	Issuer string
	// ClientID is the Core's client ID at the provider.
	ClientID string
	// ClientSecret authenticates the Core at the provider's token endpoint. It is empty
	// for a public client.
	ClientSecret string
	// UserCreationEnabled lets the first login of an unlinked account create a user.
	// Every account that the provider accepts can then read the data of the Core. When
	// it is false, an account logs in only after a user links it or redeems an invite.
	UserCreationEnabled bool
	// PicturesDisabled stops the Core from copying the picture of an account when its
	// user logs in. The pictures already copied stay.
	PicturesDisabled bool
}

// ServiceConfig is the configuration for opening a [Service].
type ServiceConfig struct {
	// Instrumentation is for logging, tracing, metrics, etc.
	//
	// [OPTIONAL] - Defaults to noop instrumentation.
	alamos.Instrumentation
	// DB stores links.
	//
	// [REQUIRED]
	DB *gorp.DB
	// User creates the user of an account's first login.
	//
	// [REQUIRED]
	User *user.Service
	// NewUserRole is the role a user created at first login receives.
	//
	// [REQUIRED]
	NewUserRole role.Key
	// Providers are the providers the Core accepts logins from.
	//
	// [OPTIONAL] - Defaults to none.
	Providers []Provider
	// CopyPicture copies the picture of the account that a login proved to the user of
	// its link. The service calls it once the login committed, so it must return at
	// once, and it does not call it for a provider whose pictures are disabled.
	//
	// [OPTIONAL] - Nil copies no pictures.
	CopyPicture func(Link, Account)
	// DiscoveryTimeout bounds each read of a provider's discovery document.
	//
	// [OPTIONAL] - Defaults to 5 seconds.
	DiscoveryTimeout time.Duration
	// Clock tells the time, for the wait after a failed discovery.
	//
	// [OPTIONAL] - Defaults to the system clock.
	Clock xtime.Clock
}

var _ config.Config[ServiceConfig] = ServiceConfig{}

// Override implements config.Config.
func (c ServiceConfig) Override(other ServiceConfig) ServiceConfig {
	c.Instrumentation = override.Zero(c.Instrumentation, other.Instrumentation)
	c.DB = override.Nil(c.DB, other.DB)
	c.User = override.Nil(c.User, other.User)
	c.NewUserRole = override.UUID(c.NewUserRole, other.NewUserRole)
	c.Providers = override.Slice(c.Providers, other.Providers)
	c.CopyPicture = override.Nil(c.CopyPicture, other.CopyPicture)
	c.DiscoveryTimeout = override.Numeric(c.DiscoveryTimeout, other.DiscoveryTimeout)
	c.Clock = override.Nil(c.Clock, other.Clock)
	return c
}

// Validate implements config.Config.
func (c ServiceConfig) Validate() error {
	v := validate.New()
	v.NotNil("db", c.DB)
	v.NotNil("user", c.User)
	v.Ternary("new_user_role", c.NewUserRole == uuid.Nil(), "must be set")
	v.Positive("discovery_timeout", c.DiscoveryTimeout)
	v.NotNil("clock", c.Clock)
	names := make(set.Set[string], len(c.Providers))
	for _, p := range c.Providers {
		v.Ternary("providers", p.Name == "", "name must be set")
		v.Ternaryf("providers", names.Contains(p.Name), "duplicate name %q", p.Name)
		v.Ternaryf("providers", p.Issuer == "", "%q needs an issuer", p.Name)
		v.Ternaryf("providers", p.ClientID == "", "%q needs a client ID", p.Name)
		names.Add(p.Name)
	}
	return v.Error()
}

// Service stores links and checks proofs of provider accounts.
type Service struct {
	cfg       ServiceConfig
	table     *gorp.Table[LinkKey, *Link]
	indexes   indexes
	providers map[string]*provider
	issuers   set.Set[string]
	logouts   logouts
	// reads holds the providers whose discovery documents Run reads next.
	reads chan *provider
	mu    struct {
		sync.Mutex
		// stopped is true once Run returns, so a new read fails.
		stopped bool
	}
	// guard orders Run against Close.
	guard lifetime.Guard
	// transport carries the discovery reads, so Close can drop their connections.
	transport *http.Transport
}

var _ auth.Authenticator = (*Service)(nil)

// errStopped is the error of a discovery read that Run did not start.
var errStopped = errors.New("OIDC service stopped")

// requestTimeout bounds one request to a provider.
const requestTimeout = 10 * time.Second

// retryAfter is how long a provider whose discovery failed answers with that failure
// before the next read.
const retryAfter = 30 * time.Second

// provider holds the discovery state of one provider. The Run of the Service reads its
// discovery document, so a provider that is down when the Core starts does not stop
// the Core. Concurrent reads share one request, and a failed read is kept for
// retryAfter.
type provider struct {
	Provider
	clock xtime.Clock
	mu    struct {
		sync.Mutex
		discovered *gooidc.Provider
		err        error
		failed     time.Time
		// reading closes when the read in flight ends. It is nil when none is.
		reading chan struct{}
	}
}

// state returns the discovered provider, or the error of a read that failed less than
// retryAfter ago. Both are nil when the provider needs a new read.
func (p *provider) state() (*gooidc.Provider, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.mu.err == nil {
		return p.mu.discovered, nil
	}
	if p.clock.Now().Sub(p.mu.failed) >= retryAfter {
		return nil, nil
	}
	return nil, p.mu.err
}

// read asks Run to read the discovery document of p, or joins the read in flight. The
// returned channel closes when the read ends. After Run returns, the read fails.
func (s *Service) read(p *provider) <-chan struct{} {
	p.mu.Lock()
	reading := p.mu.reading
	if reading != nil {
		p.mu.Unlock()
		return reading
	}
	reading = make(chan struct{})
	p.mu.reading = reading
	p.mu.Unlock()
	s.mu.Lock()
	stopped := s.mu.stopped
	if !stopped {
		// Each provider has at most one read queued or in flight, so the send never
		// blocks.
		s.reads <- p
	}
	s.mu.Unlock()
	if stopped {
		p.end(nil, p.stopped())
	}
	return reading
}

// rereadLimit refuses a second read of the same URL within rereadInterval of one that
// succeeded. go-oidc keeps the client of the discovery to read the signing keys, and it
// reads them again for each token whose signature matches no key it has. Anyone can
// send such a token to [Service.LogOut].
type rereadLimit struct {
	http.RoundTripper
	mu  sync.Mutex
	url string
	at  time.Time
}

const rereadInterval = 10 * time.Second

// RoundTrip implements http.RoundTripper.
func (l *rereadLimit) RoundTrip(req *http.Request) (*http.Response, error) {
	url := req.URL.String()
	l.mu.Lock()
	limited := l.url == url && time.Since(l.at) < rereadInterval
	l.mu.Unlock()
	if limited {
		return nil, errors.Newf("%s was read less than %s ago", url, rereadInterval)
	}
	res, err := l.RoundTripper.RoundTrip(req)
	if err == nil && res.StatusCode == http.StatusOK {
		l.mu.Lock()
		l.url, l.at = url, time.Now()
		l.mu.Unlock()
	}
	return res, err
}

// runRead reads the discovery document of p and ends its read.
func (s *Service) runRead(ctx context.Context, p *provider) {
	ctx, cancel := context.WithTimeoutCause(
		ctx,
		s.cfg.DiscoveryTimeout,
		errors.Newf("discovery of provider %q timed out", p.Name),
	)
	defer cancel()
	ctx = gooidc.ClientContext(
		ctx,
		&http.Client{
			Timeout:   s.cfg.DiscoveryTimeout,
			Transport: &rereadLimit{RoundTripper: s.transport},
		},
	)
	d, err := gooidc.NewProvider(ctx, p.Issuer)
	if err != nil {
		err = errors.Wrapf(err, "discover provider %q", p.Name)
		s.cfg.L.Warn("OIDC provider unavailable", zap.Error(err))
	}
	p.end(d, err)
}

// stopped returns the error of a read of p that Run did not start.
func (p *provider) stopped() error {
	return errors.Wrapf(errStopped, "discover provider %q", p.Name)
}

// end ends the read in flight of p with its result.
func (p *provider) end(d *gooidc.Provider, err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	close(p.mu.reading)
	p.mu.reading = nil
	if err != nil {
		p.mu.err, p.mu.failed = err, p.clock.Now()
		return
	}
	p.mu.discovered, p.mu.err = d, nil
}

// discover returns the discovered provider, waiting for a read when it has none. It
// returns the error of a read that failed less than retryAfter ago without a new read.
func (s *Service) discover(
	ctx context.Context,
	p *provider,
) (*gooidc.Provider, error) {
	d, err := p.state()
	if err != nil {
		return nil, err
	}
	if d != nil {
		return d, nil
	}
	select {
	case <-ctx.Done():
		return nil, errors.Wrapf(ctx.Err(), "discover provider %q", p.Name)
	case <-s.read(p):
		p.mu.Lock()
		defer p.mu.Unlock()
		if p.mu.err != nil {
			return nil, p.mu.err
		}
		return p.mu.discovered, nil
	}
}

// OpenService opens a [Service] with the given configurations.
func OpenService(ctx context.Context, cfgs ...ServiceConfig) (*Service, error) {
	cfg, err := config.New(
		ServiceConfig{DiscoveryTimeout: 5 * time.Second, Clock: xtime.Real},
		cfgs...,
	)
	if err != nil {
		return nil, err
	}
	s := &Service{
		cfg:       cfg,
		indexes:   newIndexes(),
		providers: make(map[string]*provider, len(cfg.Providers)),
		issuers:   make(set.Set[string], len(cfg.Providers)),
		transport: &http.Transport{Proxy: http.ProxyFromEnvironment},
		logouts:   logouts{used: make(map[string]time.Time)},
	}
	if s.table, err = gorp.OpenTable(ctx, gorp.TableConfig[LinkKey, *Link]{
		DB:              cfg.DB,
		Indexes:         s.indexes.all(),
		References:      s.indexes.references(),
		Instrumentation: cfg.Instrumentation,
	}); err != nil {
		return nil, err
	}
	s.reads = make(chan *provider, len(cfg.Providers))
	for _, p := range cfg.Providers {
		s.issuers.Add(p.Issuer)
		pr := &provider{Provider: p, clock: cfg.Clock}
		s.providers[p.Name] = pr
		s.read(pr)
	}
	return s, nil
}

// Run reads the discovery documents of the providers until ctx ends, then waits for
// the reads in flight. A read that Run did not start then fails. A second Run, or a
// Run after Close, returns an error.
func (s *Service) Run(ctx context.Context) error {
	if err := s.guard.Begin(); err != nil {
		return err
	}
	defer s.guard.End()
	var wg sync.WaitGroup
	defer wg.Wait()
	for {
		select {
		case <-ctx.Done():
			s.failQueued()
			return nil
		case p := <-s.reads:
			wg.Go(func() { s.runRead(ctx, p) })
		}
	}
}

// failQueued fails each queued read, and each later one.
func (s *Service) failQueued() {
	s.mu.Lock()
	s.mu.stopped = true
	var queued []*provider
	for len(s.reads) > 0 {
		queued = append(queued, <-s.reads)
	}
	s.mu.Unlock()
	for _, p := range queued {
		p.end(nil, p.stopped())
	}
}

// Close closes the service. Call it after Run returns: while Run runs, Close returns
// an error and closes nothing.
func (s *Service) Close() error {
	if first, err := s.guard.Close(); !first || err != nil {
		return err
	}
	s.transport.CloseIdleConnections()
	return s.table.Close()
}

// NewRetrieve opens a query for stored links.
func (s *Service) NewRetrieve() Retrieve {
	return Retrieve{gorp: s.table.NewRetrieve(), indexes: s.indexes}
}

// NewWriter opens a [Writer] that runs in tx.
func (s *Service) NewWriter(tx gorp.Tx) Writer {
	return Writer{svc: s, tx: tx}
}

// Login is where a client sends a person to log in through a provider.
type Login struct {
	// Provider is the name of the provider.
	Provider string
	// Issuer is the provider's issuer URL, which the links of its accounts hold.
	Issuer string
	// AuthorizationEndpoint is the provider's login address.
	AuthorizationEndpoint string
	// ClientID is the Core's client ID at the provider.
	ClientID string
}

// Logins returns the login address of each provider whose discovery document the
// Core has read, sorted by name. It never waits on a provider: it leaves out each
// provider whose document is not read yet or failed to read, and starts a new read for
// it unless one failed less than a retry interval ago.
func (s *Service) Logins() []Login {
	logins := make([]Login, 0, len(s.providers))
	for _, name := range slices.Sorted(maps.Keys(s.providers)) {
		p := s.providers[name]
		d, err := p.state()
		if d == nil {
			if err == nil {
				s.read(p)
			}
			continue
		}
		logins = append(logins, Login{
			Provider:              name,
			Issuer:                p.Issuer,
			AuthorizationEndpoint: d.Endpoint().AuthURL,
			ClientID:              p.ClientID,
		})
	}
	return logins
}

// Account is a provider account that proved itself at the provider.
type Account struct {
	// Provider is the name of the provider.
	Provider string
	// Issuer is the issuer URL of the provider.
	Issuer string
	// ID is the provider's permanent ID for the account, its `sub` claim.
	ID string
	// Name is the person's display name, its `name` claim. It can be empty.
	Name string
	// Label names the account for people: its `email` claim, else its `name` claim,
	// else its `preferred_username` claim. It can be empty.
	Label string
	// picture is the URL of the account's picture, its `picture` claim. It is empty
	// when the ID token has none.
	picture string
	login   login
}

// Verify exchanges the authorization code in creds with its provider and returns the
// account that the provider's ID token names. It returns a validation error for an
// unknown provider and [auth.ErrProviderRefused] when the provider rejects the code or
// issues an ID token that fails verification, and logs the cause. The account holds the
// access token in memory, for [Account.DownloadPicture]. Every other provider token is
// discarded.
func (s *Service) Verify(
	ctx context.Context,
	creds auth.OIDCCredentials,
) (Account, error) {
	if err := creds.Validate(); err != nil {
		return Account{}, err
	}
	p, ok := s.providers[creds.Provider]
	if !ok {
		return Account{}, errors.Wrapf(
			validate.ErrValidation,
			"unknown provider %q",
			creds.Provider,
		)
	}
	discovered, err := s.discover(ctx, p)
	if err != nil {
		return Account{}, err
	}
	tok, err := s.exchange(ctx, p, discovered, creds)
	if err != nil {
		return Account{}, err
	}
	raw, ok := tok.Extra("id_token").(string)
	if !ok {
		return Account{}, s.refuse(p, errors.New("the token response has no ID token"))
	}
	idToken, err := discovered.Verifier(&gooidc.Config{ClientID: p.ClientID}).
		Verify(ctx, raw)
	if err != nil {
		return Account{}, s.refuse(p, err)
	}
	// go-oidc leaves this check to its caller. Validate refused an empty nonce, so an
	// ID token without one never matches.
	if idToken.Nonce != creds.Nonce {
		return Account{}, s.refuse(p, errors.New(
			"the nonce of the ID token is not the nonce of the login request",
		))
	}
	var claims struct {
		Name              string `json:"name"`
		Email             string `json:"email"`
		PreferredUsername string `json:"preferred_username"`
		Picture           string `json:"picture"`
	}
	if err = idToken.Claims(&claims); err != nil {
		return Account{}, s.refuse(p, err)
	}
	return Account{
		Provider: p.Name,
		Issuer:   p.Issuer,
		ID:       idToken.Subject,
		Name:     claims.Name,
		Label: lo.CoalesceOrEmpty(
			claims.Email,
			claims.Name,
			claims.PreferredUsername,
		),
		picture: claims.Picture,
		login:   login{provider: discovered, token: tok.AccessToken},
	}, nil
}

// refuse logs why a login through p failed, and returns [auth.ErrProviderRefused]. The
// cause must hold no code or token.
func (s *Service) refuse(p *provider, cause error) error {
	s.cfg.L.Warn(
		"OIDC provider refused a login",
		zap.String("provider", p.Name),
		zap.Error(cause),
	)
	return auth.ErrProviderRefused
}

// exchange trades the authorization code in creds for the provider's tokens. It returns
// [auth.ErrProviderRefused] when the provider rejects the code.
func (s *Service) exchange(
	ctx context.Context,
	p *provider,
	discovered *gooidc.Provider,
	creds auth.OIDCCredentials,
) (*oauth2.Token, error) {
	oauth := oauth2.Config{
		ClientID:     p.ClientID,
		ClientSecret: p.ClientSecret,
		Endpoint:     discovered.Endpoint(),
		RedirectURL:  creds.RedirectURI,
	}
	ctx = context.WithValue(
		ctx,
		oauth2.HTTPClient,
		&http.Client{Timeout: requestTimeout},
	)
	tok, err := oauth.Exchange(ctx, creds.Code, oauth2.VerifierOption(creds.Verifier))
	var rejected *oauth2.RetrieveError
	if errors.As(err, &rejected) {
		// the body and the error description can repeat the code
		return nil, s.refuse(p, errors.Newf(
			"the token endpoint answered %d with error %q",
			rejected.Response.StatusCode,
			rejected.ErrorCode,
		))
	}
	if err != nil {
		return nil, err
	}
	return tok, nil
}

// Authenticate implements [auth.Authenticator]. The first login of an unlinked account
// creates a user with the new user role and links the account to it when the provider
// enables user creation. Otherwise it returns [auth.ErrAccountUnlinked]. A link is
// found by the issuer and the account, so renaming a provider in the config keeps its
// links.
func (s *Service) Authenticate(
	ctx context.Context,
	proof auth.Proof,
) (auth.Identity, error) {
	creds, ok := proof.Variant.(auth.OIDCProof)
	if !ok {
		return auth.Identity{}, errors.Wrapf(
			validate.ErrValidation,
			"OIDC authenticator cannot check a %T proof",
			proof.Variant,
		)
	}
	account, err := s.Verify(ctx, creds.OIDCCredentials)
	if err != nil {
		return auth.Identity{}, err
	}
	var link Link
	err = s.cfg.DB.WithTx(ctx, func(tx gorp.Tx) error {
		err := s.NewRetrieve().
			Where(MatchIssuers(account.Issuer)).
			Where(MatchAccounts(account.ID)).
			Entry(&link).
			Exec(ctx, tx)
		if !errors.Is(err, query.ErrNotFound) {
			return err
		}
		if !s.providers[account.Provider].UserCreationEnabled {
			s.cfg.L.Info(
				"OIDC account has no linked user",
				zap.String("provider", account.Provider),
			)
			return auth.ErrAccountUnlinked
		}
		link, err = s.createUser(ctx, tx, account)
		return err
	})
	if err != nil {
		return auth.Identity{}, err
	}
	s.CopyPicture(link, account)
	return auth.Identity{
		Subject:    user.ResourceID(link.User),
		Credential: link.Key,
	}, nil
}

// Version implements [auth.Authenticator]. A link keeps one version for life. A link
// whose issuer no provider in the config has is not found, so its sessions end.
func (s *Service) Version(
	ctx context.Context,
	snap gorp.Snapshot,
	credential uuid.UUID,
) (telem.TimeStamp, error) {
	var links []Link
	// Each request of a session from another method misses here. The error that Gorp
	// builds for a missing key costs more than the read.
	if err := gorp.BindValues(s.table.NewRetrieve(), &links).
		Where(gorp.MatchKeys[LinkKey, *Link](credential)).
		SkipMissingKeys().
		Exec(ctx, snap); err != nil {
		return 0, err
	}
	if len(links) == 0 {
		return 0, query.ErrNotFound
	}
	link := links[0]
	if !s.issuers.Contains(link.Issuer) {
		return 0, errors.Wrapf(
			query.ErrNotFound,
			"no provider with issuer %q is in the config",
			link.Issuer,
		)
	}
	return 0, nil
}

func (s *Service) createUser(
	ctx context.Context,
	tx gorp.Tx,
	account Account,
) (Link, error) {
	// a provider need not send a name claim
	name := lo.CoalesceOrEmpty(strings.TrimSpace(account.Name), "Unnamed user")
	u, err := s.cfg.User.NewWriter(tx).Create(
		ctx,
		user.User{Name: name, Role: s.cfg.NewUserRole},
	)
	if err != nil {
		return Link{}, err
	}
	return s.NewWriter(tx).Create(ctx, u.Key, account)
}
