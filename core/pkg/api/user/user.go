// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package user exposes users to clients of the Core API.
package user

import (
	"context"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/auth"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	serviceauth "github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/validate"
)

// ServiceConfig is the configuration for the user API service.
type ServiceConfig struct {
	// DB opens the snapshots that access checks read.
	//
	// [REQUIRED]
	DB *gorp.DB
	// RBAC checks the user writes that it must check before they run.
	//
	// [REQUIRED]
	RBAC *rbac.Service
	// User stores and retrieves users.
	//
	// [REQUIRED]
	User *user.Service
	// Auth ends the sessions of a user that a dispatch disables.
	//
	// [REQUIRED]
	Auth *serviceauth.Service
}

var _ config.Config[ServiceConfig] = ServiceConfig{}

// Override implements config.Config.
func (c ServiceConfig) Override(other ServiceConfig) ServiceConfig {
	c.DB = override.Nil(c.DB, other.DB)
	c.RBAC = override.Nil(c.RBAC, other.RBAC)
	c.User = override.Nil(c.User, other.User)
	c.Auth = override.Nil(c.Auth, other.Auth)
	return c
}

// Validate implements config.Config.
func (c ServiceConfig) Validate() error {
	v := validate.New()
	v.NotNil("db", c.DB)
	v.NotNil("rbac", c.RBAC)
	v.NotNil("user", c.User)
	v.NotNil("auth", c.Auth)
	return v.Error()
}

// Service is the API that creates, changes, retrieves, and deletes users.
type Service struct {
	db       *gorp.DB
	access   *rbac.Service
	internal *user.Service
	auth     *serviceauth.Service
}

// NewService opens a Service with the given configurations.
func NewService(cfgs ...ServiceConfig) (*Service, error) {
	cfg, err := config.New(ServiceConfig{}, cfgs...)
	if err != nil {
		return nil, err
	}
	return &Service{
		db:       cfg.DB,
		access:   cfg.RBAC,
		internal: cfg.User,
		auth:     cfg.Auth,
	}, nil
}

type (
	CreateRequest struct {
		Users []user.User `json:"users"`
		// DispatchKey is stamped onto the create broadcasts so the sender skips its
		// echo.
		DispatchKey string `json:"dispatch_key"`
	}
	CreateResponse struct {
		Users []user.User `json:"users"`
	}
)

var _ bind.Returns = CreateResponse{}

// Returned implements bind.Returns.
func (r CreateResponse) Returned() []resource.ID {
	return lo.Map(r.Users, func(e user.User, _ int) resource.ID {
		return user.ResourceID(e.Key)
	})
}

// Replay reads back the users of a create that carried an idempotency key.
func (s *Service) Replay() bind.Replay[CreateResponse, user.Key] {
	return bind.Replay[CreateResponse, user.Key]{
		Index: s.internal.Idempotency(),
		Keys: func(res CreateResponse) []user.Key {
			return lo.Map(res.Users, func(e user.User, _ int) user.Key { return e.Key })
		},
		Retrieve: func(
			ctx context.Context,
			tx gorp.Tx,
			rec gorp.IdempotencyRecord[user.Key],
		) (CreateResponse, error) {
			var res CreateResponse
			if err := s.internal.NewRetrieve().
				Where(user.MatchKeys(rec.Keys...)).
				Entries(&res.Users).
				Exec(ctx, tx); err != nil {
				return CreateResponse{}, err
			}
			return res, nil
		},
	}
}

// Create creates users and returns them. A user with a zero key gets a new one. It
// returns a validation error for a root user, a missing role, or a key that already
// exists. A new user has no login method until it is given a password, API key, or
// provider link.
func (s *Service) Create(
	ctx context.Context,
	tx gorp.Tx,
	req CreateRequest,
) (CreateResponse, error) {
	w := s.internal.NewWriter(tx).WithDispatchKey(req.DispatchKey)
	created := make([]user.User, len(req.Users))
	for i, u := range req.Users {
		var err error
		if created[i], err = w.Create(ctx, u); err != nil {
			return CreateResponse{}, err
		}
	}
	return CreateResponse{Users: created}, nil
}

