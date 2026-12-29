// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package backup keeps the newest backups of linked Cores on this Core. A link backup
// task downloads each one, and the backups outlive the task and its link.
package backup

import (
	"context"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/link/backup/versions"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	"github.com/synnaxlabs/synnax/pkg/storage"
	xconfig "github.com/synnaxlabs/x/config"
	xio "github.com/synnaxlabs/x/io"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/service"
	"github.com/synnaxlabs/x/validate"
)

// taskType is the type of a task that keeps the backups of a linked Core.
const taskType = "link_backup"

// ServiceConfig is the configuration for opening a Service.
type ServiceConfig struct {
	// DB is the database that the config records are stored in.
	//
	// [REQUIRED]
	DB *gorp.DB
	// Storage holds the files of the backups in its storage directory.
	//
	// [REQUIRED]
	Storage *storage.Layer
	// Instrumentation is used for logging, tracing, and metrics.
	//
	// [OPTIONAL]
	alamos.Instrumentation
}

var _ xconfig.Config[ServiceConfig] = ServiceConfig{}

// Override implements xconfig.Config.
func (c ServiceConfig) Override(other ServiceConfig) ServiceConfig {
	c.DB = override.Nil(c.DB, other.DB)
	c.Storage = override.Nil(c.Storage, other.Storage)
	c.Instrumentation = override.Zero(c.Instrumentation, other.Instrumentation)
	return c
}

// Validate implements xconfig.Config.
func (c ServiceConfig) Validate() error {
	v := validate.New()
	v.NotNil("db", c.DB)
	v.NotNil("storage", c.Storage)
	return v.Error()
}

// Service holds the backups of linked Cores, and the configs of the tasks that make
// them. It is safe for concurrent use.
type Service struct {
	cfg ServiceConfig
	// Task stores the config records of link backup tasks.
	Task   *config.Service[TaskConfig, *TaskConfig]
	files  xfs.FS
	closer xio.MultiCloser
}

// OpenService opens a Service. The caller must close it.
func OpenService(ctx context.Context, cfgs ...ServiceConfig) (s *Service, err error) {
	cfg, err := xconfig.New(ServiceConfig{}, cfgs...)
	if err != nil {
		return nil, err
	}
	s = &Service{cfg: cfg}
	cleanup, ok := service.NewOpener(ctx, &s.closer)
	defer func() { err = cleanup(err) }()
	if s.files, err = cfg.Storage.Folder(dirname); !ok(err, nil) {
		return nil, err
	}
	if s.Task, err = config.OpenService(
		ctx, config.ServiceConfig[TaskConfig, *TaskConfig]{
			DB:              cfg.DB,
			Instrumentation: cfg.Instrumentation,
			Type:            taskType,
			Ladder:          versions.TaskConfigLadder,
			References:      taskConfigReferences(),
			SetEntryKey:     (*TaskConfig).SetKey,
			PatchEntry:      (*TaskConfig).Patch,
			HashEntry:       (*TaskConfig).HashContent,
			ValidateEntry:   (*TaskConfig).Validate,
		},
	); !ok(err, s.Task) {
		return nil, err
	}
	return s, nil
}

// Close closes the Service. Stop its tasks first.
func (s *Service) Close() error { return s.closer.Close() }

// Stores returns the config stores that the Service owns, for registry assembly.
func (s *Service) Stores() []config.Store { return []config.Store{s.Task} }
