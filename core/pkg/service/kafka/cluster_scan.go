// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package kafka

import (
	"context"
	"net"
	"strconv"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	"github.com/synnaxlabs/synnax/pkg/service/driver"
	"github.com/synnaxlabs/synnax/pkg/service/kafka/cluster"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/service/tls"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	"github.com/twmb/franz-go/pkg/sasl"
	"github.com/twmb/franz-go/pkg/sasl/plain"
	"github.com/twmb/franz-go/pkg/sasl/scram"
)

// defaultBrokerPort is the port of a broker with no port.
const defaultBrokerPort = 9092

// clusterConnection returns the connection to c, with the password and certificates
// that the Core's rack reads in snap.
func clusterConnection(
	ctx context.Context,
	snap gorp.Snapshot,
	secrets *secret.Service,
	certs *certificate.Service,
	c cluster.Cluster,
) (connection, error) {
	var conn connection
	for _, b := range c.Brokers {
		port := uint16(defaultBrokerPort)
		if b.Port != nil {
			port = *b.Port
		}
		conn.brokers = append(
			conn.brokers,
			net.JoinHostPort(b.Host, strconv.Itoa(int(port))),
		)
	}
	switch t := c.Transport.Variant.(type) {
	case cluster.PlaintextTransport:
	case cluster.TLSTransport:
		var err error
		if conn.tls, err = tls.ClientConfig(ctx, snap, certs, t.TLS); err != nil {
			return connection{}, err
		}
	default:
		return connection{}, errors.Newf("unknown transport %T", t)
	}
	var (
		creds     cluster.Credentials
		mechanism func(user, pass string) sasl.Mechanism
	)
	switch a := c.Auth.Variant.(type) {
	case cluster.NoneAuth:
		return conn, nil
	case cluster.PlainAuth:
		creds = a.Credentials
		mechanism = func(user, pass string) sasl.Mechanism {
			return plain.Auth{User: user, Pass: pass}.AsMechanism()
		}
	case cluster.ScramSha256Auth:
		creds = a.Credentials
		mechanism = func(user, pass string) sasl.Mechanism {
			return scram.Auth{User: user, Pass: pass}.AsSha256Mechanism()
		}
	case cluster.ScramSha512Auth:
		creds = a.Credentials
		mechanism = func(user, pass string) sasl.Mechanism {
			return scram.Auth{User: user, Pass: pass}.AsSha512Mechanism()
		}
	default:
		return connection{}, errors.Newf("unknown SASL mechanism %T", a)
	}
	values, err := secrets.Reveal(ctx, snap, creds.Password)
	if err != nil {
		return connection{}, err
	}
	conn.sasl = mechanism(creds.Username, string(values[creds.Password]))
	return conn, nil
}

// clusterResources returns the Kafka clusters on rackKey, for a scan task to check.
func clusterResources(
	clusters *cluster.Service,
	rackKey rack.Key,
) driver.Resources[cluster.Key, cluster.Cluster, cluster.StatusDetails] {
	return driver.Resources[cluster.Key, cluster.Cluster, cluster.StatusDetails]{
		Observe: clusters.Observe(),
		Retrieve: func(
			ctx context.Context,
			snap gorp.Snapshot,
		) ([]cluster.Cluster, error) {
			var found []cluster.Cluster
			err := clusters.NewRetrieve().
				Where(cluster.MatchRacks(rackKey)).
				Entries(&found).
				Exec(ctx, snap)
			return found, err
		},
		Owns: func(c cluster.Cluster) bool { return c.Rack == rackKey },
		Name: func(c cluster.Cluster) string { return c.Name },
		Details: func(c cluster.Cluster, connected bool) cluster.StatusDetails {
			return cluster.StatusDetails{
				Rack:      c.Rack,
				Cluster:   c.Key,
				Connected: connected,
			}
		},
		Connected: func(d cluster.StatusDetails) bool { return d.Connected },
	}
}

// clusterScanner pings typed Kafka clusters.
type clusterScanner struct{ cfg FactoryConfig }

var _ driver.Scanner[cluster.Cluster] = clusterScanner{}

// Check implements driver.Scanner.
func (s clusterScanner) Check(ctx context.Context, c cluster.Cluster) error {
	var conn connection
	if err := s.cfg.DB.WithSnapshot(ctx, func(snap gorp.Snapshot) (err error) {
		conn, err = clusterConnection(ctx, snap, s.cfg.Secret, s.cfg.Certificate, c)
		return err
	}); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, s.cfg.PingTimeout.Duration())
	defer cancel()
	return ping(ctx, conn)
}

// Exec implements driver.Scanner. The scan task of typed clusters answers no commands
// yet.
func (clusterScanner) Exec(context.Context, task.Command) (msgpack.EncodedJSON, error) {
	return nil, driver.ErrUnsupportedCommand
}
