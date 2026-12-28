// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package backup lists, downloads, and deletes the backups of linked Cores that this
// Core keeps.
package backup

import (
	"context"
	"io"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/auth"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac"
	"github.com/synnaxlabs/synnax/pkg/service/core"
	"github.com/synnaxlabs/synnax/pkg/service/link/backup"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
)

// ServiceConfig is the configuration for the API service of the backups.
type ServiceConfig struct {
	// Instrumentation logs who downloads or deletes a backup.
	//
	// [OPTIONAL] - Defaults to noop instrumentation.
	alamos.Instrumentation
	// DB holds the policies that the access checks read.
	//
	// [REQUIRED]
	DB *gorp.DB
	// Backup keeps the backups.
	//
	// [REQUIRED]
	Backup *backup.Service
	// RBAC checks the access of each request.
	//
	// [REQUIRED]
	RBAC *rbac.Service
}

var _ config.Config[ServiceConfig] = ServiceConfig{}

// Override implements config.Config.
func (c ServiceConfig) Override(other ServiceConfig) ServiceConfig {
	c.Instrumentation = override.Zero(c.Instrumentation, other.Instrumentation)
	c.DB = override.Nil(c.DB, other.DB)
	c.Backup = override.Nil(c.Backup, other.Backup)
	c.RBAC = override.Nil(c.RBAC, other.RBAC)
	return c
}

// Validate implements config.Config.
func (c ServiceConfig) Validate() error {
	v := validate.New()
	v.NotNil("db", c.DB)
	v.NotNil("backup", c.Backup)
	v.NotNil("rbac", c.RBAC)
	return v.Error()
}

// Service serves the endpoints of the backups of linked Cores.
type Service struct {
	alamos.Instrumentation
	db       *gorp.DB
	internal *backup.Service
	access   *rbac.Service
}

// NewService returns the Service for the given configurations.
func NewService(cfgs ...ServiceConfig) (*Service, error) {
	cfg, err := config.New(ServiceConfig{}, cfgs...)
	if err != nil {
		return nil, err
	}
	return &Service{
		Instrumentation: cfg.Instrumentation,
		db:              cfg.DB,
		internal:        cfg.Backup,
		access:          cfg.RBAC,
	}, nil
}

// objectID names every backup that this Core makes or keeps as an access control
// object.
var objectID = resource.ID{
	Type: resource.TypeBuiltin, Key: core.BackupResourceKey,
}

func (s *Service) enforce(ctx context.Context, action access.Action) error {
	return s.db.WithSnapshot(ctx, func(snap gorp.Snapshot) error {
		return s.access.NewEnforcer(snap).Enforce(ctx, access.Request{
			Subject: auth.GetSubject(ctx),
			Action:  action,
			Objects: []resource.ID{objectID},
		})
	})
}

// RetrieveResponse is the response of Service.Retrieve.
type RetrieveResponse struct {
	// Backups are the backups that the Core keeps, link by link and the oldest first.
	Backups []backup.Backup `json:"backups"`
}

// Retrieve lists the backups. It needs retrieve on the backups.
func (s *Service) Retrieve(ctx context.Context, _ struct{}) (RetrieveResponse, error) {
	if err := s.enforce(ctx, access.ActionRetrieve); err != nil {
		return RetrieveResponse{}, err
	}
	backups, err := s.internal.List()
	return RetrieveResponse{Backups: backups}, err
}

// DownloadRequest is a request to download the backup that it names.
type DownloadRequest = backup.Key

// DownloadResponse is a stored backup of a linked Core. Write sends it.
type DownloadResponse struct {
	internal *backup.Service
	key      backup.Key
}

// Write writes the backup to w as a tar archive. It returns an error that wraps
// query.ErrNotFound before the first byte when the Core keeps no such backup. After an
// error, the archive in w is not complete.
func (r DownloadResponse) Write(_ context.Context, w io.Writer) (err error) {
	archive, err := r.internal.Open(r.key)
	if err != nil {
		return err
	}
	defer func() { err = errors.Combine(err, archive.Close()) }()
	_, err = io.Copy(w, archive)
	return err
}

// Download returns the backup with the given key. It needs create on the backups, not
// retrieve, because the backup holds every password hash and encrypted secret of the
// linked Core. It refuses a session that a scope narrows, since no scope lets a session
// read credentials.
func (s *Service) Download(
	ctx context.Context,
	req DownloadRequest,
) (DownloadResponse, error) {
	subject := auth.GetSubject(ctx)
	if subject.Scope() != nil {
		return DownloadResponse{}, errors.Wrapf(
			access.ErrDenied,
			"%s cannot download a backup",
			subject,
		)
	}
	if err := s.enforce(ctx, access.ActionCreate); err != nil {
		return DownloadResponse{}, err
	}
	s.L.Info(
		"accepted a request to download a backup of a linked Core",
		zap.Stringer("subject", subject),
		zap.Stringer("link", req.Link),
		zap.Stringer("time", req.Time),
	)
	return DownloadResponse{internal: s.internal, key: req}, nil
}

// DeleteRequest is a request to delete backups of linked Cores.
type DeleteRequest struct {
	// Backups are the backups to delete. A key that matches none is ignored.
	Backups []backup.Key `json:"backups"`
}

// Delete deletes backups. It needs delete on the backups. A task that keeps the backups
// of the link looks at the files each time, not only at its start, so the delete of the
// newest backup makes the next one due at once.
func (s *Service) Delete(ctx context.Context, req DeleteRequest) (struct{}, error) {
	if err := s.enforce(ctx, access.ActionDelete); err != nil {
		return struct{}{}, err
	}
	s.L.Info(
		"accepted a request to delete backups of linked Cores",
		zap.Stringer("subject", auth.GetSubject(ctx)),
		zap.Int("count", len(req.Backups)),
	)
	return struct{}{}, s.internal.Delete(req.Backups...)
}
