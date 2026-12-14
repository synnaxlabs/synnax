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
	"strconv"
	"strings"
	"uuid"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/gorp/migrate"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	"github.com/synnaxlabs/synnax/pkg/service/kafka/cluster"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/synnax/pkg/service/tls"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/net"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
)

// legacySASL is a frozen copy of the SASL properties of a legacy Kafka device.
type legacySASL struct {
	Mechanism string `json:"mechanism"`
	Username  string `json:"username"`
	Password  string `json:"password"`
}

// legacyProperties is a frozen copy of the properties of a Kafka device in the legacy
// device table.
type legacyProperties struct {
	Brokers       []string   `json:"brokers"`
	Secure        bool       `json:"secure"`
	CaCertificate string     `json:"ca_certificate"`
	Sasl          legacySASL `json:"sasl"`
}

// DeviceMigration returns the migration that moves each Kafka device of legacy into the
// cluster table, under device.TypedKey of its key. Its SASL password becomes a secret,
// its CA becomes a stored certificate, the reads of its tasks become reads of the
// cluster, and it keeps its status. A device whose properties do not decode, whose
// broker does not parse, or whose cluster is invalid is dropped. A device that
// already has a cluster is skipped. Every Kafka device leaves legacy, and a task config
// whose cluster did not move loses its cluster.
func (s *Service) DeviceMigration(legacy *device.Service) gorp.Migration {
	return migrate.New(
		"v63_kafka_typed_clusters",
		func(ctx context.Context, tx gorp.Tx, ins alamos.Instrumentation) error {
			var rows []device.Device
			if err := legacy.NewRetrieve().
				Where(device.Match(func(
					_ gorp.Context,
					_ device.Retrieve,
					d *device.Device,
				) (bool, error) {
					return strings.EqualFold(d.Make, Make), nil
				})).
				Entries(&rows).
				Exec(ctx, tx); err != nil {
				return err
			}
			reads, err := s.taskReads(ctx, tx)
			if err != nil {
				return err
			}
			w := legacy.NewWriter(tx)
			for _, d := range rows {
				m := move{svc: s, tx: tx, ins: ins, d: d, reads: reads}
				if err := m.run(ctx); err != nil {
					return err
				}
				if err := w.Delete(ctx, d.Key); err != nil {
					return err
				}
			}
			if err := clearMissingClusters(
				ctx, tx, s.Clusters, ins, func(c *ReadConfig) **cluster.Key {
					return &c.Device
				},
			); err != nil {
				return err
			}
			return clearMissingClusters(
				ctx, tx, s.Clusters, ins, func(c *WriteConfig) **cluster.Key {
					return &c.Device
				},
			)
		},
	)
}

type move struct {
	svc     *Service
	tx      gorp.Tx
	ins     alamos.Instrumentation
	d       device.Device
	reads   map[cluster.Key][]cluster.Read
	secrets []secret.Key
	certs   []certificate.Key
}

func (m *move) run(ctx context.Context) error {
	key := device.TypedKey(m.d.Key)
	exists, err := m.svc.Clusters.NewRetrieve().
		Where(cluster.MatchKeys(key)).
		Exists(ctx, m.tx)
	if err != nil || exists {
		return err
	}
	var p legacyProperties
	if err = m.d.Properties.Unmarshal(&p); err != nil {
		m.dropDevice(errors.Wrap(err, "properties do not decode"))
		return nil
	}
	next := cluster.Cluster{Key: key, Rack: m.d.Rack, Name: m.d.Name}
	next.SetDefaults()
	if next.Brokers, err = parseBrokers(p.Brokers); err != nil {
		m.dropDevice(err)
		return nil
	}
	if next.Reads, err = m.readsOf(ctx, key); err != nil {
		return err
	}
	if next.Group, err = device.KeepGroup(
		ctx, m.tx, m.ins, m.d, resource.TypeKafkaCluster, next.Rack.ResourceID(),
	); err != nil {
		return err
	}
	if next.Transport, err = m.transport(ctx, p); err == nil {
		if next.Auth, err = m.auth(ctx, p.Sasl); err == nil {
			err = m.svc.Clusters.NewWriter(m.tx).Create(ctx, &next)
		}
	}
	if err != nil {
		if !errors.Is(err, validate.ErrValidation) {
			return err
		}
		if dErr := m.svc.cfg.Certificate.NewWriter(m.tx).
			Delete(ctx, m.certs...); dErr != nil {
			return dErr
		}
		if dErr := m.svc.cfg.Secret.NewWriter(m.tx).
			Delete(ctx, m.secrets...); dErr != nil {
			return dErr
		}
		m.dropDevice(err)
		return nil
	}
	return device.CarryStatus[cluster.StatusDetails](
		ctx, m.tx, m.svc.cfg.Status, m.d.Key, next.ResourceID(),
	)
}

func (m *move) dropDevice(reason error) { device.Drop(m.ins, m.d, reason.Error()) }

