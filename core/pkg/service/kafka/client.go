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
	"crypto/tls"
	"crypto/x509"
	"slices"
	"time"

	"github.com/synnaxlabs/synnax/pkg/service/driver"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
	"github.com/twmb/franz-go/pkg/kgo"
	"github.com/twmb/franz-go/pkg/sasl"
	"github.com/twmb/franz-go/pkg/sasl/plain"
	"github.com/twmb/franz-go/pkg/sasl/scram"
)

// Make is the device make of a Kafka cluster.
const Make = "kafka"

// decodeProperties parses the connection properties of a Kafka cluster device. It
// returns an error wrapping validate.ErrValidation when dev is not a Kafka cluster, and
// a driver.Failure that says to edit the cluster settings when its properties cannot
// open a client.
func decodeProperties(dev device.Device) (Properties, error) {
	if dev.Make != Make {
		return Properties{}, errors.Wrapf(
			validate.ErrValidation, "device %s is not a Kafka cluster", dev.Key,
		)
	}
	var props Properties
	if err := dev.Properties.Unmarshal(&props); err != nil {
		return Properties{}, errors.Wrapf(
			err, "parsing properties of device %s", dev.Key,
		)
	}
	if err := validateProperties(props); err != nil {
		return Properties{}, err
	}
	return props, nil
}

// validateProperties returns a driver.Failure that says to edit the cluster settings
// when props cannot open a client.
func validateProperties(props Properties) error {
	v := validate.New("kafka.properties")
	v.Ternary("brokers", len(props.Brokers) == 0, "the cluster has no brokers")
	v.Ternary(
		"brokers",
		slices.Contains(props.Brokers, ""),
		"the cluster has a broker with no address",
	)
	if props.CaCertificate != "" {
		v.Ternary("ca_certificate", !props.Secure, "the CA certificate requires TLS")
		v.Ternary(
			"ca_certificate",
			caPool(props.CaCertificate) == nil,
			"the CA certificate holds no PEM-encoded certificate",
		)
	}
	if err := v.Error(); err != nil {
		// Each error names its subject, so the description drops its config path.
		return driver.Failure{
			Message:     "Invalid cluster settings",
			Description: task.Sentences(err) + " Edit the cluster settings.",
		}
	}
	return nil
}

// caPool parses a PEM-encoded certificate authority into a pool, returning nil when
// pem holds no certificate.
func caPool(pem string) *x509.CertPool {
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM([]byte(pem)) {
		return nil
	}
	return pool
}

// connection is how a client reaches a Kafka cluster.
type connection struct {
	// brokers are the addresses of the seed brokers.
	brokers []string
	// tls secures each broker connection, or is nil for plaintext.
	tls *tls.Config
	// sasl authenticates the client, or is nil when the cluster needs no
	// authentication.
	sasl sasl.Mechanism
}

// probeConnection is a connection that a connection test, a browse, or a sample uses.
type probeConnection struct {
	connection
	// stageTimeout bounds one stage of a connection test, and the reach and metadata
	// read of a browse or a sample.
	stageTimeout time.Duration
	// fetchTimeout bounds each fetch of the records of a browse or a sample.
	fetchTimeout time.Duration
}

// connectionOf returns the connection of props, which must pass validateProperties.
func connectionOf(props Properties) (connection, error) {
	conn := connection{brokers: props.Brokers}
	if props.Secure {
		conn.tls = &tls.Config{MinVersion: tls.VersionTLS12}
		if props.CaCertificate != "" {
			conn.tls.RootCAs = caPool(props.CaCertificate)
		}
	}
	switch v := props.Sasl.Variant.(type) {
	case nil, NoneSASL:
	case PlainSASL:
		conn.sasl = plain.Auth{User: v.Username, Pass: v.Password}.AsMechanism()
	case ScramSha256SASL:
		conn.sasl = scram.Auth{User: v.Username, Pass: v.Password}.AsSha256Mechanism()
	case ScramSha512SASL:
		conn.sasl = scram.Auth{User: v.Username, Pass: v.Password}.AsSha512Mechanism()
	default:
		return connection{}, errors.Newf("unknown SASL mechanism %T", v)
	}
	return conn, nil
}

// open opens a client to the cluster of c. extra are appended to the connection
// options, so a consumer or producer can add its own.
func (c connection) open(extra ...kgo.Opt) (*kgo.Client, error) {
	opts := []kgo.Opt{kgo.SeedBrokers(c.brokers...)}
	if c.tls != nil {
		opts = append(opts, kgo.DialTLSConfig(c.tls))
	}
	if c.sasl != nil {
		opts = append(opts, kgo.SASL(c.sasl))
	}
	return kgo.NewClient(append(opts, extra...)...)
}

// ping opens a client to the cluster of conn and checks that a broker answers before
// ctx ends.
func ping(ctx context.Context, conn connection) error {
	cl, err := conn.open()
	if err != nil {
		return err
	}
	defer cl.Close()
	return cl.Ping(ctx)
}
