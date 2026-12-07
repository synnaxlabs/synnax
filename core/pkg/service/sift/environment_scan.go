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
	"net"
	"strconv"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/driver"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/sift/environment"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/service/tls"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
)

// defaultPort is the port of an environment address with no port.
const defaultPort = 443

// environmentConnection returns the connection to the Sift API of e, with the API key
// and certificates that the Core's rack reads in snap.
func environmentConnection(
	ctx context.Context,
	snap gorp.Snapshot,
	cfg FactoryConfig,
	e environment.Environment,
) (connection, error) {
	c := connection{addr: address(e)}
	switch t := e.Transport.Variant.(type) {
	case environment.PlaintextTransport:
		c.creds = insecure.NewCredentials()
	case environment.TLSTransport:
		tlsCfg, err := tls.ClientConfig(ctx, snap, cfg.Certificate, t.TLS)
		if err != nil {
			return connection{}, err
		}
		c.creds = credentials.NewTLS(tlsCfg)
	default:
		return connection{}, errors.Newf("unknown transport %T", t)
	}
	values, err := cfg.Secret.Reveal(ctx, snap, e.APIKey)
	if err != nil {
		return connection{}, err
	}
	c.apiKey = string(values[e.APIKey])
	return c, nil
}

// address returns the host and port of the Sift API of e.
func address(e environment.Environment) string {
	port := uint16(defaultPort)
	if e.Address.Port != nil {
		port = *e.Address.Port
	}
	return net.JoinHostPort(e.Address.Host, strconv.Itoa(int(port)))
}

// environmentResources returns the Sift environments on rackKey, for a scan task to
// check.
func environmentResources(
	environments *environment.Service,
	rackKey rack.Key,
) driver.Resources[environment.Key, environment.Environment, environment.StatusDetails] {
	return driver.Resources[
		environment.Key,
		environment.Environment,
		environment.StatusDetails,
	]{
		Observe: environments.Observe(),
		Retrieve: func(
			ctx context.Context,
			snap gorp.Snapshot,
		) ([]environment.Environment, error) {
			var found []environment.Environment
			err := environments.NewRetrieve().
				Where(environment.MatchRacks(rackKey)).
				Entries(&found).
				Exec(ctx, snap)
			return found, err
		},
		Owns: func(e environment.Environment) bool { return e.Rack == rackKey },
		Name: func(e environment.Environment) string { return e.Name },
		Details: func(
			e environment.Environment,
			connected bool,
		) environment.StatusDetails {
			return environment.StatusDetails{
				Rack:        e.Rack,
				Environment: e.Key,
				Connected:   connected,
			}
		},
		Connected: func(d environment.StatusDetails) bool { return d.Connected },
	}
}

// environmentScanner pings typed Sift environments.
type environmentScanner struct{ cfg FactoryConfig }

var _ driver.Scanner[environment.Environment] = environmentScanner{}

// Check implements driver.Scanner.
func (s environmentScanner) Check(
	ctx context.Context,
	e environment.Environment,
) error {
	var c connection
	if err := s.cfg.DB.WithSnapshot(ctx, func(snap gorp.Snapshot) (err error) {
		c, err = environmentConnection(ctx, snap, s.cfg, e)
		return err
	}); err != nil {
		return err
	}
	return withConnection(ctx, s.cfg, c, ping)
}

// Exec implements driver.Scanner. The scan task of typed environments answers no
// commands yet.
func (environmentScanner) Exec(
	context.Context,
	task.Command,
) (msgpack.EncodedJSON, error) {
	return nil, driver.ErrUnsupportedCommand
}
