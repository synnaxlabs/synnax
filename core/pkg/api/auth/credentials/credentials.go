// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package credentials changes every credential of a user at once.
package credentials

import (
	"context"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	apiauth "github.com/synnaxlabs/synnax/pkg/api/auth"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/synnax/pkg/service/auth/apikey"
	"github.com/synnaxlabs/synnax/pkg/service/auth/oidc"
	"github.com/synnaxlabs/synnax/pkg/service/auth/oidc/invite"
	"github.com/synnaxlabs/synnax/pkg/service/auth/password"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/validate"
)

// ServiceConfig is the configuration for the credentials API service.
type ServiceConfig struct {
	// DB opens the snapshots that access checks read.
	//
	// [REQUIRED]
	DB *gorp.DB
	// Auth ends the sessions of the user.
	//
	// [REQUIRED]
	Auth *auth.Service
	// Password hashes and stores the new password.
	//
	// [REQUIRED]
	Password *password.Service
	// APIKey deletes the API keys of the user.
	//
	// [REQUIRED]
	APIKey *apikey.Service
	// OIDC deletes the provider links of the user.
	//
	// [REQUIRED]
	OIDC *oidc.Service
	// Invite deletes the invite of the user.
	//
	// [REQUIRED]
	Invite *invite.Service
	// User tells whether the user exists.
	//
	// [REQUIRED]
	User *user.Service
	// RBAC checks access on the user before a slow hash.
	//
	// [REQUIRED]
	RBAC *rbac.Service
}

var _ config.Config[ServiceConfig] = ServiceConfig{}

// Override implements config.Config.
func (c ServiceConfig) Override(other ServiceConfig) ServiceConfig {
	c.DB = override.Nil(c.DB, other.DB)
	c.Auth = override.Nil(c.Auth, other.Auth)
	c.Password = override.Nil(c.Password, other.Password)
	c.APIKey = override.Nil(c.APIKey, other.APIKey)
	c.OIDC = override.Nil(c.OIDC, other.OIDC)
	c.Invite = override.Nil(c.Invite, other.Invite)
	c.User = override.Nil(c.User, other.User)
	c.RBAC = override.Nil(c.RBAC, other.RBAC)
	return c
}

// Validate implements config.Config.
func (c ServiceConfig) Validate() error {
	v := validate.New()
	v.NotNil("db", c.DB)
	v.NotNil("auth", c.Auth)
	v.NotNil("password", c.Password)
	v.NotNil("api_key", c.APIKey)
	v.NotNil("oidc", c.OIDC)
	v.NotNil("invite", c.Invite)
	v.NotNil("user", c.User)
	v.NotNil("rbac", c.RBAC)
	return v.Error()
}

// Service resets the credentials of users.
type Service struct {
	cfg ServiceConfig
}

// NewService opens a new credentials API service.
func NewService(cfgs ...ServiceConfig) (*Service, error) {
	cfg, err := config.New(ServiceConfig{}, cfgs...)
	if err != nil {
		return nil, err
	}
	return &Service{cfg: cfg}, nil
}

// ResetRequest names a user whose credentials to reset.
type ResetRequest struct {
	// User is the user. A caller cannot reset itself.
	User user.Key `json:"user"`
	// Password is the new password. It is required when the user has a password, and
	// refused when the user has none.
	Password string `json:"password"`
}

func (s *Service) retrievePassword(
	ctx context.Context,
	snap gorp.Snapshot,
	subject resource.ID,
) (p password.Password, exists bool, err error) {
	err = s.cfg.Password.NewRetrieve().
		Where(password.MatchSubjects(subject)).
		Entry(&p).
		Exec(ctx, snap)
	if errors.Is(err, query.ErrNotFound) {
		return password.Password{}, false, nil
	}
	return p, err == nil, err
}

// assertPassword returns a validation error unless given is empty exactly when the user
// has no password.
func assertPassword(given string, exists bool) error {
	if exists && given == "" {
		return validate.PathedError(
			validate.Errorf("required, because the user has a password"),
			"password",
		)
	}
	if !exists && given != "" {
		return validate.PathedError(
			validate.Errorf("the user has no password to replace"),
			"password",
		)
	}
	return nil
}

