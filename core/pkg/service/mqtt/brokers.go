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
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json/v2"
	"net"
	"strconv"
	"time"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	"github.com/synnaxlabs/synnax/pkg/service/mqtt/broker"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	xtls "github.com/synnaxlabs/synnax/pkg/service/tls"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/validate"
)

const (
	defaultPort       = 1883
	defaultSecurePort = 8883
)

// clientConfig is what a client needs to connect to one broker.
type clientConfig struct {
	tls *tls.Config
	// tlsID identifies the TLS settings, because a tls.Config does not compare.
	tlsID string
	url   string
	// hostID is the Sparkplug B host application ID. Empty for a passive host.
	hostID    string
	clientID  string
	username  string
	password  string
	keepAlive time.Duration
}

// brokers reads the typed brokers that tasks connect to, with the secrets and
// certificates of their clients.
type brokers struct {
	db      *gorp.DB
	brokers *broker.Service
	secrets *secret.Service
	certs   *certificate.Service
}

// retrieve returns the broker with key from the latest snapshot.
func (b brokers) retrieve(ctx context.Context, key broker.Key) (broker.Broker, error) {
	var found broker.Broker
	err := b.db.WithSnapshot(ctx, func(snap gorp.Snapshot) error {
		return b.brokers.NewRetrieve().
			Where(broker.MatchKeys(key)).
			Entry(&found).
			Exec(ctx, snap)
	})
	return found, err
}

// onRack returns the broker that the field of a config or command names, which must be
// on rackKey. It returns a validation error at field when key is nil, names no broker,
// or names a broker on another rack.
func (b brokers) onRack(
	ctx context.Context,
	field string,
	key *broker.Key,
	rackKey rack.Key,
) (broker.Broker, error) {
	if key == nil {
		return broker.Broker{}, errors.Wrapf(
			validate.ErrValidation, "%s: a broker is required", field,
		)
	}
	found, err := b.retrieve(ctx, *key)
	if errors.Is(err, query.ErrNotFound) {
		return broker.Broker{}, errors.Wrapf(
			validate.ErrValidation, "%s: broker %s does not exist", field, *key,
		)
	}
	if err != nil {
		return broker.Broker{}, err
	}
	if found.Rack != rackKey {
		return broker.Broker{}, errors.Wrapf(
			validate.ErrValidation,
			"%s: broker %s is on another rack",
			field,
			found.Name,
		)
	}
	return found, nil
}

// config returns the config of the client of the broker with key.
func (b brokers) config(ctx context.Context, key broker.Key) (clientConfig, error) {
	var cfg clientConfig
	err := b.db.WithSnapshot(ctx, func(snap gorp.Snapshot) error {
		var found broker.Broker
		if err := b.brokers.NewRetrieve().
			Where(broker.MatchKeys(key)).
			Entry(&found).
			Exec(ctx, snap); err != nil {
			return err
		}
		var err error
		cfg, err = b.clientConfig(ctx, snap, found)
		return err
	})
	if err != nil {
		return clientConfig{}, err
	}
	return cfg, nil
}

// clientConfig returns the config of the client of br, with the password and the
// certificates that the Core's rack reads in snap.
func (b brokers) clientConfig(
	ctx context.Context,
	snap gorp.Snapshot,
	br broker.Broker,
) (clientConfig, error) {
	cfg := clientConfig{
		clientID:  deriveClientID(br.Key.String()),
		keepAlive: br.KeepAlive.Duration(),
	}
	if br.ClientID != nil {
		cfg.clientID = *br.ClientID
	}
	if p, ok := br.Sparkplug.Mode.Variant.(broker.PrimarySparkplugMode); ok {
		cfg.hostID = p.HostID
	}
	port, scheme := uint16(defaultPort), "tcp"
	switch t := br.Transport.Variant.(type) {
	case xtls.PlaintextTransport:
	case xtls.TLSTransport:
		port, scheme = defaultSecurePort, "ssl"
		id, err := json.Marshal(t.TLS)
		if err != nil {
			return clientConfig{}, err
		}
		cfg.tlsID = string(id)
		if cfg.tls, err = xtls.ClientConfig(ctx, snap, b.certs, t.TLS); err != nil {
			return clientConfig{}, err
		}
	default:
		return clientConfig{}, errors.Newf("unknown transport %T", t)
	}
	if br.Address.Port != nil {
		port = *br.Address.Port
	}
	cfg.url = scheme + "://" + net.JoinHostPort(
		br.Address.Host,
		strconv.Itoa(int(port)),
	)
	if a, ok := br.Auth.Variant.(broker.UsernameAuth); ok {
		cfg.username = a.Username
		if a.Password != nil {
			values, err := b.secrets.Reveal(ctx, snap, *a.Password)
			if err != nil {
				return clientConfig{}, err
			}
			cfg.password = string(values[*a.Password])
		}
	}
	return cfg, nil
}

// deriveClientID returns a stable client ID of 23 characters, the longest that every
// MQTT 3.1.1 broker must accept.
func deriveClientID(seed string) string {
	sum := sha256.Sum256([]byte(seed))
	return "synnax-" + hex.EncodeToString(sum[:8])
}