// DispatchRequest carries an action sequence to apply to a single user.
type DispatchRequest = actions.DispatchRequest[user.Key, user.Action]

// DispatchResponse is the response to a dispatch. Its actions are always empty, as
// the Core adds none.
type DispatchResponse = actions.DispatchResponse[user.Action]

// Dispatch applies the action sequence to the target user atomically, and ends every
// session of a user that it leaves disabled. It returns access.ErrDenied when the
// subject cannot update the user, checked before the write reads the user, and the
// errors of user.Writer.Apply. The binder checks delete on the user when Dispatch ends
// its sessions.
func (s *Service) Dispatch(
	ctx context.Context,
	tx gorp.Tx,
	req DispatchRequest,
) (DispatchResponse, error) {
	if err := s.enforceOnUsers(
		ctx,
		access.ActionUpdate,
		[]user.Key{req.Key},
	); err != nil {
		return DispatchResponse{}, err
	}
	return actions.NoneAdded[user.Action](s.apply(ctx, tx, req))
}

func (s *Service) apply(ctx context.Context, tx gorp.Tx, req DispatchRequest) error {
	if err := s.internal.NewWriter(tx).
		WithDispatchKey(req.DispatchKey).
		Apply(ctx, req.Key, req.Actions...); err != nil {
		return err
	}
	subject := user.ResourceID(req.Key)
	disabled, err := s.internal.Disabled(ctx, tx, subject)
	if err != nil || !disabled {
		return err
	}
	return s.auth.NewWriter(tx).RevokeSubject(ctx, subject)
}

var _ bind.Named = RetrieveRequest{}

// Named implements bind.Named. It returns the users that the top level of Where selects
// by key.
func (r RetrieveRequest) Named() []resource.ID {
	if r.Where == nil {
		return nil
	}
	return bind.Keys(r.Where.Key, user.ResourceID)
}

// Retrieve returns the users that req selects and that the subject can retrieve.
func (s *Service) Retrieve(
	ctx context.Context,
	snap bind.Snapshot,
	req RetrieveRequest,
) (RetrieveResponse, error) {
	res := RetrieveResponse{Seq: snap.Seq()}
	q, err := ApplyRetrieve(req, s.internal.NewRetrieve().Entries(&res.Users))
	if err != nil {
		return RetrieveResponse{}, err
	}
	if err = q.Where(bind.Filter(snap, user.Match)).Exec(ctx, snap); err != nil {
		return RetrieveResponse{}, err
	}
	return res, nil
}

type DeleteRequest struct {
	Keys []user.Key `json:"keys"`
}

// Delete deletes the users with the provided keys, with their passwords, API keys, and
// sessions. It returns access.ErrDenied when the subject cannot delete the users, and
// a validation error when a user is a root user.
func (s *Service) Delete(
	ctx context.Context,
	tx gorp.Tx,
	req DeleteRequest,
) (struct{}, error) {
	if err := s.enforceOnUsers(ctx, access.ActionDelete, req.Keys); err != nil {
		return struct{}{}, err
	}
	return struct{}{}, s.internal.NewWriter(tx).Delete(ctx, req.Keys...)
}

// enforceOnUsers checks the action on the users with the provided keys before a write
// reads them, so a subject without access learns nothing from the root-user guard. It
// reads committed policies, so a policy staged in the same transaction grants nothing.
func (s *Service) enforceOnUsers(
	ctx context.Context,
	action access.Action,
	keys []user.Key,
) error {
	return s.access.NewEnforcer(s.db).Enforce(ctx, access.Request{
		Subject: auth.GetSubject(ctx),
		Action:  action,
		Objects: user.ResourceIDsFromKeys(keys),
	})
}