// PrepareReset hashes the new password of req. It returns access.ErrDenied when the
// caller cannot update and delete the user, an error wrapping query.ErrNotFound when
// the user does not exist, and a validation error when the user is the
// caller, or when the password is missing, not wanted, or breaks the password rules.
func (s *Service) PrepareReset(
	ctx context.Context,
	req ResetRequest,
) (password.Hash, error) {
	subject := user.ResourceID(req.User)
	caller := apiauth.GetSubject(ctx)
	if subject == caller {
		return password.Hash{}, validate.PathedError(
			validate.Errorf("you cannot reset your own credentials"),
			"user",
		)
	}
	if err := s.cfg.DB.WithSnapshot(ctx, func(snap gorp.Snapshot) error {
		// The binder checks the same access on the records that Reset changes. A hash
		// is slow, so a denied caller costs none.
		enforcer := s.cfg.RBAC.NewEnforcer(snap)
		for _, action := range []access.Action{
			access.ActionUpdate,
			access.ActionDelete,
		} {
			if err := enforcer.Enforce(ctx, access.Request{
				Subject: caller,
				Action:  action,
				Objects: []resource.ID{subject},
			}); err != nil {
				return err
			}
		}
		exists, err := s.cfg.User.NewRetrieve().
			Where(user.MatchKeys(req.User)).
			Exists(ctx, snap)
		if err != nil {
			return err
		}
		if !exists {
			return errors.Wrapf(query.ErrNotFound, "%s", subject)
		}
		if _, exists, err = s.retrievePassword(ctx, snap, subject); err != nil {
			return err
		}
		return assertPassword(req.Password, exists)
	}); err != nil {
		return password.Hash{}, err
	}
	if req.Password == "" {
		return password.Hash{}, nil
	}
	return s.cfg.Password.Hash(req.Password)
}

// Reset replaces the password of the user with the one that PrepareReset hashed,
// deletes the API keys, provider links, and invite of the user, and ends every session
// of the user. It returns a validation error when the user got or lost a password since
// PrepareReset.
func (s *Service) Reset(
	ctx context.Context,
	tx gorp.Tx,
	req ResetRequest,
	hash password.Hash,
) (struct{}, error) {
	subject := user.ResourceID(req.User)
	current, exists, err := s.retrievePassword(ctx, tx, subject)
	if err != nil {
		return struct{}{}, err
	}
	if err := assertPassword(req.Password, exists); err != nil {
		return struct{}{}, err
	}
	// The sessions end first, because the delete of a credential ends its sessions
	// without a reason.
	if exists {
		if err := s.cfg.Auth.NewWriter(tx).RevokeCredential(
			ctx,
			auth.EndReasonPasswordChanged,
			current.Key,
		); err != nil {
			return struct{}{}, err
		}
		if err := s.cfg.Password.NewWriter(tx).SetHash(ctx, subject, hash); err != nil {
			return struct{}{}, err
		}
	}
	if err := s.revokeSessions(ctx, tx, subject); err != nil {
		return struct{}{}, err
	}
	if err := s.deleteKeys(ctx, tx, subject); err != nil {
		return struct{}{}, err
	}
	if err := s.deleteLinks(ctx, tx, req.User); err != nil {
		return struct{}{}, err
	}
	return struct{}{}, s.deleteInvites(ctx, tx, req.User)
}

func (s *Service) revokeSessions(
	ctx context.Context,
	tx gorp.Tx,
	subject resource.ID,
) error {
	var sessions []auth.Session
	if err := s.cfg.Auth.NewRetrieve().
		Where(auth.MatchSubjects(subject)).
		Entries(&sessions).
		Exec(ctx, tx); err != nil {
		return err
	}
	return s.cfg.Auth.NewWriter(tx).Revoke(
		ctx,
		auth.EndReasonRevoked,
		lo.Map(sessions, func(e auth.Session, _ int) auth.SessionKey {
			return e.Key
		})...,
	)
}

func (s *Service) deleteKeys(
	ctx context.Context,
	tx gorp.Tx,
	subject resource.ID,
) error {
	var keys []apikey.APIKey
	if err := s.cfg.APIKey.NewRetrieve().
		Where(apikey.MatchSubjects(subject)).
		Entries(&keys).
		Exec(ctx, tx); err != nil {
		return err
	}
	return s.cfg.APIKey.NewWriter(tx).Delete(
		ctx,
		lo.Map(keys, func(k apikey.APIKey, _ int) apikey.Key { return k.Key })...,
	)
}

func (s *Service) deleteLinks(ctx context.Context, tx gorp.Tx, u user.Key) error {
	var links []oidc.Link
	if err := s.cfg.OIDC.NewRetrieve().
		Where(oidc.MatchUsers(u)).
		Entries(&links).
		Exec(ctx, tx); err != nil {
		return err
	}
	return s.cfg.OIDC.NewWriter(tx).Delete(
		ctx,
		lo.Map(links, func(l oidc.Link, _ int) oidc.LinkKey { return l.Key })...,
	)
}

func (s *Service) deleteInvites(ctx context.Context, tx gorp.Tx, u user.Key) error {
	var invites []invite.Invite
	if err := s.cfg.Invite.NewRetrieve().
		Where(invite.MatchUsers(u)).
		Entries(&invites).
		Exec(ctx, tx); err != nil {
		return err
	}
	return s.cfg.Invite.NewWriter(tx).Delete(
		ctx,
		lo.Map(invites, func(i invite.Invite, _ int) invite.Key { return i.Key })...,
	)
}
