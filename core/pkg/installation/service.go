// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package installation

import (
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/encoding/zip"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
)

// ServiceConfig is the configuration of a Service.
type ServiceConfig struct {
	// Instrumentation logs each detail that the Service cannot read.
	//
	// [OPTIONAL] - Defaults to noop instrumentation.
	alamos.Instrumentation
	// Reporter holds the state of the Core.
	//
	// [REQUIRED]
	Reporter *Reporter
	// ConfigPath is the path of the config file of the Core.
	//
	// [OPTIONAL] - Empty for a Core that has none.
	ConfigPath string
	// LogPath is the path of the log file of the Core.
	//
	// [OPTIONAL] - Empty for a Core that writes no log file.
	LogPath string
	// LogBuffer holds the end of the log of a Core that writes no log file.
	//
	// [OPTIONAL] - Defaults to an empty one.
	LogBuffer *LogBuffer
	// Restart makes the operating system restart the Core. It does not wait for the
	// Core to stop.
	//
	// [REQUIRED]
	Restart func() error
	// Describe returns the state of the service in the operating system, as text.
	//
	// [OPTIONAL] - Defaults to nil, which leaves that state out of a support file.
	Describe func() (string, error)
	// Updater changes the version of the Core. When it is nil, clients cannot update
	// the Core.
	//
	// [OPTIONAL] - Defaults to nil, for a Core that is not a Windows or macOS service.
	Updater *Updater
	// UpdateTimeout is how long an updater can take to begin. A client gives up on a
	// request after 60 seconds, so it must be shorter than that.
	//
	// [OPTIONAL] - Defaults to 45 seconds.
	UpdateTimeout time.Duration
}

var _ config.Config[ServiceConfig] = ServiceConfig{}

// Override implements config.Config.
func (c ServiceConfig) Override(other ServiceConfig) ServiceConfig {
	c.Instrumentation = override.Zero(c.Instrumentation, other.Instrumentation)
	c.Reporter = override.Nil(c.Reporter, other.Reporter)
	c.ConfigPath = override.String(c.ConfigPath, other.ConfigPath)
	c.LogPath = override.String(c.LogPath, other.LogPath)
	c.LogBuffer = override.Nil(c.LogBuffer, other.LogBuffer)
	c.Restart = override.Nil(c.Restart, other.Restart)
	c.Describe = override.Nil(c.Describe, other.Describe)
	c.Updater = override.Nil(c.Updater, other.Updater)
	c.UpdateTimeout = override.Numeric(c.UpdateTimeout, other.UpdateTimeout)
	return c
}

// Validate implements config.Config.
func (c ServiceConfig) Validate() error {
	v := validate.New()
	v.NotNil("reporter", c.Reporter)
	v.NotNil("log_buffer", c.LogBuffer)
	v.NotNil("restart", c.Restart)
	v.Positive("update_timeout", c.UpdateTimeout)
	if c.Updater != nil {
		v.NotNil("updater.check", c.Updater.Check)
		v.NotNil("updater.update", c.Updater.Update)
		v.NotNil("updater.resume", c.Updater.Resume)
		v.NotNil("updater.cancel", c.Updater.Cancel)
	}
	return v.Error()
}

// Service is the service that runs this Core, as the Core sees it. It reads what it
// returns at each call, and does no work between the calls. It is safe for concurrent
// use.
type Service struct {
	cfg ServiceConfig
	// updating lets in one request at a time that changes the version of the Core.
	updating sync.Mutex
	// unread is whether the last read of each detail failed. Only the first failure
	// logs.
	unread struct{ update, backups, refused, space atomic.Bool }
}

// NewService returns the Service for the given configurations.
func NewService(cfgs ...ServiceConfig) (*Service, error) {
	cfg, err := config.New(
		ServiceConfig{LogBuffer: &LogBuffer{}, UpdateTimeout: defaultUpdateTimeout},
		cfgs...,
	)
	if err != nil {
		return nil, err
	}
	return &Service{cfg: cfg}, nil
}

// Info returns the state of the Core, its newest backup, its free disk space, its
// update, the version that it refuses, and why a client cannot update it. encrypted is
// whether the connection of that client is encrypted up to this Core. Info leaves out a
// detail that it cannot read, and logs why.
func (s *Service) Info(encrypted bool) Info {
	info := Info{
		State:        s.cfg.Reporter.state(),
		Update:       s.shownUpdate(),
		UpdateBlocks: s.updateBlocks(encrypted),
	}
	if info.State.Data == "" {
		return info
	}
	backups, err := listBackups(info.State.Data)
	s.warn(&s.unread.backups, "failed to read the backups of the data", err)
	if len(backups) > 0 {
		info.LastBackup = &backups[len(backups)-1]
	}
	info.RefusedVersion, err = refusedVersion(info.State.Data)
	s.warn(&s.unread.refused, "failed to read the version that the Core refuses", err)
	free, err := freeSpace(info.State.Data)
	s.warn(&s.unread.space, "failed to read the free space of the disk", err)
	if err == nil {
		info.FreeSpace = &free
	}
	return info
}

// warn logs the first of several errors in a row. unread is whether the last one was
// not nil.
func (s *Service) warn(unread *atomic.Bool, message string, err error) {
	if !unread.Swap(err != nil) && err != nil {
		s.cfg.L.Warn(message, zap.Error(err))
	}
}

// Log returns the entries in the last limit bytes of the log, oldest first.
func (s *Service) Log(limit int) ([]LogEntry, error) {
	log, err := s.readLog(limit)
	return ParseLog(log), err
}

// SupportFile returns the support file of the Core, as the function SupportFile does.
func (s *Service) SupportFile() (zip.Files, error) {
	state := s.cfg.Reporter.state()
	cfg := SupportFileConfig{
		ConfigPath: s.cfg.ConfigPath,
		ReadLog:    s.readLog,
		StateDir:   s.cfg.Reporter.cfg.Dir,
		Data:       state.Data,
		Describe:   s.cfg.Describe,
	}
	if s.cfg.LogPath != "" {
		cfg.CrashLogPath = filepath.Join(filepath.Dir(s.cfg.LogPath), CrashLogFile)
	}
	return SupportFile(cfg)
}

// Restart restarts the Core. It returns before the Core stops.
func (s *Service) Restart() error { return s.cfg.Restart() }

func (s *Service) readLog(limit int) ([]byte, error) {
	if s.cfg.LogPath == "" {
		return s.cfg.LogBuffer.read(limit), nil
	}
	return ReadLog(s.cfg.LogPath, limit)
}
