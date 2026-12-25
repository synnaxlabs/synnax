// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package installation lets the administrators of a Core see, restart, and update the
// service that runs it.
package installation

import (
	"context"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/freighter"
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
	"go.uber.org/zap"
)

// ServiceConfig is the configuration for the installation API service.
type ServiceConfig struct {
	// Instrumentation logs each request to update the Core.
	//
	// [OPTIONAL] - Defaults to noop instrumentation.
	alamos.Instrumentation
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
	c.Instrumentation = override.Zero(c.Instrumentation, other.Instrumentation)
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
	alamos.Instrumentation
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
	return &Service{
		Instrumentation: cfg.Instrumentation,
		db:              cfg.DB,
		access:          cfg.RBAC,
		internal:        cfg.Installation,
	}, nil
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
	// UpdateRequest is a request to update the Core.
	UpdateRequest struct {
		// Version is the version of the new Core, such as 0.64.0.
		Version string `json:"version"`
		// WhenIdle is whether the update waits until nothing records.
		WhenIdle bool `json:"when_idle"`
	}
	// ResumeUpdateRequest is a request to install the update that waits now.
	ResumeUpdateRequest struct{}
	// CancelUpdateRequest is a request to remove the update that waits.
	CancelUpdateRequest struct{}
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
	info, err := s.internal.Info(isEncrypted(ctx))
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

// Update starts the update of the Core to a version, and answers once the update shows.
// It refuses as installation.Service.Update does.
func (s *Service) Update(ctx context.Context, req UpdateRequest) (struct{}, error) {
	err := s.enforceService(ctx)
	if err == nil {
		err = s.internal.Update(ctx, req.Version, installation.UpdateOptions{
			WhenIdle:  req.WhenIdle,
			Encrypted: isEncrypted(ctx),
		})
	}
	s.logUpdate(
		ctx,
		"update the Core",
		err,
		zap.String("version", req.Version[:min(len(req.Version), maxLogged)]),
		zap.Bool("when_idle", req.WhenIdle),
	)
	return struct{}{}, err
}

// ResumeUpdate installs the update that waits now, and answers before the Core stops.
func (s *Service) ResumeUpdate(
	ctx context.Context,
	_ ResumeUpdateRequest,
) (struct{}, error) {
	err := s.enforceService(ctx)
	if err == nil {
		err = s.internal.ResumeUpdate(ctx, isEncrypted(ctx))
	}
	s.logUpdate(ctx, "install the update that waits", err)
	return struct{}{}, err
}

// CancelUpdate removes the update that waits.
func (s *Service) CancelUpdate(
	ctx context.Context,
	_ CancelUpdateRequest,
) (struct{}, error) {
	err := s.enforceService(ctx)
	if err == nil {
		err = s.internal.CancelUpdate(ctx, isEncrypted(ctx))
	}
	s.logUpdate(ctx, "cancel the update that waits", err)
	return struct{}{}, err
}

// maxLogged is how many bytes of a version go to the log, because a client can send any
// text.
const maxLogged = 64

// logUpdate logs who asked the Core to do what, and err when the Core did not do it or
// cannot tell.
func (s *Service) logUpdate(
	ctx context.Context,
	do string,
	err error,
	fields ...zap.Field,
) {
	fields = append(fields, zap.Stringer("subject", auth.GetSubject(ctx)))
	if errors.Is(err, installation.ErrUnconfirmed) {
		s.L.Warn(
			"accepted a request to "+do+", but did not see the update begin",
			append(fields, zap.Error(err))...,
		)
		return
	}
	if err != nil {
		s.L.Warn("refused a request to "+do, append(fields, zap.Error(err))...)
		return
	}
	s.L.Info("accepted a request to "+do, fields...)
}

// isEncrypted reports whether the connection of the client has TLS that ends at this
// Core. Only the transport sets that, so a header of a proxy does not count.
func isEncrypted(ctx context.Context) bool {
	return freighter.MDFromContext(ctx).Sec.TLS.Used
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
