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
	"cmp"
	"context"
	"fmt"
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
			if err := gorp.BindValues(
				legacy.NewRetrieve().
					Where(gorp.Match[device.Key, *device.Device](func(
						_ gorp.Context,
						d *device.Device,
					) (bool, error) {
						return strings.EqualFold(d.Make, Make), nil
					})),
				&rows,
			).Exec(ctx, tx); err != nil {
				return err
			}
			reads, err := s.taskReads(ctx, tx)
			if err != nil {
				return err
			}
			var renames device.Renames
			for _, d := range rows {
				m := move{
					svc: s, tx: tx, ins: ins, d: d, reads: reads, renames: &renames,
				}
				if err := m.run(ctx); err != nil {
					return err
				}
				if err := legacy.Delete(ctx, tx, d.Key); err != nil {
					return err
				}
			}
			if err := renames.Report(ctx, tx, ins, s.cfg.Status); err != nil {
				return err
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
	renames *device.Renames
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
	if err = device.Decode(m.d, &p); err != nil {
		return m.dropDevice(ctx, err)
	}
	next := cluster.Cluster{Key: key, Rack: m.d.Rack, Name: m.d.Name}
	next.SetDefaults()
	brokers, left, err := parseBrokers(p.Brokers)
	if err != nil {
		return m.dropDevice(ctx, err)
	}
	next.Brokers = brokers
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
			err = m.svc.Clusters.NewWriter(m.tx).
				WithRenameIfTaken(true).
				WithHandlesLater().
				Create(ctx, &next)
		}
	}
	if err != nil {
		if !errors.Is(err, validate.ErrValidation) {
			return err
		}
		if dErr := m.deleteCredentials(ctx); dErr != nil {
			return dErr
		}
		return m.dropDevice(ctx, err)
	}
	m.renames.Add(next.ResourceID(), m.d.Name, next.Name)
	m.d.Name = next.Name
	if len(left) > 0 {
		if err = device.Report(
			ctx, m.tx, m.svc.cfg.Status, m.d, "Removed brokers in the update",
			fmt.Sprintf(
				"The addresses of these brokers are not valid, so the update left them "+
					"out: `%s`.",
				strings.Join(left, "`, `"),
			),
		); err != nil {
			return err
		}
	}
	return device.CarryStatus[cluster.StatusDetails](
		ctx, m.tx, m.svc.cfg.Status, m.d.Key, next.ResourceID(),
	)
}

// deleteCredentials deletes the certificates and the secrets that m created.
func (m *move) deleteCredentials(ctx context.Context) error {
	if err := m.svc.cfg.Certificate.NewWriter(m.tx).
		Delete(ctx, m.certs...); err != nil {
		return err
	}
	return m.svc.cfg.Secret.NewWriter(m.tx).Delete(ctx, m.secrets...)
}

func (m *move) dropDevice(ctx context.Context, reason error) error {
	return device.Drop(ctx, m.tx, m.ins, m.svc.cfg.Status, m.d, reason.Error())
}

// parseBrokers parses each of brokers and drops repeats. It leaves out each broker that
// is not valid and returns its text, without a login. It fails when no broker is valid.
func parseBrokers(brokers []string) ([]net.Address, []string, error) {
	var (
		addrs = make([]net.Address, 0, len(brokers))
		keys  = make(set.Set[cluster.BrokerKey], len(brokers))
		left  []string
		first error
	)
	for _, b := range brokers {
		addr, err := parseBroker(b)
		if err != nil {
			left = append(left, b[strings.LastIndex(b, "@")+1:])
			first = cmp.Or(first, err)
			continue
		}
		if k := cluster.NewBrokerKey(addr); !keys.Contains(k) {
			keys.Add(k)
			addrs = append(addrs, addr)
		}
	}
	if len(addrs) == 0 && first != nil {
		return nil, nil, first
	}
	return addrs, left, nil
}

// parseBroker splits b at its last colon into a host and a port. An IPv6 address with
// or without brackets and no port is a host with no port.
func parseBroker(b string) (net.Address, error) {
	addr := net.Address{Host: b}
	bracketed := strings.HasPrefix(b, "[") && strings.HasSuffix(b, "]")
	bare := !strings.HasPrefix(b, "[") && strings.Count(b, ":") > 1
	if bracketed {
		addr.Host = strings.Trim(b, "[]")
	} else if host, p, ok := strings.CutLast(b, ":"); ok && !bare {
		port, err := strconv.ParseUint(p, 10, 16)
		if err != nil || port == 0 {
			return net.Address{}, errors.New("a broker has a bad port")
		}
		addr = net.Address{Host: strings.Trim(host, "[]"), Port: new(uint16(port))}
	}
	var err error
	if addr.Host, err = device.NormalHost(addr.Host); err != nil {
		return net.Address{}, err
	}
	return addr, addr.Validate()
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
			Pem:  device.Certificates([]byte(p.CaCertificate)),
		}}
		if err := m.svc.cfg.Certificate.NewWriter(m.tx).
			WithRenameIfTaken(true).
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
		return cluster.Auth{}, validate.Errorf("the SASL mechanism is unknown")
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
		WithRenameIfTaken(true).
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
	clusterOf func(E) **cluster.Key,
) error {
	var cfgs []E
	if err := gorp.NewRetrieve[uuid.UUID, E]().Entries(&cfgs).
		Exec(ctx, tx); err != nil {
		return err
	}
	keys := make(set.Set[cluster.Key])
	for i := range cfgs {
		if k := *clusterOf(cfgs[i]); k != nil {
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
		k := clusterOf(cfgs[i])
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
