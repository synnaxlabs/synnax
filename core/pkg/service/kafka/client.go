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
	"time"

	"github.com/twmb/franz-go/pkg/kgo"
	"github.com/twmb/franz-go/pkg/sasl"
)

// Make is the make of a legacy Kafka cluster device.
const Make = "kafka"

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
