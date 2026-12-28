// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package avatar lets clients of the Core API upload, remove, and read the pictures of
// users.
package avatar

import (
	"context"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	apiauth "github.com/synnaxlabs/synnax/pkg/api/auth"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac"
	"github.com/synnaxlabs/synnax/pkg/service/avatar"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/validate"
)

// ServiceConfig is the configuration for the avatar API service.
type ServiceConfig struct {
	// DB opens the snapshots that access checks read.
	//
	// [REQUIRED]
	DB *gorp.DB
	// Avatar makes and stores pictures.
	//
	// [REQUIRED]
	Avatar *avatar.Service
	// RBAC checks access on the user whose picture another caller uploads.
	//
	// [REQUIRED]
	RBAC *rbac.Service
}

var _ config.Config[ServiceConfig] = ServiceConfig{}

// Override implements config.Config.
func (c ServiceConfig) Override(other ServiceConfig) ServiceConfig {
	c.DB = override.Nil(c.DB, other.DB)
	c.Avatar = override.Nil(c.Avatar, other.Avatar)
	c.RBAC = override.Nil(c.RBAC, other.RBAC)
	return c
}

// Validate implements config.Config.
func (c ServiceConfig) Validate() error {
	v := validate.New()
	v.NotNil("db", c.DB)
	v.NotNil("avatar", c.Avatar)
	v.NotNil("rbac", c.RBAC)
	return v.Error()
}

// Service sets, removes, resets, and lists the avatars of users.
type Service struct {
	db     *gorp.DB
	avatar *avatar.Service
	access *rbac.Service
}

// NewService opens a new avatar API service.
func NewService(cfgs ...ServiceConfig) (*Service, error) {
	cfg, err := config.New(ServiceConfig{}, cfgs...)
	if err != nil {
		return nil, err
	}
	return &Service{db: cfg.DB, avatar: cfg.Avatar, access: cfg.RBAC}, nil
}

// SetRequest gives a user a picture.
type SetRequest struct {
	// Subject is the user to give the picture. Empty means the caller.
	Subject resource.ID `json:"subject"`
	// Image is a JPEG, PNG, GIF, or WebP file.
	Image []byte `json:"image"`
}

// PrepareSet makes the picture that Set stores. It returns a validation error when the
// subject is not a user or the Core cannot use the image, and an error wrapping
// access.ErrDenied when the caller cannot give another user a picture.
func (s *Service) PrepareSet(
	ctx context.Context,
	req SetRequest,
) (avatar.Image, error) {
	subject, err := apiauth.ResolveUser(ctx, req.Subject)
	if err != nil {
		return avatar.Image{}, err
	}
	if caller := apiauth.GetSubject(ctx); !caller.Is(subject) {
		// The binder checks the same access when it stores the picture. One picture
		// decodes at a time, so a denied caller must not take the turn.
		if err := s.db.WithSnapshot(ctx, func(snap gorp.Snapshot) error {
			exists, err := s.avatar.NewRetrieve().
				Where(avatar.MatchSubjects(subject)).
				Exists(ctx, snap)
			if err != nil {
				return err
			}
			return s.access.NewEnforcer(snap).Enforce(ctx, access.Request{
				Subject: caller,
				Action: lo.Ternary(
					exists,
					access.ActionUpdate,
					access.ActionCreate,
				),
				Objects: []resource.ID{subject},
			})
		}); err != nil {
			return avatar.Image{}, err
		}
	}
	return s.avatar.Prepare(ctx, req.Image)
}

// Set stores the picture that PrepareSet made, in place of the subject's avatar. For
// another user, it needs create on that user for a first avatar, and update for the
// next ones. It returns a validation error when the user does not exist.
func (s *Service) Set(
	ctx context.Context,
	tx gorp.Tx,
	req SetRequest,
	img avatar.Image,
) (struct{}, error) {
	subject, err := apiauth.ResolveUser(ctx, req.Subject)
	if err != nil {
		return struct{}{}, err
	}
	return struct{}{}, s.avatar.NewWriter(tx).Set(ctx, subject, img)
}

// RemoveRequest takes the picture of a user away.
type RemoveRequest struct {
	// Subject is the user whose picture to remove. Empty means the caller.
	Subject resource.ID `json:"subject"`
}

// Remove records that the subject wants no picture. It needs the same access as Set,
// and returns a validation error when the subject is not a user or does not exist.
func (s *Service) Remove(
	ctx context.Context,
	tx gorp.Tx,
	req RemoveRequest,
) (struct{}, error) {
	subject, err := apiauth.ResolveUser(ctx, req.Subject)
	if err != nil {
		return struct{}{}, err
	}
	return struct{}{}, s.avatar.NewWriter(tx).Remove(ctx, subject)
}

// ResetRequest takes back the choice of picture of a user.
type ResetRequest struct {
	// Subject is the user whose avatar to delete. Empty means the caller.
	Subject resource.ID `json:"subject"`
}

// Reset deletes the avatar of the subject, so its next login through a provider copies
// the provider's picture. For another user, it needs delete on that user. It returns a
// validation error when the subject is not a user, and does nothing for a user with no
// avatar.
func (s *Service) Reset(
	ctx context.Context,
	tx gorp.Tx,
	req ResetRequest,
) (struct{}, error) {
	subject, err := apiauth.ResolveUser(ctx, req.Subject)
	if err != nil {
		return struct{}{}, err
	}
	return struct{}{}, s.avatar.NewWriter(tx).Reset(ctx, subject)
}

// RetrieveRequest selects avatars to read.
type RetrieveRequest struct {
	// Subjects are the users whose avatars to read. Empty means the caller.
	Subjects []resource.ID `json:"subjects"`
}

// RetrieveResponse lists avatars.
type RetrieveResponse struct {
	// Avatars are the avatars of the requested subjects that have one.
	Avatars []avatar.Avatar `json:"avatars"`
}

// Retrieve reads the avatars of the requested subjects in snap. It leaves out a subject
// that has none. It needs retrieve on each user but the caller.
func (s *Service) Retrieve(
	ctx context.Context,
	snap bind.Snapshot,
	req RetrieveRequest,
) (RetrieveResponse, error) {
	caller := apiauth.GetSubject(ctx)
	subjects := req.Subjects
	if len(subjects) == 0 {
		subjects = []resource.ID{caller.ID()}
	}
	if err := snap.Enforce(lo.Reject(
		subjects,
		func(id resource.ID, _ int) bool { return caller.Is(id) },
	)...); err != nil {
		return RetrieveResponse{}, err
	}
	avatars := make([]avatar.Avatar, 0, len(subjects))
	if err := s.avatar.NewRetrieve().
		Where(avatar.MatchSubjects(subjects...)).
		Entries(&avatars).
		Exec(ctx, snap); err != nil && !errors.Is(err, query.ErrNotFound) {
		return RetrieveResponse{}, err
	}
	return RetrieveResponse{Avatars: avatars}, nil
}
