// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package session lets clients of the Core API log in, renew a session, and retrieve
// and end sessions.
package session

import (
	"context"
	"uuid"

	"github.com/samber/lo"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/gorp"
	apiauth "github.com/synnaxlabs/synnax/pkg/api/auth"
	"github.com/synnaxlabs/synnax/pkg/api/auth/throttle"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/synnax/pkg/service/auth/password"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/validate"
)

// ServiceConfig is the configuration for the session API service.
type ServiceConfig struct {
	// DB opens the snapshots that user lookups read.
	//
	// [REQUIRED]
	DB *gorp.DB
	// Auth logs subjects in and stores their sessions.
	//
	// [REQUIRED]
	Auth *auth.Service
	// Password gives the username that session responses send for a user.
	//
	// [REQUIRED]
	Password *password.Service
	// User stores and retrieves users.
	//
	// [REQUIRED]
	User *user.Service
	// Throttle holds the answers of repeated failed password logins.
	//
	// [REQUIRED]
	Throttle *throttle.Throttle
}

var _ config.Config[ServiceConfig] = ServiceConfig{}

// Override implements config.Config.
func (c ServiceConfig) Override(other ServiceConfig) ServiceConfig {
	c.DB = override.Nil(c.DB, other.DB)
	c.Auth = override.Nil(c.Auth, other.Auth)
	c.Password = override.Nil(c.Password, other.Password)
	c.User = override.Nil(c.User, other.User)
	c.Throttle = override.Nil(c.Throttle, other.Throttle)
	return c
}

// Validate implements config.Config.
func (c ServiceConfig) Validate() error {
	v := validate.New()
	v.NotNil("db", c.DB)
	v.NotNil("auth", c.Auth)
	v.NotNil("password", c.Password)
	v.NotNil("user", c.User)
	v.NotNil("throttle", c.Throttle)
	return v.Error()
}

// Service logs subjects in and lists, renews, and ends their sessions.
type Service struct {
	db       *gorp.DB
	auth     *auth.Service
	password *password.Service
	user     *user.Service
	throttle *throttle.Throttle
}

// NewService opens a new session API service.
func NewService(cfgs ...ServiceConfig) (*Service, error) {
	cfg, err := config.New(ServiceConfig{}, cfgs...)
	if err != nil {
		return nil, err
	}
	return &Service{
		db:       cfg.DB,
		auth:     cfg.Auth,
		password: cfg.Password,
		user:     cfg.User,
		throttle: cfg.Throttle,
	}, nil
}

// User is the user record that session responses send. Username, FirstName, and
// LastName let clients from before the user record dropped them parse the response.
type User struct {
	user.User
	// Username is the login name of the user's password, or empty when the user has
	// no password.
	Username string `json:"username"`
	// FirstName is the user's name.
	FirstName string `json:"first_name"`
	// LastName is always empty.
	LastName string `json:"last_name"`
}

// CreateRequest logs a subject in with a proof.
type CreateRequest struct {
	// Proof is what the subject presents. Its method selects the authenticator.
	Proof auth.Proof `json:"proof"`
	// Client names the client for the session's owner, such as "Console on macOS". When
	// it is empty, the session keeps the user agent of the request.
	Client string `json:"client"`
	// Cookie asks for the token in a cookie that page scripts cannot read, in place of
	// the response body. A browser client sets it. Only the HTTP transport honors it.
	Cookie bool `json:"cookie"`
}

// CreateResponse is the session a proof opened.
type CreateResponse struct {
	// Token is the session token to send with every later request.
	Token string `json:"token"`
	// Session is the session the proof opened.
	Session auth.Session `json:"session"`
	// User is the user record of the subject, when the subject is a user.
	User *User `json:"user,omitempty"`
}

// Create logs the subject in with the proof in req and returns the session, its token,
// and the user record when the subject is a user. With req.Cookie set, the token goes
// to the transport through [apiauth.SessionCookieParam] and the body carries none. The
// answer to a wrong password waits as [throttle.Throttle] does.
func (s *Service) Create(
	ctx context.Context,
	req CreateRequest,
) (CreateResponse, error) {
	var (
		session auth.Session
		tk      string
	)
	logIn := func() (err error) {
		session, tk, err = s.auth.LogIn(
			ctx,
			req.Proof,
			apiauth.OriginOf(ctx, req.Client),
		)
		return err
	}
	var err error
	if p, ok := req.Proof.Variant.(auth.PasswordProof); ok {
		err = s.throttle.Check(freighter.MDFromContext(ctx), p.Username, logIn)
	} else {
		err = logIn()
	}
	if err != nil {
		return CreateResponse{}, err
	}
	return s.Respond(ctx, session, tk, req.Cookie)
}