// parseBrokers splits each host:port at its last colon and drops repeats. An IPv6
// address with or without brackets and no port is a host with no port.
func parseBrokers(brokers []string) ([]net.Address, error) {
	addrs := make([]net.Address, 0, len(brokers))
	keys := make(set.Set[cluster.BrokerKey], len(brokers))
	for _, b := range brokers {
		addr := net.Address{Host: b}
		bracketed := strings.HasPrefix(b, "[") && strings.HasSuffix(b, "]")
		bare := !strings.HasPrefix(b, "[") && strings.Count(b, ":") > 1
		if bracketed {
			addr.Host = strings.Trim(b, "[]")
		} else if host, p, ok := strings.CutLast(b, ":"); ok && !bare {
			port, err := strconv.ParseUint(p, 10, 16)
			if err != nil || port == 0 {
				return nil, errors.Newf("broker %q has a bad port", b)
			}
			addr = net.Address{
				Host: strings.Trim(host, "[]"),
				Port: new(uint16(port)),
			}
		}
		if k := cluster.NewBrokerKey(addr); !keys.Contains(k) {
			keys.Add(k)
			addrs = append(addrs, addr)
		}
	}
	return addrs, nil
}

func (m *move) transport(
	ctx context.Context,
	p legacyProperties,
) (cluster.Transport, error) {
	if !p.Secure {
		return cluster.Transport{Variant: cluster.PlaintextTransport{}}, nil
	}
	t := cluster.TLSTransport{}
	t.SetDefaults()
	if p.CaCertificate != "" {
		c := certificate.Certificate{Variant: certificate.StoredCertificate{
			Base: certificate.Base{Name: m.d.Name + " CA"},
			Pem:  p.CaCertificate,
		}}
		if err := m.svc.cfg.Certificate.NewWriter(m.tx).
			Create(ctx, &c, nil); err != nil {
			return cluster.Transport{}, err
		}
		m.certs = append(m.certs, c.Base().Key)
		t.ServerTrust.Variant = tls.CertificateAuthorityServerTrust{
			Certificate: c.Base().Key,
		}
	}
	return cluster.Transport{Variant: t}, nil
}

func (m *move) auth(ctx context.Context, s legacySASL) (cluster.Auth, error) {
	var wrap func(cluster.Credentials) cluster.AuthVariant
	switch s.Mechanism {
	case "", "none":
		return cluster.Auth{Variant: cluster.NoneAuth{}}, nil
	case "plain":
		wrap = func(c cluster.Credentials) cluster.AuthVariant {
			return cluster.PlainAuth{Credentials: c}
		}
	case "scram_sha_256":
		wrap = func(c cluster.Credentials) cluster.AuthVariant {
			return cluster.ScramSha256Auth{Credentials: c}
		}
	case "scram_sha_512":
		wrap = func(c cluster.Credentials) cluster.AuthVariant {
			return cluster.ScramSha512Auth{Credentials: c}
		}
	default:
		return cluster.Auth{}, errors.Wrapf(
			validate.ErrValidation, "unknown SASL mechanism %q", s.Mechanism,
		)
	}
	if s.Username == "" || s.Password == "" {
		m.ins.L.Warn(
			"dropped the SASL credentials of a Kafka device that lacks a user name "+
				"or a password",
			zap.String("key", m.d.Key),
			zap.String("name", m.d.Name),
		)
		return cluster.Auth{Variant: cluster.NoneAuth{}}, nil
	}
	pw := secret.Secret{Variant: secret.StoredSecret{
		Base: secret.Base{Name: m.d.Name + " password"},
	}}
	if err := m.svc.cfg.Secret.NewWriter(m.tx).
		Create(ctx, &pw, []byte(s.Password)); err != nil {
		return cluster.Auth{}, err
	}
	m.secrets = append(m.secrets, pw.Base().Key)
	return cluster.Auth{Variant: wrap(cluster.Credentials{
		Username: s.Username,
		Password: pw.Base().Key,
	})}, nil
}

// clearMissingClusters clears the cluster of each stored config whose cluster does not
// exist, such as the cluster of a dropped device, with a warning.
func clearMissingClusters[E gorp.Entry[uuid.UUID]](
	ctx context.Context,
	tx gorp.Tx,
	clusters *cluster.Service,
	ins alamos.Instrumentation,
	clusterOf func(*E) **cluster.Key,
) error {
	var cfgs []E
	if err := gorp.NewRetrieve[uuid.UUID, E]().Entries(&cfgs).
		Exec(ctx, tx); err != nil {
		return err
	}
	keys := make(set.Set[cluster.Key])
	for i := range cfgs {
		if k := *clusterOf(&cfgs[i]); k != nil {
			keys.Add(*k)
		}
	}
	if len(keys) == 0 {
		return nil
	}
	var found []cluster.Cluster
	if err := clusters.NewRetrieve().
		Where(cluster.MatchKeys(keys.Slice()...)).
		SkipMissingKeys().
		Entries(&found).
		Exec(ctx, tx); err != nil {
		return err
	}
	for _, c := range found {
		keys.Remove(c.Key)
	}
	var cleared []E
	for i := range cfgs {
		k := clusterOf(&cfgs[i])
		if *k == nil || !keys.Contains(**k) {
			continue
		}
		ins.L.Warn(
			"cleared the cluster of a Kafka task config, as its device did not move",
			zap.Stringer("config", cfgs[i].GorpKey()),
			zap.Stringer("cluster", **k),
		)
		*k = nil
		cleared = append(cleared, cfgs[i])
	}
	return gorp.WrapWriter[uuid.UUID, E](tx).Set(ctx, cleared...)
}
