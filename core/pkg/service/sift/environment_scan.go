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
	"slices"
	"strconv"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/driver"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/synnax/pkg/service/sift/environment"
	"github.com/synnaxlabs/synnax/pkg/service/tls"
	"github.com/synnaxlabs/x/errors"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
)

// defaultPort is the port of an environment address with no port.
const defaultPort = 443

// environmentConnection returns the connection to the Sift API of e, with the API key
// from lookup and the certificates that the Core's rack reads in snap. It returns an
// error when e has no API key.
func environmentConnection(
	ctx context.Context,
	snap gorp.Snapshot,
	cfg FactoryConfig,
	e environment.Environment,
	lookup secret.Lookup,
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
	if e.APIKey == nil {
		return connection{}, errors.Newf(
			"Sift environment %s has no API key. Set an API key on the environment, "+
				"then try again.",
			e.Name,
		)
	}
	key, err := lookup(*e.APIKey)
	if err != nil {
		return connection{}, err
	}
	c.apiKey = string(key)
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

// environmentResources returns the Sift environments on rackKey that have an API key,
// for a scan task to check. The environment writer sets the status of an environment
// with no API key.
func environmentResources(
	environments *environment.Service,
	rackKey rack.Key,
) driver.Resources[environment.Key, environment.Environment, *environment.Environment, environment.StatusDetails] {
	return driver.Resources[
		environment.Key,
		environment.Environment,
		*environment.Environment,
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
			return slices.DeleteFunc(found, func(e environment.Environment) bool {
				return e.APIKey == nil
			}), err
		},
		Owns: func(e environment.Environment) bool {
			return e.Rack == rackKey && e.APIKey != nil
		},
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
