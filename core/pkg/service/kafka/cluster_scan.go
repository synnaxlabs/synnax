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
	"slices"
	"strconv"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	"github.com/synnaxlabs/synnax/pkg/service/driver"
	"github.com/synnaxlabs/synnax/pkg/service/kafka/cluster"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/synnax/pkg/service/secret/grant"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/service/tls"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/validate"
	"github.com/twmb/franz-go/pkg/sasl"
	"github.com/twmb/franz-go/pkg/sasl/plain"
	"github.com/twmb/franz-go/pkg/sasl/scram"
)

// defaultBrokerPort is the port of a broker with no port.
const defaultBrokerPort = 9092

// passwords returns the value of the password secret with a key.
type passwords func(secret.Key) ([]byte, error)

// clusterConnection returns the connection to c, with the password from passwords and
// the certificates that the Core's rack reads in snap.
func clusterConnection(
	ctx context.Context,
	snap gorp.Snapshot,
	certs *certificate.Service,
	password passwords,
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
	value, err := password(creds.Password)
	if err != nil {
		return connection{}, err
	}
	conn.sasl = mechanism(creds.Username, string(value))
	return conn, nil
}

// revealed returns the passwords that the Core's rack reads in snap.
func revealed(
	ctx context.Context,
	snap gorp.Snapshot,
	secrets *secret.Service,
) passwords {
	return func(key secret.Key) ([]byte, error) {
		values, err := secrets.Reveal(ctx, snap, key)
		return values[key], err
	}
}

// granted returns the passwords in values, which g holds. A password that g does not
// name is access.ErrDenied, as is every password when there is no grant. A password
// that g names with no value, such as a file of another rack, is a validation error.
func granted(g grant.Grant, values map[secret.Key][]byte) passwords {
	return func(key secret.Key) ([]byte, error) {
		if !slices.Contains(g.Secrets, key) {
			return nil, errors.Wrapf(
				access.ErrDenied,
				"grant does not hold password %s",
				key,
			)
		}
		value, ok := values[key]
		if !ok {
			return nil, errors.Wrapf(
				validate.ErrValidation,
				"the Core cannot read password %s",
				key,
			)
		}
		return value, nil
	}
}

// checkClientCertificate returns access.ErrDenied when g does not grant the client
// certificate of c: the private key secret of a stored certificate, or the key file of
// a file certificate.
func checkClientCertificate(
	ctx context.Context,
	snap gorp.Snapshot,
	certs *certificate.Service,
	c cluster.Cluster,
	g grant.Grant,
) error {
	t, ok := c.Transport.Variant.(cluster.TLSTransport)
	if !ok || t.ClientCertificate == nil {
		return nil
	}
	key := *t.ClientCertificate
	var cert certificate.Certificate
	if err := certs.NewRetrieve().
		Where(certificate.MatchKeys(key)).
		Entry(&cert).
		Exec(ctx, snap); err != nil {
		if errors.Is(err, query.ErrNotFound) {
			return settingsFailure(err)
		}
		return err
	}
	switch v := cert.Variant.(type) {
	case certificate.StoredCertificate:
		if v.PrivateKey == nil || slices.Contains(g.Secrets, *v.PrivateKey) {
			return nil
		}
	case certificate.FileCertificate:
		if slices.Contains(g.Certificates, key) {
			return nil
		}
	}
	return errors.Wrapf(
		access.ErrDenied,
		"grant does not hold client certificate %s",
		key,
	)
}

// validateClusterConnection validates the fields of c that a connection uses.
func validateClusterConnection(c cluster.Cluster) error {
	v := validate.New("cluster")
	v.NotEmptySlice("brokers", c.Brokers)
	for i := range c.Brokers {
		v.Exec(func() error {
			return validate.PathedError(
				c.Brokers[i].Validate(),
				"brokers",
				strconv.Itoa(i),
			)
		})
	}
	v.Exec(
		func() error {
			return validate.PathedError(c.Transport.Validate(), "transport")
		},
	)
	v.Exec(func() error { return validate.PathedError(c.Auth.Validate(), "auth") })
	return v.Error()
}

