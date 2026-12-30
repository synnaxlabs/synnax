// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package setup finds what a person must still do before the first login: the Core made
// the password of the root user itself, or got the shared one with the data of an older
// Core, and nobody set another one yet.
package setup

import (
	"context"
	"os"
	"path/filepath"
	"time"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/installation"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/synnax/pkg/service/auth/password"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
)

// SharedPassword is the password of the root user that every Core had before it made
// one.
const SharedPassword = "seldon"

// ServiceConfig is the configuration for creating a Service.
type ServiceConfig struct {
	// Instrumentation logs each check that fails.
	//
	// [OPTIONAL] - Defaults to noop instrumentation.
	alamos.Instrumentation
	// Password checks the password in PasswordFile.
	//
	// [REQUIRED]
	Password *password.Service
	// Username is the username of the root user. It is empty when a person cannot set
	// the password of the root user, which leaves nothing to set up.
	//
	// [OPTIONAL]
	Username string
	// PasswordFile is the file with the password that the Core made, or with the
	// SharedPassword. A person who keeps the shared one deletes the file.
	//
	// [OPTIONAL] - Required with a Username.
	PasswordFile string
	// Interval is the time between two looks for the file.
	//
	// [OPTIONAL] - Defaults to 1 second.
	Interval time.Duration
}

var _ config.Config[ServiceConfig] = ServiceConfig{}

// Override implements config.Config.
func (c ServiceConfig) Override(other ServiceConfig) ServiceConfig {
	c.Instrumentation = override.Zero(c.Instrumentation, other.Instrumentation)
	c.Password = override.Nil(c.Password, other.Password)
	c.Username = override.String(c.Username, other.Username)
	c.PasswordFile = override.String(c.PasswordFile, other.PasswordFile)
	c.Interval = override.Numeric(c.Interval, other.Interval)
	return c
}

// Validate implements config.Config.
func (c ServiceConfig) Validate() error {
	v := validate.New()
	v.NotNil("password", c.Password)
	v.Ternary(
		"password_file",
		c.Username != "" && c.PasswordFile == "",
		"required with a username",
	)
	v.Positive("interval", c.Interval)
	return v.Error()
}

// Service finds whether the first setup is left. It is safe for concurrent use.
type Service struct{ cfg ServiceConfig }

// NewService creates a Service from the given configurations.
func NewService(cfgs ...ServiceConfig) (*Service, error) {
	cfg, err := config.New(ServiceConfig{Interval: time.Second}, cfgs...)
	if err != nil {
		return nil, err
	}
	return &Service{cfg: cfg}, nil
}

// Watch calls report with the setup that is left, or with nil, and again when that
// changes. It returns when nothing is left, or when ctx ends. Watch tries the password
// in the file only at the start and after a change of a password, because each try
// costs a hash. It deletes a file with a SharedPassword that does not log in.
//
// Watch calls looked after each try, also after one that fails. The last report then
// still holds.
func (s *Service) Watch(
	ctx context.Context,
	report func(*installation.Setup),
	looked func(),
) error {
	if s.cfg.Username == "" {
		report(nil)
		return nil
	}
	changed := make(chan struct{}, 1)
	signal := func() {
		select {
		case changed <- struct{}{}:
		default:
		}
	}
	signal()
	disconnect := s.cfg.Password.Observe().OnChange(
		func(context.Context, gorp.TxReader[password.Key, *password.Password]) {
			signal()
		},
	)
	defer disconnect()
	ticker := time.NewTicker(s.cfg.Interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			// A person can keep the password, which changes no password.
			if _, err := os.Lstat(s.cfg.PasswordFile); !errors.Is(err, os.ErrNotExist) {
				continue
			}
		case <-changed:
		}
		left, err := s.left(ctx)
		if ctx.Err() != nil {
			return nil
		}
		if errors.Is(err, auth.ErrBusy) {
			// The password service already waited for a free slot.
			signal()
			continue
		}
		if err != nil {
			s.cfg.L.Warn("failed to find if the first setup is left", zap.Error(err))
			looked()
			continue
		}
		report(left)
		looked()
		if left == nil {
			return nil
		}
	}
}

// left returns the setup when the password in the file logs in.
func (s *Service) left(ctx context.Context) (*installation.Setup, error) {
	made, err := os.ReadFile(filepath.Clean(s.cfg.PasswordFile))
	if errors.Is(err, os.ErrNotExist) || (err == nil && len(made) == 0) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	_, err = s.cfg.Password.Authenticate(ctx, auth.Proof{
		Variant: auth.PasswordProof{Credentials: auth.Credentials{
			Username: s.cfg.Username,
			Password: string(made),
		}},
	})
	shared := string(made) == SharedPassword
	if errors.Is(err, auth.ErrInvalidCredentials) {
		if shared {
			// The file only asked the question, and would name a wrong password.
			return nil, xfs.RemoveFile(s.cfg.PasswordFile)
		}
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &installation.Setup{Username: s.cfg.Username, Shared: shared}, nil
}
