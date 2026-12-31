// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package mqtt

import (
	"context"
	"uuid"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/mqtt/broker"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	xtls "github.com/synnaxlabs/synnax/pkg/service/tls"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/validate"
)

// testConnectionArgs are the arguments of a test_connection command.
type testConnectionArgs struct {
	// Broker is the broker to test. It need not be stored yet, but its certificates
	// must be.
	Broker broker.Broker `json:"broker"`
}

// testConnection connects to the broker of cmd and logs in, with the password and the
// client certificate that the grant of cmd holds. A broker drops the older of two
// sessions with one client ID, so when a running task holds the ID, the test ends
// before
// the login.
func (s *scanner) testConnection(ctx context.Context, cmd task.Command) error {
	var args testConnectionArgs
	secrets := s.brokers.secrets
	granted, err := secrets.UnmarshalArgs(ctx, s.rack.ResourceID(), cmd, &args)
	if err != nil {
		return err
	}
	b := args.Broker
	if err := validateConnection(b); err != nil {
		return settingsFailure(err)
	}
	var cfg clientConfig
	err = s.brokers.db.WithSnapshot(ctx, func(snap gorp.Snapshot) (err error) {
		if t, ok := b.Transport.Variant.(xtls.TLSTransport); ok {
			if err := xtls.CheckGranted(
				ctx, snap, s.brokers.certs, t.TLS, granted,
			); err != nil {
				return err
			}
		}
		cfg, err = s.brokers.clientConfig(ctx, snap, b, granted.Lookup)
		return err
	})
	if errors.Is(err, validate.ErrValidation) || errors.Is(err, query.ErrNotFound) {
		return settingsFailure(err)
	}
	if err != nil {
		return err
	}
	// A test is never the host application, so it sets no STATE last will.
	cfg.hostID = ""
	if b.ClientID == nil {
		cfg.clientID = deriveClientID(uuid.New().String())
	} else if s.pool.holds(b.Key, cfg) {
		return dialBroker(ctx, cfg, s.operationTimeout)
	}
	return s.probe(ctx, cfg)
}

// validateConnection validates the fields of b that a connection uses.
func validateConnection(b broker.Broker) error {
	v := validate.New()
	v.Exec(
		func() error { return validate.PathedError(b.Address.Validate(), "address") },
	)
	v.Exec(func() error {
		return validate.PathedError(b.Transport.Validate(), "transport")
	})
	v.Exec(func() error { return validate.PathedError(b.Auth.Validate(), "auth") })
	return v.Error()
}
