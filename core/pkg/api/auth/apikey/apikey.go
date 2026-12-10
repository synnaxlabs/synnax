// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package apikey lets clients of the Core API create, retrieve, and delete API keys.
package apikey

import (
	"context"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	apiauth "github.com/synnaxlabs/synnax/pkg/api/auth"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/synnax/pkg/service/auth/apikey"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/validate"
)

// ServiceConfig is the configuration for the API key API service.
type ServiceConfig struct {
	// Auth ends the sessions of deleted keys.
	//
	// [REQUIRED]
	Auth *auth.Service
	// APIKey stores API keys.
	//
	// [REQUIRED]
	APIKey *apikey.Service
}

var _ config.Config[ServiceConfig] = ServiceConfig{}

// Override implements config.Config.
func (c ServiceConfig) Override(other ServiceConfig) ServiceConfig {
	c.Auth = override.Nil(c.Auth, other.Auth)
	c.APIKey = override.Nil(c.APIKey, other.APIKey)
	return c
}

// Validate implements config.Config.
func (c ServiceConfig) Validate() error {
	v := validate.New("api.auth.apikey")
	v.NotNil("auth", c.Auth)
	v.NotNil("api_key", c.APIKey)
	return v.Error()
}

// Service creates, lists, rotates, and deletes API keys.
type Service struct {
	auth   *auth.Service
	apiKey *apikey.Service
}

// NewService opens a new API key API service.
func NewService(cfgs ...ServiceConfig) (*Service, error) {
	cfg, err := config.New(ServiceConfig{}, cfgs...)
	if err != nil {
		return nil, err
	}
	return &Service{auth: cfg.Auth, apiKey: cfg.APIKey}, nil
}

func apiKey(k apikey.APIKey) APIKey {
	return APIKey{
		Key:     k.Key,
		Subject: k.Subject,
		Name:    k.Name,
		Created: k.Created,
		Expires: k.Expires,
	}
}

// CreateRequest creates an API key.
type CreateRequest struct {
	// Subject is the user or rack the key logs in as. Empty means the caller.
	Subject resource.ID `json:"subject"`
	// Name is a label that tells the subject's keys apart.
	Name string `json:"name"`
	// Expiry is when the key stops logging in. A request without one gets the longest
	// expiry the Core allows.
	Expiry apikey.Expiry `json:"expiry"`
}

// CreateResponse is a new API key.
type CreateResponse struct {
	// Token is the API key to log in with. It is the only copy of its secret.
	Token string `json:"token"`
	// Key is the stored key.
	Key APIKey `json:"key"`
}

// Create creates an API key for the caller, or for another user or rack. It returns a
// validation error when the API key method is off, the name is empty, the subject is
// not a user or rack that exists, or the expiry is not one the Core allows.
func (s *Service) Create(
	ctx context.Context,
	tx gorp.Tx,
	req CreateRequest,
) (CreateResponse, error) {
	if err := s.auth.Accepts(auth.MethodAPIKey); err != nil {
		return CreateResponse{}, err
	}
	expires, err := s.apiKey.Expires(req.Expiry)
	if err != nil {
		return CreateResponse{}, err
	}
	subject := lo.Ternary(req.Subject.IsZero(), apiauth.GetSubject(ctx), req.Subject)
	k, token, err := s.apiKey.NewWriter(tx).Create(ctx, subject, req.Name, expires)
	if err != nil {
		return CreateResponse{}, err
	}
	return CreateResponse{Token: token, Key: apiKey(k)}, nil
}

// RotateRequest proves that the caller holds the API key it rotates, so a session token
// alone cannot mint a secret that outlives the key.
type RotateRequest struct {
	// Token is the current or previous token of the API key that the caller's session
	// logged in with.
	Token string `json:"token"`
}

// RotateResponse is the rotated API key and the session that replaces the caller's.
type RotateResponse struct {
	// Token is the API key to log in with. It is the only copy of its new secret.
	Token string `json:"token"`
	// Key is the rotated key.
	Key APIKey `json:"key"`
	// SessionToken is the token of the new session.
	SessionToken string `json:"session_token"`
	// Session is the session that replaces the caller's.
	Session auth.Session `json:"session"`
}

