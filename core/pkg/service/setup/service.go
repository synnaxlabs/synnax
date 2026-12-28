// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package setup finds what a person must still do before the first login: the Core made
// the password of the root user itself, and nobody set another one yet.
package setup

import (
	"context"
	"os"
	"path/filepath"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/installation"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/synnax/pkg/service/auth/password"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
)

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
	// PasswordFile is the file that got the password that the Core made.
	//
	// [OPTIONAL] - Required with a Username.
	PasswordFile string
}

var _ config.Config[ServiceConfig] = ServiceConfig{}

// Override implements config.Config.
func (c ServiceConfig) Override(other ServiceConfig) ServiceConfig {
	c.Instrumentation = override.Zero(c.Instrumentation, other.Instrumentation)
	c.Password = override.Nil(c.Password, other.Password)
	c.Username = override.String(c.Username, other.Username)
	c.PasswordFile = override.String(c.PasswordFile, other.PasswordFile)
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
	return v.Error()
}

// Service finds whether the first setup is left. It is safe for concurrent use.
type Service struct{ cfg ServiceConfig }

// NewService creates a Service from the given configurations.
func NewService(cfgs ...ServiceConfig) (*Service, error) {
	cfg, err := config.New(ServiceConfig{}, cfgs...)
	if err != nil {
		return nil, err
	}
	return &Service{cfg: cfg}, nil
}

// Watch calls report with the setup when it is left, and with nil once it is done. It
// returns when nothing is left, or when ctx ends. Watch tries the password in the file
// only at the start and after a change of a password, because each try costs a hash.
func (s *Service) Watch(ctx context.Context, report func(*installation.Setup)) error {
	if s.cfg.Username == "" {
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
	reported := false
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-changed:
		}
		left, err := s.left(ctx)
		switch {
		case ctx.Err() != nil:
			return nil
		case errors.Is(err, auth.ErrBusy):
			// The password service already waited for a free slot.
			signal()
		case err != nil:
			s.cfg.L.Warn("failed to find if the first setup is left", zap.Error(err))
		case !left:
			if reported {
				report(nil)
			}
			return nil
		case !reported:
			reported = true
			report(&installation.Setup{Username: s.cfg.Username})
		}
	}
}

// left reports whether the password in the file logs in.
func (s *Service) left(ctx context.Context) (bool, error) {
	made, err := os.ReadFile(filepath.Clean(s.cfg.PasswordFile))
	if errors.Is(err, os.ErrNotExist) || (err == nil && len(made) == 0) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	_, err = s.cfg.Password.Authenticate(ctx, auth.Proof{
		Variant: auth.PasswordProof{Credentials: auth.Credentials{
			Username: s.cfg.Username,
			Password: string(made),
		}},
	})
	if errors.Is(err, auth.ErrInvalidCredentials) {
		return false, nil
	}
	return err == nil, err
}