// clusterResources returns the Kafka clusters on rackKey, for a scan task to check.
func clusterResources(
	clusters *cluster.Service,
	rackKey rack.Key,
) driver.Resources[cluster.Key, cluster.Cluster, *cluster.Cluster, cluster.StatusDetails] {
	return driver.Resources[cluster.Key, cluster.Cluster, *cluster.Cluster, cluster.StatusDetails]{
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

// clusterTestConnectionArgs are the arguments of a test_connection command for a typed
// cluster.
type clusterTestConnectionArgs struct {
	// Grant is the grant that holds the command to run, and the password and client
	// certificate of its cluster. A cluster with either needs one.
	Grant *grant.Key `json:"grant,omitempty"`
	// Cluster is the cluster to test when there is no grant. It need not be stored
	// yet, but its certificates must be.
	Cluster cluster.Cluster `json:"cluster"`
}

// clusterBrowseArgs are the arguments of a browse command for a typed cluster.
type clusterBrowseArgs struct {
	// Cluster is the key of the cluster to browse.
	Cluster cluster.Key `json:"cluster"`
}

// clusterSampleArgs are the arguments of a sample command for a typed cluster.
type clusterSampleArgs struct {
	// Cluster is the key of the cluster to read.
	Cluster       cluster.Key `json:"cluster"`
	sampleOptions `json:",inline"`
}

// clusterScanner pings typed Kafka clusters and answers the commands of the scan task.
type clusterScanner struct {
	cfg FactoryConfig
	// rack is the rack of the scan task, which redeems the grants of its commands.
	rack rack.Key
}

var _ driver.Scanner[cluster.Cluster] = clusterScanner{}

// Check implements driver.Scanner.
func (s clusterScanner) Check(ctx context.Context, c cluster.Cluster) error {
	var conn connection
	if err := s.cfg.DB.WithSnapshot(ctx, func(snap gorp.Snapshot) (err error) {
		conn, err = clusterConnection(
			ctx,
			snap,
			s.cfg.Certificate,
			revealed(ctx, snap, s.cfg.Secret),
			c,
		)
		return err
	}); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, s.cfg.PingTimeout.Duration())
	defer cancel()
	return ping(ctx, conn)
}

// Exec implements driver.Scanner.
func (s clusterScanner) Exec(
	ctx context.Context,
	cmd task.Command,
) (msgpack.EncodedJSON, error) {
	switch cmd.Type {
	case testConnectionCommand:
		return nil, s.testConnection(ctx, cmd)
	case browseCommand:
		var args clusterBrowseArgs
		if err := unmarshalArgs(cmd, &args); err != nil {
			return nil, err
		}
		conn, err := s.connection(
			ctx,
			s.stored(ctx, args.Cluster),
			s.storedPasswords(ctx),
		)
		if err != nil {
			return nil, err
		}
		return browse(ctx, conn)
	case sampleCommand:
		var args clusterSampleArgs
		if err := unmarshalArgs(cmd, &args); err != nil {
			return nil, err
		}
		conn, err := s.connection(
			ctx,
			s.stored(ctx, args.Cluster),
			s.storedPasswords(ctx),
		)
		if err != nil {
			return nil, err
		}
		return sample(ctx, conn, args.sampleOptions)
	}
	return nil, driver.ErrUnsupportedCommand
}

// testConnection tests the cluster of cmd, or the cluster of the command that the grant
// of cmd holds, with the password and client certificate that the grant holds.
func (s clusterScanner) testConnection(ctx context.Context, cmd task.Command) error {
	var args clusterTestConnectionArgs
	if err := unmarshalArgs(cmd, &args); err != nil {
		return err
	}
	var (
		values map[secret.Key][]byte
		g      grant.Grant
	)
	if args.Grant != nil {
		var err error
		g, values, err = s.cfg.Secret.Resolve(
			ctx,
			s.rack.ResourceID(),
			cmd.Task,
			*args.Grant,
		)
		if err != nil {
			return err
		}
		args = clusterTestConnectionArgs{}
		if err = g.Command.Args.Unmarshal(&args); err != nil {
			return errors.Wrapf(validate.ErrValidation, "invalid grant: %s", err)
		}
	}
	if err := validateClusterConnection(args.Cluster); err != nil {
		return settingsFailure(err)
	}
	if err := s.cfg.DB.WithSnapshot(ctx, func(snap gorp.Snapshot) error {
		return checkClientCertificate(ctx, snap, s.cfg.Certificate, args.Cluster, g)
	}); err != nil {
		return err
	}
	conn, err := s.connection(
		ctx,
		func(gorp.Snapshot) (cluster.Cluster, error) { return args.Cluster, nil },
		func(gorp.Snapshot) passwords { return granted(g, values) },
	)
	if err != nil {
		return err
	}
	return testConnection(ctx, conn)
}

// stored returns a function that retrieves the cluster with key from a snapshot. A
// cluster on a different rack from the task is not found.
func (s clusterScanner) stored(
	ctx context.Context,
	key cluster.Key,
) func(gorp.Snapshot) (cluster.Cluster, error) {
	return func(snap gorp.Snapshot) (cluster.Cluster, error) {
		var c cluster.Cluster
		err := s.cfg.Clusters.NewRetrieve().
			Where(cluster.And(cluster.MatchKeys(key), cluster.MatchRacks(s.rack))).
			Entry(&c).
			Exec(ctx, snap)
		return c, err
	}
}

// storedPasswords returns the passwords that the Core's rack reads in a snapshot.
func (s clusterScanner) storedPasswords(
	ctx context.Context,
) func(gorp.Snapshot) passwords {
	return func(snap gorp.Snapshot) passwords {
		return revealed(ctx, snap, s.cfg.Secret)
	}
}

// connection returns the connection to the cluster that get returns, with the
// passwords that password returns, in one snapshot. It returns a driver.Failure when
// the cluster holds settings that cannot open a client, such as a missing secret or a
// certificate file of another rack.
func (s clusterScanner) connection(
	ctx context.Context,
	get func(gorp.Snapshot) (cluster.Cluster, error),
	password func(gorp.Snapshot) passwords,
) (probeConnection, error) {
	var conn connection
	err := s.cfg.DB.WithSnapshot(ctx, func(snap gorp.Snapshot) error {
		c, err := get(snap)
		if err != nil {
			return err
		}
		conn, err = clusterConnection(ctx, snap, s.cfg.Certificate, password(snap), c)
		if errors.Is(err, validate.ErrValidation) || errors.Is(err, query.ErrNotFound) {
			return settingsFailure(err)
		}
		return err
	})
	if err != nil {
		return probeConnection{}, err
	}
	return s.cfg.probing(conn), nil
}