// Rotate gives the API key that the caller's session logged in with a new secret. It
// ends the caller's session and returns the key, its new token, and a new session on
// the new secret. The key's other sessions stay open. The token that the caller rotated
// with logs in until the new token logs in or the new session handles a request, so a
// caller that loses the response can log in and rotate again with it. The key then
// lasts as long as it did before, at most the maximum key lifetime. Rotate returns a
// validation error when the API key method is off or the token is empty, and
// [auth.ErrInvalidCredentials] when the key has expired or the token is not the
// current or previous token of the session's key.
func (s *Service) Rotate(
	ctx context.Context,
	tx gorp.Tx,
	req RotateRequest,
) (RotateResponse, error) {
	if err := s.auth.Accepts(auth.MethodAPIKey); err != nil {
		return RotateResponse{}, err
	}
	if req.Token == "" {
		return RotateResponse{}, errors.Wrap(
			validate.ErrValidation,
			"the session did not log in with an API key",
		)
	}
	caller := apiauth.GetSession(ctx)
	w := s.apiKey.NewWriter(tx)
	k, token, err := w.Rotate(ctx, caller.Credential, req.Token)
	if err != nil {
		return RotateResponse{}, err
	}
	sessions := s.auth.NewWriter(tx)
	if err = sessions.Delete(ctx, caller.Key); err != nil {
		return RotateResponse{}, err
	}
	if err = sessions.SetCredentialVersion(ctx, k.Key, k.Created); err != nil {
		return RotateResponse{}, err
	}
	session, sessionToken, err := sessions.Open(ctx, k.Subject, k.Key)
	if err != nil {
		return RotateResponse{}, err
	}
	if err = w.SetPendingSession(ctx, k.Key, session.Key); err != nil {
		return RotateResponse{}, err
	}
	return RotateResponse{
		Token:        token,
		Key:          apiKey(k),
		SessionToken: sessionToken,
		Session:      session,
	}, nil
}

// RetrieveRequest selects API keys to list.
type RetrieveRequest struct {
	// Subjects limits the result to these subjects' keys. Empty means the caller.
	Subjects []resource.ID `json:"subjects"`
}

// RetrieveResponse lists API keys without their hashes.
type RetrieveResponse struct {
	// Keys are the keys that matched.
	Keys []APIKey `json:"keys"`
}

// Holders implements bind.Held.
func (r RetrieveRequest) Holders() []resource.ID { return r.Subjects }

// Retrieve lists the API keys of the given subjects in snap, or the caller's keys when
// the request names no subject.
func (s *Service) Retrieve(
	ctx context.Context,
	snap gorp.Snapshot,
	req RetrieveRequest,
) (RetrieveResponse, error) {
	subjects := req.Subjects
	if len(subjects) == 0 {
		subjects = []resource.ID{apiauth.GetSubject(ctx)}
	}
	var keys []apikey.APIKey
	if err := s.apiKey.NewRetrieve().
		Where(apikey.MatchSubjects(subjects...)).
		Entries(&keys).
		Exec(ctx, snap); err != nil {
		return RetrieveResponse{}, err
	}
	return RetrieveResponse{
		Keys: lo.Map(keys, func(k apikey.APIKey, _ int) APIKey {
			return apiKey(k)
		}),
	}, nil
}

// DeleteRequest names API keys to delete.
type DeleteRequest struct {
	// Keys are the API keys to delete.
	Keys []apikey.Key `json:"keys"`
}

// Delete deletes the given API keys and ends the sessions they opened. Unknown keys are
// ignored.
func (s *Service) Delete(
	ctx context.Context,
	tx gorp.Tx,
	req DeleteRequest,
) (struct{}, error) {
	var keys []apikey.APIKey
	if err := s.apiKey.NewRetrieve().
		Where(apikey.MatchKeys(req.Keys...)).
		Entries(&keys).
		Exec(ctx, tx); err != nil && !errors.Is(err, query.ErrNotFound) {
		return struct{}{}, err
	}
	stored := lo.Map(keys, func(k apikey.APIKey, _ int) apikey.Key { return k.Key })
	if err := s.apiKey.NewWriter(tx).Delete(ctx, stored...); err != nil {
		return struct{}{}, err
	}
	return struct{}{}, s.auth.NewWriter(tx).RevokeCredential(ctx, stored...)
}
