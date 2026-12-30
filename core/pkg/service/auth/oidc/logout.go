// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package oidc

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	gooidc "github.com/coreos/go-oidc/v3/oidc"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
)

const (
	// logoutWindow is how far the issue time of a logout token may be from now, which
	// also bounds how long the Core remembers the token. A provider sends it at once.
	logoutWindow = 10 * time.Minute
	// maxLogouts is the most logout tokens that the Core checks at once.
	maxLogouts = 4
)

// logouts holds the logout tokens that ended sessions, so a repeated one ends none.
type logouts struct {
	slots chan struct{}
	mu    sync.Mutex
	// used maps each token to the time after which its age alone refuses it.
	used map[string]time.Time
}

func newLogouts() *logouts {
	return &logouts{
		slots: make(chan struct{}, maxLogouts),
		used:  make(map[string]time.Time),
	}
}

// use reports whether id is new, and remembers it until expiry.
func (l *logouts) use(id string, expiry time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	maps.DeleteFunc(l.used, func(_ string, t time.Time) bool { return t.Before(now) })
	if _, ok := l.used[id]; ok {
		return false
	}
	l.used[id] = expiry
	return true
}

func (l *logouts) forget(id string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.used, id)
}

// LogOut checks a logout token that a provider sent as OpenID Connect Back-Channel
// Logout 1.0 describes, and calls end with the link of its account in a transaction. An
// account with no link succeeds without the call. A token that fails a check, has no
// `sub` claim, or was used before returns a validation error. When end or the
// transaction fails, the provider can send the token again. LogOut logs why it refused
// a token, and never logs the token.
func (s *Service) LogOut(
	ctx context.Context,
	token string,
	end func(gorp.Tx, LinkKey) error,
) error {
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	// Anyone can send a token, so one that names no provider costs no signature check
	// and no request to a provider.
	p, err := s.logoutProvider(token)
	if err != nil {
		return s.refuseLogout("", err)
	}
	select {
	case s.logouts.slots <- struct{}{}:
		defer func() { <-s.logouts.slots }()
	case <-ctx.Done():
		return ctx.Err()
	}
	discovered, err := s.discover(ctx, p)
	if err != nil {
		return err
	}
	t, err := discovered.Verifier(&gooidc.Config{ClientID: p.ClientID}).
		VerifyLogout(ctx, token)
	if err == nil {
		err = checkLogout(t)
	}
	if err != nil {
		return s.refuseLogout(p.Name, err)
	}
	id := p.Issuer + "\n" + t.TokenID
	if !s.logouts.use(id, t.IssuedAt.Add(logoutWindow)) {
		return s.refuseLogout(p.Name, errors.New("the token was used before"))
	}
	if err = s.cfg.DB.WithTx(ctx, func(tx gorp.Tx) error {
		var link Link
		if err := s.NewRetrieve().
			Where(MatchIssuers(p.Issuer)).
			Where(MatchAccounts(t.Subject)).
			Entry(&link).
			Exec(ctx, tx); err != nil {
			return errors.Skip(err, query.ErrNotFound)
		}
		return end(tx, link.Key)
	}); err != nil {
		s.logouts.forget(id)
		return err
	}
	s.cfg.L.Info(
		"OIDC provider ended the sessions of an account",
		zap.String("provider", p.Name),
	)
	return nil
}

func (s *Service) refuseLogout(provider string, cause error) error {
	s.cfg.L.Warn(
		"Refused an OIDC logout token",
		zap.String("provider", provider),
		zap.Error(cause),
	)
	return errors.Wrap(validate.ErrValidation, "the logout token is not valid")
}

// logoutProvider returns the provider that token names. It does not check the token.
func (s *Service) logoutProvider(token string) (*provider, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return nil, errors.New("the token is not a signed JWT")
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, errors.New("the token is not a signed JWT")
	}
	var claims struct {
		Issuer   string          `json:"iss"`
		Audience json.RawMessage `json:"aud"`
	}
	if err = json.Unmarshal(payload, &claims); err != nil {
		return nil, errors.New("the claims of the token are not valid")
	}
	// the claim is one client ID or a list of them
	var audience []string
	if json.Unmarshal(claims.Audience, &audience) != nil {
		audience = make([]string, 1)
		if err = json.Unmarshal(claims.Audience, &audience[0]); err != nil {
			return nil, errors.New("the token has no audience")
		}
	}
	for _, p := range s.providers {
		if p.Issuer == claims.Issuer && slices.Contains(audience, p.ClientID) {
			return p, nil
		}
	}
	return nil, errors.New("no provider has the issuer and the client ID of the token")
}

// checkLogout makes the checks of the standard that go-oidc leaves out.
func checkLogout(t *gooidc.LogoutToken) error {
	if t.Subject == "" {
		return errors.New("the token has no sub claim")
	}
	if time.Since(t.IssuedAt).Abs() > logoutWindow {
		return errors.New("the iat claim is missing or too far from now")
	}
	var claims struct {
		Events map[string]json.RawMessage `json:"events"`
	}
	if err := t.Claims(&claims); err != nil {
		return err
	}
	event := claims.Events["http://schemas.openid.net/event/backchannel-logout"]
	if !bytes.HasPrefix(event, []byte("{")) {
		return errors.New("the logout event is not an object")
	}
	return nil
}
