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
	"cmp"
	"context"
	"reflect"
	"slices"
	"sync"
	"time"

	"github.com/samber/lo"
	"github.com/synnaxlabs/freighter/http"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	xtime "github.com/synnaxlabs/x/time"
	"go.uber.org/zap"
)

const (
	// guestIdleTime is how long a session on another Core lives without a call.
	guestIdleTime = time.Hour
	// maxGuestName is the most characters that a Core takes in the name of a scope.
	maxGuestName = 256
)

// guest is a session on the other Core of a link for one session here.
type guest struct {
	session openedSession
	scope   auth.Scope
	// opened closes when the login ends, with err when it failed.
	opened chan struct{}
	err    error
	// uses counts the calls and streams that hold the session.
	uses int
	// dropped is true once no new call can use the session. The last use ends it.
	dropped bool
	idle    xtime.Timer
}

// guests holds the sessions of the people here on the other Core of one link.
type guests struct {
	sync.Mutex
	bySession map[auth.SessionKey]*guest
	// ended is true once the link has ended. The other Core then ends each session
	// after its own idle timeout.
	ended bool
}

// enterAsGuest returns a session on the other Core of p that can do what session can do
// here to each record of a type. The caller must leave it with leaveAsGuest.
//
// An open stream keeps the session that it began with, as on one Core. A call that
// comes after a change of the role gets a new one.
func (s *Service) enterAsGuest(
	ctx context.Context,
	p *peer,
	session auth.Session,
	isStream bool,
) (*guest, error) {
	scope, err := s.guestScope(ctx, session)
	if err != nil {
		return nil, err
	}
	if p.refusal.Load() != nil {
		// An update needs no other right.
		scope.Permissions = lo.FilterMap(
			scope.Permissions,
			func(granted auth.Permission, _ int) (auth.Permission, bool) {
				return auth.Permission{
					Types:   granted.Types,
					Actions: []access.Action{access.ActionUpdate},
				}, granted.Types[0] == resource.TypeBuiltin &&
					slices.Contains(granted.Actions, access.ActionUpdate)
			},
		)
	}
	for {
		g, isNew, replaced := p.guests.join(session.Key, scope)
		if replaced != nil {
			s.logOut(p, replaced.session)
		}
		if isNew {
			// Other calls can wait for the session, so the end of this call does not
			// end the login.
			g.session, g.err = s.openSessionOn(p.ctx, p, &scope)
			if g.err != nil {
				p.guests.drop(session.Key, g)
			}
			close(g.opened)
		}
		select {
		case <-g.opened:
			err = g.err
		case <-ctx.Done():
			err = ctx.Err()
		}
		if err == nil && isStream && !isNew {
			// A stream carries the refusal of its token as bytes that this Core does
			// not read.
			err = s.checkGuest(ctx, p, g)
			if isRefusedToken(err) {
				p.guests.drop(session.Key, g)
				s.leaveAsGuest(ctx, p, session.Key, g)
				continue
			}
		}
		if err != nil {
			s.leaveAsGuest(ctx, p, session.Key, g)
			return nil, err
		}
		return g, nil
	}
}

// leaveAsGuest ends one use of g. ctx is the context of the call, which says whether
// the session here ended.
func (s *Service) leaveAsGuest(
	ctx context.Context,
	p *peer,
	key auth.SessionKey,
	g *guest,
) {
	if errors.Is(context.Cause(ctx), auth.ErrSessionEnded) {
		p.guests.drop(key, g)
	}
	if p.guests.leave(g, func() xtime.Timer {
		return s.cfg.Clock.RunAt(s.cfg.Clock.Now().Add(guestIdleTime), func() {
			if p.guests.dropIdle(key, g) {
				s.logOut(p, g.session)
			}
		})
	}) {
		s.logOut(p, g.session)
	}
}

// join adds a use to the session of key with scope. isNew is true when the caller must
// open it. replaced is the session with another scope that the caller must end.
func (gs *guests) join(
	key auth.SessionKey,
	scope auth.Scope,
) (g *guest, isNew bool, replaced *guest) {
	gs.Lock()
	defer gs.Unlock()
	if g = gs.bySession[key]; g != nil {
		if g.idle != nil {
			g.idle.Stop()
			g.idle = nil
		}
		if reflect.DeepEqual(g.scope, scope) {
			g.uses++
			return g, false, nil
		}
		g.dropped = true
		if g.uses == 0 {
			replaced = g
		}
	}
	g = &guest{scope: scope, opened: make(chan struct{}), uses: 1}
	gs.bySession[key] = g
	return g, true, replaced
}

// drop keeps new calls away from g.
func (gs *guests) drop(key auth.SessionKey, g *guest) {
	gs.Lock()
	defer gs.Unlock()
	g.dropped = true
	if gs.bySession[key] == g {
		delete(gs.bySession, key)
	}
}

// leave removes a use of g. It returns true when the caller must end the session, and
// calls wait when a next call can still use it.
func (gs *guests) leave(g *guest, wait func() xtime.Timer) bool {
	gs.Lock()
	defer gs.Unlock()
	g.uses--
	if g.uses > 0 || gs.ended {
		return false
	}
	if g.dropped {
		return true
	}
	g.idle = wait()
	return false
}

// end stops the timer of each session, because no call can use one of them again.
func (gs *guests) end() {
	gs.Lock()
	defer gs.Unlock()
	gs.ended = true
	for _, g := range gs.bySession {
		if g.idle != nil {
			g.idle.Stop()
			g.idle = nil
		}
	}
}

