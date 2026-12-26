// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package installation lets the administrators of a Core see and restart the service
// that runs it.
package installation

import (
	"context"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/auth"
	"github.com/synnaxlabs/synnax/pkg/installation"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/encoding/zip"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/validate"
)

// ServiceConfig is the configuration for the installation API service.
type ServiceConfig struct {
	// DB opens the snapshots that access checks read.
	//
	// [REQUIRED]
	DB *gorp.DB
	// RBAC checks the access of each request.
	//
	// [REQUIRED]
	RBAC *rbac.Service
	// Installation is the service that runs this Core.
	//
	// [OPTIONAL] - Nil for a Core that does not run as a service.
	Installation *installation.Service
}

var _ config.Config[ServiceConfig] = ServiceConfig{}

// Override implements config.Config.
func (c ServiceConfig) Override(other ServiceConfig) ServiceConfig {
	c.DB = override.Nil(c.DB, other.DB)
	c.RBAC = override.Nil(c.RBAC, other.RBAC)
	c.Installation = override.Nil(c.Installation, other.Installation)
	return c
}

// Validate implements config.Config.
func (c ServiceConfig) Validate() error {
	v := validate.New()
	v.NotNil("db", c.DB)
	v.NotNil("rbac", c.RBAC)
	return v.Error()
}

// Service serves the installation endpoints. Each needs the update action on the
// version of the Core.
type Service struct {
	db       *gorp.DB
	access   *rbac.Service
	internal *installation.Service
}

// NewService returns the Service for the given configurations.
func NewService(cfgs ...ServiceConfig) (*Service, error) {
	cfg, err := config.New(ServiceConfig{}, cfgs...)
	if err != nil {
		return nil, err
	}
	return &Service{db: cfg.DB, access: cfg.RBAC, internal: cfg.Installation}, nil
}

type (
	// RetrieveRequest is a request for the state of the service of the Core.
	RetrieveRequest struct{}
	// RetrieveResponse holds the state of the service of the Core.
	RetrieveResponse struct {
		// Installation is nil for a Core that does not run as a service.
		Installation *installation.Info `json:"installation"`
	}
	// RetrieveLogRequest is a request for the end of the log of the Core.
	RetrieveLogRequest struct{}
	// RetrieveLogResponse holds the end of the log of the Core.
	RetrieveLogResponse struct {
		// Entries are the entries of the log, oldest first.
		Entries []installation.LogEntry `json:"entries"`
	}
	// SupportFileRequest is a request for the support file of the Core.
	SupportFileRequest struct{}
	// SupportFileResponse holds the files of the support file.
	SupportFileResponse = zip.Files
	// RestartRequest is a request to restart the Core.
	RestartRequest struct{}
)

// logSize is how many bytes of the log RetrieveLog reads. That is about 1000 entries.
const logSize = 256 << 10

// errNoService is returned for a Core that does not run as a service.
var errNoService = errors.Wrap(query.ErrNotFound, "the Core does not run as a service")

// objectID names the version of the Core, which also controls the access to updates.
var objectID = resource.ID{Type: resource.TypeBuiltin, Key: "version"}

// Retrieve returns the state of the service of the Core.
func (s *Service) Retrieve(
	ctx context.Context,
	_ RetrieveRequest,
) (RetrieveResponse, error) {
	if err := s.enforceUpdate(ctx); err != nil || s.internal == nil {
		return RetrieveResponse{}, err
	}
	info, err := s.internal.Info()
	if err != nil {
		return RetrieveResponse{}, err
	}
	return RetrieveResponse{Installation: &info}, nil
}

// RetrieveLog returns the end of the log of the Core.
func (s *Service) RetrieveLog(
	ctx context.Context,
	_ RetrieveLogRequest,
) (RetrieveLogResponse, error) {
	if err := s.enforceService(ctx); err != nil {
		return RetrieveLogResponse{}, err
	}
	entries, err := s.internal.Log(logSize)
	return RetrieveLogResponse{Entries: entries}, err
}

// SupportFile returns the support file of the Core, which holds no secret of its config
// file.
func (s *Service) SupportFile(
	ctx context.Context,
	_ SupportFileRequest,
) (SupportFileResponse, error) {
	if err := s.enforceService(ctx); err != nil {
		return nil, err
	}
	return s.internal.SupportFile()
}

// Restart restarts the Core. It answers before the Core stops.
func (s *Service) Restart(
	ctx context.Context,
	_ RestartRequest,
) (struct{}, error) {
	if err := s.enforceService(ctx); err != nil {
		return struct{}{}, err
	}
	return struct{}{}, s.internal.Restart()
}

// enforceService returns an error for a user without access, and then for a Core that
// does not run as a service.
func (s *Service) enforceService(ctx context.Context) error {
	if err := s.enforceUpdate(ctx); err != nil {
		return err
	}
	if s.internal == nil {
		return errNoService
	}
	return nil
}

func (s *Service) enforceUpdate(ctx context.Context) error {
	return s.db.WithSnapshot(ctx, func(snap gorp.Snapshot) error {
		return s.access.NewEnforcer(snap).Enforce(ctx, access.Request{
			Subject: auth.GetSubject(ctx),
			Action:  access.ActionUpdate,
			Objects: []resource.ID{objectID},
		})
	})
}
