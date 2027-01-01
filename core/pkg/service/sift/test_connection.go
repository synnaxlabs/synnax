// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package sift

import (
	"context"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/driver"
	"github.com/synnaxlabs/synnax/pkg/service/sift/environment"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/service/tls"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/validate"
)

// testConnectionArgs are the arguments of a test_connection command.
type testConnectionArgs struct {
	// Environment is the Sift environment to test. It need not be stored yet, but its
	// certificates must be.
	Environment environment.Environment `json:"environment"`
}

// testConnection pings the Sift API of the environment of cmd, with the API key and the
// client certificate that the grant of cmd holds.
func (s scanner) testConnection(ctx context.Context, cmd task.Command) error {
	var args testConnectionArgs
	granted, err := s.cfg.Secret.UnmarshalArgs(ctx, s.rack.ResourceID(), cmd, &args)
	if err != nil {
		return err
	}
	e := args.Environment
	if err := validateConnection(e); err != nil {
		return driver.SettingsFailure("environment", err)
	}
	var c connection
	err = s.cfg.DB.WithSnapshot(ctx, func(snap gorp.Snapshot) (err error) {
		if t, ok := e.Transport.Variant.(environment.TLSTransport); ok {
			if err := tls.CheckGranted(
				ctx, snap, s.cfg.Certificate, t.TLS, granted,
			); err != nil {
				return err
			}
		}
		c, err = environmentConnection(ctx, snap, s.cfg, e, granted.Lookup)
		return err
	})
	if errors.Is(err, validate.ErrValidation) || errors.Is(err, query.ErrNotFound) {
		return driver.SettingsFailure("environment", err)
	}
	if err != nil {
		return err
	}
	return withConnection(ctx, s.cfg, c, ping)
}

// validateConnection validates the fields of e that a connection uses.
func validateConnection(e environment.Environment) error {
	v := validate.New()
	v.Exec(
		func() error { return validate.PathedError(e.Address.Validate(), "address") },
	)
	v.Exec(func() error {
		return validate.PathedError(e.Transport.Validate(), "transport")
	})
	v.Ternary("api_key", e.APIKey == nil, "required")
	return v.Error()
}