// dropIdle drops g and returns true, unless a call uses it again.
func (gs *guests) dropIdle(key auth.SessionKey, g *guest) bool {
	gs.Lock()
	defer gs.Unlock()
	if g.uses > 0 || g.dropped {
		return false
	}
	g.dropped = true
	delete(gs.bySession, key)
	return true
}

// guestScope returns what session can do here to each record of a type. A policy on
// single records gives nothing, because the other Core has other records.
func (s *Service) guestScope(
	ctx context.Context,
	session auth.Session,
) (scope auth.Scope, err error) {
	subject := access.SubjectOf(session)
	var rights rbac.Rights
	if err = s.cfg.DB.WithSnapshot(ctx, func(snap gorp.Snapshot) error {
		if rights, err = s.cfg.Access.NewEnforcer(snap).
			Rights(ctx, subject); err != nil {
			return err
		}
		scope.Name, err = s.guestName(ctx, snap, subject)
		return err
	}); err != nil {
		return auth.Scope{}, err
	}
	allowed := make(map[resource.Type][]access.Action)
	for _, p := range rights.Policies() {
		for _, id := range p.Objects {
			if id.IsType() {
				allowed[id.Type] = append(allowed[id.Type], p.Actions...)
			}
		}
	}
	for t, actions := range allowed {
		slices.Sort(actions)
		scope.Permissions = append(scope.Permissions, auth.Permission{
			Types: []resource.Type{t}, Actions: slices.Compact(actions),
		})
	}
	slices.SortFunc(scope.Permissions, func(a, b auth.Permission) int {
		return cmp.Compare(a.Types[0], b.Types[0])
	})
	return scope, nil
}

// guestName returns the name that the other Core shows for subject, such as "Alice,
// through Core B".
func (s *Service) guestName(
	ctx context.Context,
	snap gorp.Snapshot,
	subject access.Subject,
) (string, error) {
	here, ok, err := s.cfg.Core.Name(ctx, snap)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", errNameless
	}
	// A narrowed subject comes from another Core, which named the person already.
	if scope := subject.Scope(); scope != nil {
		return through(scope.Name, here), nil
	}
	name := subject.ID().String()
	if subject.ID().Type == resource.TypeUser {
		key, err := user.KeyFromResourceID(subject.ID())
		if err != nil {
			return "", err
		}
		var u user.User
		if err := s.cfg.User.NewRetrieve().
			Where(user.MatchKeys(key)).
			Entry(&u).
			Exec(ctx, snap); errors.Skip(err, query.ErrNotFound) != nil {
			return "", err
		}
		name = lo.CoalesceOrEmpty(u.Name, name)
	}
	return through(name, here), nil
}

// through adds here to name. It cuts the end of a long result, so the person stays.
func through(name, here string) string {
	full := []rune(name + ", through " + here)
	return string(full[:min(len(full), maxGuestName)])
}

// openSessionOn opens a session on the other Core of p. A scope that is not nil narrows
// it. Its errors say that the call was not sent, and never that a session here ended.
func (s *Service) openSessionOn(
	ctx context.Context,
	p *peer,
	scope *auth.Scope,
) (openedSession, error) {
	ctx, cancel := context.WithTimeout(ctx, openTimeout)
	defer cancel()
	client, err := s.client(p)
	if err != nil {
		return openedSession{}, err
	}
	session, err := s.openSession(ctx, client, p.link.Load().Secret, scope)
	switch {
	case err == nil:
		return session, nil
	case errors.Is(err, ErrDown):
		return openedSession{}, err
	case errors.Is(err, auth.ErrUserDisabled):
		return openedSession{}, unsentError("the user of this link is disabled on " +
			p.link.Load().Name + ", so the call was not sent")
	case errors.Is(err, auth.ErrAuth):
		return openedSession{}, unsentError(p.link.Load().Name +
			" refused the key of this Core, so the call was not sent")
	default:
		return openedSession{}, unsentError(
			"the call was not sent, because the login to " + p.link.Load().Name +
				" failed: " + err.Error(),
		)
	}
}

// checkGuest returns an error for which isRefusedToken is true when the other Core no
// longer takes the session of g.
func (s *Service) checkGuest(ctx context.Context, p *peer, g *guest) error {
	client, err := s.client(p)
	if err != nil {
		return err
	}
	_, err = client.Send[struct{}, struct{}](
		ctx, renewPath, g.session.token, struct{}{},
	)
	if err == nil || isRefusedToken(err) || ctx.Err() != nil ||
		errors.Is(err, ErrDown) {
		return err
	}
	return unsentError("the call was not sent, because " + p.link.Load().Name +
		" did not confirm the session: " + err.Error())
}

// logOut ends session on the other Core of p. A session that it cannot end stops
// after the idle timeout of the other Core.
func (s *Service) logOut(p *peer, session openedSession) {
	if session.token == "" {
		return
	}
	ctx, cancel := context.WithTimeout(p.ctx, openTimeout)
	defer cancel()
	client, err := s.client(p)
	if err == nil {
		err = logOut(ctx, client, session)
	}
	if err != nil && !isRefusedToken(err) {
		s.cfg.L.Info("failed to end a session on another Core", zap.Error(err))
	}
}

// client returns a client of the routes of the other Core of p.
func (s *Service) client(p *peer) (*http.Client, error) {
	return http.NewClient(http.ClientConfig{
		Instrumentation: s.cfg.Instrumentation,
		Transport:       p,
		Dial:            p.dial,
		Errors:          s.errs,
		URL:             "http://core",
	})
}
