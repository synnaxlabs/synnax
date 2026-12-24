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

	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/encoding/zip"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/validate"
)

// ServiceConfig is the configuration of a Service.
type ServiceConfig struct {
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
}

var _ config.Config[ServiceConfig] = ServiceConfig{}

// Override implements config.Config.
func (c ServiceConfig) Override(other ServiceConfig) ServiceConfig {
	c.Reporter = override.Nil(c.Reporter, other.Reporter)
	c.ConfigPath = override.String(c.ConfigPath, other.ConfigPath)
	c.LogPath = override.String(c.LogPath, other.LogPath)
	c.LogBuffer = override.Nil(c.LogBuffer, other.LogBuffer)
	c.Restart = override.Nil(c.Restart, other.Restart)
	c.Describe = override.Nil(c.Describe, other.Describe)
	return c
}

// Validate implements config.Config.
func (c ServiceConfig) Validate() error {
	v := validate.New()
	v.NotNil("reporter", c.Reporter)
	v.NotNil("log_buffer", c.LogBuffer)
	v.NotNil("restart", c.Restart)
	return v.Error()
}

// Service is the service that runs this Core, as the Core sees it. It reads what it
// returns at each call, and does no work between the calls. It is safe for concurrent
// use.
type Service struct{ cfg ServiceConfig }

// NewService returns the Service for the given configurations.
func NewService(cfgs ...ServiceConfig) (*Service, error) {
	cfg, err := config.New(ServiceConfig{LogBuffer: &LogBuffer{}}, cfgs...)
	if err != nil {
		return nil, err
	}
	return &Service{cfg: cfg}, nil
}

// Info returns the state of the Core, its newest backup, and its free disk space.
func (s *Service) Info() (Info, error) {
	info := Info{State: s.cfg.Reporter.State()}
	if info.State.Data == "" {
		return info, nil
	}
	backups, err := listBackups(info.State.Data)
	if err != nil {
		return Info{}, err
	}
	if len(backups) > 0 {
		info.LastBackup = &backups[len(backups)-1]
	}
	free, err := freeSpace(info.State.Data)
	if err != nil {
		return Info{}, err
	}
	info.FreeSpace = &free
	return info, nil
}

// Log returns the entries in the last limit bytes of the log, oldest first.
func (s *Service) Log(limit int) ([]LogEntry, error) {
	log, err := s.readLog(limit)
	return ParseLog(log), err
}

// SupportFile returns the support file of the Core, as the function SupportFile does.
func (s *Service) SupportFile() (zip.Files, error) {
	state := s.cfg.Reporter.State()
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
		return s.cfg.LogBuffer.Read(limit), nil
	}
	return ReadLog(s.cfg.LogPath, limit)
}
