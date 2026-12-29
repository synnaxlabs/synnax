// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package core lets an administrator name a Core and take a backup of it.
package core

import (
	"context"
	"io"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/auth"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac"
	"github.com/synnaxlabs/synnax/pkg/service/core"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
)

// ServiceConfig is the configuration for the API service of the Core.
type ServiceConfig struct {
	// Instrumentation logs who takes a backup.
	//
	// [OPTIONAL] - Defaults to noop instrumentation.
	alamos.Instrumentation
	// DB holds the policies that the access check of a backup reads.
	//
	// [REQUIRED]
	DB *gorp.DB
	// Core names the Core and backs it up.
	//
	// [REQUIRED]
	Core *core.Service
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
	c.Core = override.Nil(c.Core, other.Core)
	c.RBAC = override.Nil(c.RBAC, other.RBAC)
	return c
}

// Validate implements config.Config.
func (c ServiceConfig) Validate() error {
	v := validate.New()
	v.NotNil("db", c.DB)
	v.NotNil("core", c.Core)
	v.NotNil("rbac", c.RBAC)
	return v.Error()
}

// Service serves the endpoints that name the Core and back it up.
type Service struct {
	alamos.Instrumentation
	db       *gorp.DB
	internal *core.Service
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
		internal:        cfg.Core,
		access:          cfg.RBAC,
	}, nil
}

var (
	// objectID names the Core as an access control object.
	objectID = resource.ID{Type: resource.TypeBuiltin, Key: "core"}
	// backupID names the backups of the Core as an access control object.
	backupID = resource.ID{
		Type: resource.TypeBuiltin, Key: core.BackupResourceKey,
	}
)

// RenameRequest is a request to name the Core.
type RenameRequest struct {
	// Name is the new name of the Core. The connectivity check shows it before a login,
	// so it must hold no secret.
	Name string `json:"name"`
}

// Rename gives the Core a name, in place of any that it holds. It needs update on the
// Core, and returns a validation error for a name that is empty or too long.
func (s *Service) Rename(
	ctx context.Context,
	tx gorp.Tx,
	req RenameRequest,
) (struct{}, error) {
	if err := s.access.NewEnforcer(tx).Enforce(ctx, access.Request{
		Subject: auth.GetSubject(ctx),
		Action:  access.ActionUpdate,
		Objects: []resource.ID{objectID},
	}); err != nil {
		return struct{}{}, err
	}
	return struct{}{}, s.internal.NewWriter(tx).Rename(ctx, req.Name)
}

// BackupResponse is a new backup of the Core. Write makes it.
type BackupResponse struct{ internal *core.Service }

// Write makes the backup and writes it to w as a tar archive. An error before the first
// byte means that the Core could not make the backup. After an error, the archive in w
// is not complete.
func (r BackupResponse) Write(ctx context.Context, w io.Writer) error {
	return r.internal.WriteBackup(ctx, w)
}

// Backup returns a new backup of the metadata of the Core. It needs create on the
// backups, not retrieve, because the backup holds every password hash and encrypted
// secret of the Core. It refuses a session that a scope narrows, since no scope lets a
// session read credentials.
func (s *Service) Backup(ctx context.Context, _ struct{}) (BackupResponse, error) {
	subject := auth.GetSubject(ctx)
	if subject.Scope() != nil {
		return BackupResponse{}, errors.Wrapf(
			access.ErrDenied,
			"%s cannot back up the Core",
			subject,
		)
	}
	if err := s.db.WithSnapshot(ctx, func(snap gorp.Snapshot) error {
		return s.access.NewEnforcer(snap).Enforce(ctx, access.Request{
			Subject: subject,
			Action:  access.ActionCreate,
			Objects: []resource.ID{backupID},
		})
	}); err != nil {
		return BackupResponse{}, err
	}
	s.L.Info("accepted a request to back up the Core", zap.Stringer("subject", subject))
	return BackupResponse{internal: s.internal}, nil
}