// Respond returns the response of a session opened with token, and delivers the token
// as Create does when cookie is set.
func (s *Service) Respond(
	ctx context.Context,
	session auth.Session,
	token string,
	cookie bool,
) (CreateResponse, error) {
	res := CreateResponse{
		Token:   apiauth.Deliver(ctx, s.auth, token, cookie),
		Session: session,
	}
	var err error
	if res.User, err = s.userOf(ctx, session.Subject); err != nil {
		return CreateResponse{}, err
	}
	return res, nil
}

// RenewResponse is the caller's session, so a client that holds only a token learns who
// it is.
type RenewResponse struct {
	// Session is the caller's session.
	Session auth.Session `json:"session"`
	// User is the user record of the subject, when the subject is a user.
	User *User `json:"user,omitempty"`
}

// Renew reports activity on the caller's session and returns it. The middleware
// records the activity when it checks the token.
func (s *Service) Renew(
	ctx context.Context,
	_ struct{},
) (RenewResponse, error) {
	session := apiauth.GetSession(ctx)
	if err := s.db.WithSnapshot(ctx, func(snap gorp.Snapshot) error {
		return s.auth.LoadOrigins(ctx, snap, &session)
	}); err != nil {
		return RenewResponse{}, err
	}
	s.auth.LoadLastActive(&session)
	u, err := s.userOf(ctx, session.Subject)
	if err != nil {
		return RenewResponse{}, err
	}
	return RenewResponse{Session: session, User: u}, nil
}

func (s *Service) userOf(ctx context.Context, subject resource.ID) (*User, error) {
	if subject.Type != resource.TypeUser {
		return nil, nil
	}
	key, err := uuid.Parse(subject.Key)
	if err != nil {
		return nil, err
	}
	var (
		u User
		p password.Password
	)
	if err := s.db.WithSnapshot(ctx, func(snap gorp.Snapshot) error {
		if err := s.user.NewRetrieve().
			Where(user.MatchKeys(key)).
			Entry(&u.User).
			Exec(ctx, snap); err != nil {
			return err
		}
		return errors.Skip(s.password.NewRetrieve().
			Where(password.MatchSubjects(subject)).
			Entry(&p).
			Exec(ctx, snap), query.ErrNotFound)
	}); err != nil {
		return nil, err
	}
	u.Username = p.Username
	u.FirstName = u.Name
	return &u, nil
}

// RetrieveRequest selects sessions to list.
type RetrieveRequest struct {
	// Subjects limits the result to these subjects' sessions. Empty means the caller.
	Subjects []resource.ID `json:"subjects"`
}

// RetrieveResponse lists sessions.
type RetrieveResponse struct {
	// Sessions are the sessions that matched.
	Sessions []auth.Session `json:"sessions"`
}

// Holders implements bind.Held.
func (r RetrieveRequest) Holders() []resource.ID { return r.Subjects }

// Retrieve lists the sessions of the given subjects in snap, or the caller's sessions
// when the request names no subject.
func (s *Service) Retrieve(
	ctx context.Context,
	snap gorp.Snapshot,
	req RetrieveRequest,
) (RetrieveResponse, error) {
	subjects := req.Subjects
	if len(subjects) == 0 {
		subjects = []resource.ID{apiauth.GetSubject(ctx)}
	}
	sessions := make([]auth.Session, 0)
	if err := s.auth.NewRetrieve().
		Where(auth.MatchSubjects(subjects...)).
		Entries(&sessions).
		Exec(ctx, snap); err != nil {
		return RetrieveResponse{}, err
	}
	listed := lo.ToSlicePtr(sessions)
	if err := s.auth.LoadOrigins(ctx, snap, listed...); err != nil {
		return RetrieveResponse{}, err
	}
	s.auth.LoadLastActive(listed...)
	return RetrieveResponse{Sessions: sessions}, nil
}

// DeleteRequest names sessions to end.
type DeleteRequest struct {
	// Keys are the sessions to end.
	Keys []auth.SessionKey `json:"keys"`
}

// Delete ends the given sessions. Unknown keys are ignored. A client of another session
// learns that it was revoked. Ending the caller's own session is a logout, and asks the
// transport to clear its cookie, if it set one.
func (s *Service) Delete(
	ctx context.Context,
	tx gorp.Tx,
	req DeleteRequest,
) (struct{}, error) {
	w := s.auth.NewWriter(tx)
	own := apiauth.GetSession(ctx).Key
	if lo.Contains(req.Keys, own) {
		freighter.MDFromContext(ctx).Set(
			apiauth.SessionCookieParam,
			apiauth.SessionCookie{},
		)
		if err := w.Delete(ctx, own); err != nil {
			return struct{}{}, err
		}
	}
	return struct{}{}, w.Revoke(
		ctx,
		auth.EndReasonRevoked,
		lo.Without(req.Keys, own)...,
	)
}
