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
	"encoding/hex"
	"encoding/pem"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"uuid"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/gorp/migrate"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	"github.com/synnaxlabs/synnax/pkg/service/mqtt/broker"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/synnax/pkg/service/tls"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
)

// legacySparkplug is a frozen copy of the Sparkplug B properties of a legacy MQTT
// device.
type legacySparkplug struct {
	HostID string   `json:"host_id"`
	Groups []string `json:"groups"`
}

// legacyProperties is a frozen copy of the properties of a legacy MQTT device.
type legacyProperties struct {
	CAFile              string          `json:"ca_file"`
	CertFile            string          `json:"cert_file"`
	KeyFile             string          `json:"key_file"`
	Username            string          `json:"username"`
	Password            string          `json:"password"`
	ClientID            string          `json:"client_id"`
	Sparkplug           legacySparkplug `json:"sparkplug"`
	Port                *int            `json:"port"`
	KeepAlive           *int            `json:"keep_alive"`
	Secure              bool            `json:"secure"`
	VerificationSkipped bool            `json:"verification_skipped"`
}

// parseLegacy decodes and checks the properties of d. The error wraps
// validate.ErrValidation.
func parseLegacy(d device.Device) (legacyProperties, error) {
	var p legacyProperties
	if err := device.Decode(d, &p); err != nil {
		return p, err
	}
	v := validate.New()
	v.NotEmptyString("location", d.Location)
	v.Ternary(
		"port",
		p.Port != nil && (*p.Port < 1 || *p.Port > 65535),
		"must be 1 to 65535",
	)
	v.Ternary(
		"keep_alive",
		p.KeepAlive != nil && (*p.KeepAlive < 1 || *p.KeepAlive > 65535),
		"must be 1 to 65535",
	)
	for _, id := range append([]string{p.Sparkplug.HostID}, p.Sparkplug.Groups...) {
		v.Ternary(
			"sparkplug",
			strings.ContainsAny(id, "/+#"),
			"an ID must not hold /, +, or #",
		)
	}
	for _, g := range p.Sparkplug.Groups {
		v.Ternary("sparkplug.groups", g == "", "required")
	}
	return p, v.Error()
}

// legacyClientID is a frozen copy of the client ID that the legacy MQTT factory
// derives for a device with no client ID.
func legacyClientID(key string) string {
	sum := sha256.Sum256([]byte(key))
	return "synnax-" + hex.EncodeToString(sum[:8])
}

// legacyMake is the make of a legacy device that is an MQTT broker.
const legacyMake = "mqtt"

// DeviceMigration returns the migration that moves each MQTT device of legacy into the
// broker table, under device.TypedKey of its key. Its password becomes a secret, its CA
// file a file certificate, its client certificate and key a stored certificate, and it
// keeps its status. A client certificate that cannot be read stays out of its broker,
// with a report. A device whose properties do not decode or whose broker is invalid is
// dropped. The channels that the properties of a device store fill the entries of its
// tasks that hold none, also when the device is dropped. Each device then leaves
// legacy, and a task config whose device did not move loses its broker. A device that
// already has a broker is skipped.
func (s *Service) DeviceMigration(legacy *device.Service) gorp.Migration {
	return migrate.New(
		"v63_mqtt_typed_brokers",
		func(ctx context.Context, tx gorp.Tx, ins alamos.Instrumentation) error {
			rows, err := legacyBrokers(ctx, tx, legacy)
			if err != nil {
				return err
			}
			f, err := s.newChannelFiller(ctx, tx, ins, rows)
			if err != nil {
				return err
			}
			if err = s.fillTasks(ctx, tx, f); err != nil {
				return err
			}
			var renames device.Renames
			for _, d := range rows {
				m := move{svc: s, tx: tx, ins: ins, d: d, renames: &renames}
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
			return s.clearMissingBrokers(ctx, tx, ins)
		},
	)
}

// legacyBrokers returns the devices of legacy that are MQTT brokers.
func legacyBrokers(
	ctx context.Context,
	tx gorp.Tx,
	legacy *device.Service,
) ([]device.Device, error) {
	var rows []device.Device
	err := gorp.BindValues(
		legacy.NewRetrieve().
			Where(gorp.Match[device.Key, *device.Device](func(
				_ gorp.Context,
				d *device.Device,
			) (bool, error) {
				return strings.EqualFold(d.Make, legacyMake), nil
			})),
		&rows,
	).Exec(ctx, tx)
	return rows, err
}

// retrieveAll returns the stored entries of type E.
func retrieveAll[E gorp.Entry[uuid.UUID]](
	ctx context.Context,
	tx gorp.Tx,
) ([]E, error) {
	var out []E
	err := gorp.NewRetrieve[uuid.UUID, E]().Entries(&out).Exec(ctx, tx)
	return out, err
}

// clearMissingBrokers clears the broker of each stored read, write, and edge config
// whose broker does not exist.
func (s *Service) clearMissingBrokers(
	ctx context.Context,
	tx gorp.Tx,
	ins alamos.Instrumentation,
) error {
	if err := clearMissing(ctx, tx, s.Brokers, ins, func(c *ReadConfig) **broker.Key {
		return &c.Device
	}); err != nil {
		return err
	}
	if err := clearMissing(ctx, tx, s.Brokers, ins, func(c *WriteConfig) **broker.Key {
		return &c.Device
	}); err != nil {
		return err
	}
	return clearMissing(ctx, tx, s.Brokers, ins, func(c *EdgeConfig) **broker.Key {
		return &c.Device
	})
}

// clearMissing clears the broker of each stored config whose broker does not exist,
// with a warning. brokerOf returns the field that holds the broker of a config.
func clearMissing[E gorp.Entry[uuid.UUID]](
	ctx context.Context,
	tx gorp.Tx,
	brokers *broker.Service,
	ins alamos.Instrumentation,
	brokerOf func(E) **broker.Key,
) error {
	cfgs, err := retrieveAll[E](ctx, tx)
	if err != nil {
		return err
	}
	keys := make(set.Set[broker.Key])
	for i := range cfgs {
		if k := *brokerOf(cfgs[i]); k != nil {
			keys.Add(*k)
		}
	}
	if len(keys) == 0 {
		return nil
	}
	var found []broker.Broker
	if err := brokers.NewRetrieve().
		Where(broker.MatchKeys(keys.Slice()...)).
		SkipMissingKeys().
		Entries(&found).
		Exec(ctx, tx); err != nil {
		return err
	}
	for _, b := range found {
		keys.Remove(b.Key)
	}
	var cleared []E
	for i := range cfgs {
		k := brokerOf(cfgs[i])
		if *k == nil || !keys.Contains(**k) {
			continue
		}
		ins.L.Warn(
			"cleared the broker of an MQTT task config, as its device did not move",
			zap.Stringer("config", cfgs[i].GorpKey()),
			zap.Stringer("broker", **k),
		)
		*k = nil
		cleared = append(cleared, cfgs[i])
	}
	return gorp.WrapWriter[uuid.UUID, E](tx).Set(ctx, cleared...)
}

type move struct {
	svc     *Service
	tx      gorp.Tx
	ins     alamos.Instrumentation
	d       device.Device
	renames *device.Renames
	secrets []secret.Key
	certs   []certificate.Key
}

func (m *move) run(ctx context.Context) error {
	key := device.TypedKey(m.d.Key)
	exists, err := m.svc.Brokers.NewRetrieve().
		Where(broker.MatchKeys(key)).
		Exists(ctx, m.tx)
	if err != nil || exists {
		return err
	}
	p, err := parseLegacy(m.d)
	if err != nil {
		return m.dropDevice(ctx, err)
	}
	if m.d.Location, err = device.NormalHost(m.d.Location); err != nil {
		return m.dropDevice(ctx, err)
	}
	next := m.newBroker(key, p)
	if next.Group, err = device.KeepGroup(
		ctx, m.tx, m.ins, m.d, resource.TypeMqttBroker, next.Rack.ResourceID(),
	); err != nil {
		return err
	}
	if next.Transport, err = m.transport(ctx, p); err == nil {
		if next.Auth, err = m.auth(ctx, p); err == nil {
			err = m.svc.Brokers.NewWriter(m.tx).
				WithRenameIfTaken(true).
				WithHandlesLater().
				Create(ctx, &next)
		}
	}
	if err != nil {
		return m.discard(ctx, err)
	}
	m.renames.Add(next.ResourceID(), m.d.Name, next.Name)
	m.d.Name = next.Name
	if err := m.reportClientCertificate(ctx, p, next); err != nil {
		return err
	}
	return device.CarryStatus[broker.StatusDetails](
		ctx, m.tx, m.svc.cfg.Status, m.d.Key, next.ResourceID(),
	)
}

func (m *move) newBroker(key broker.Key, p legacyProperties) broker.Broker {
	b := broker.Broker{Key: key, Rack: m.d.Rack, Name: m.d.Name}
	b.SetDefaults()
	b.Address.Host = m.d.Location
	if p.Port != nil {
		b.Address.Port = new(uint16(*p.Port))
	}
	b.ClientID = new(p.ClientID)
	if p.ClientID == "" {
		b.ClientID = new(legacyClientID(m.d.Key))
	}
	if p.KeepAlive != nil {
		b.KeepAlive = telem.TimeSpan(*p.KeepAlive) * telem.Second
	}
	if p.Sparkplug.HostID != "" {
		b.Sparkplug.Mode.Variant = broker.PrimarySparkplugMode{
			HostID: p.Sparkplug.HostID,
		}
	}
	for _, g := range p.Sparkplug.Groups {
		if !slices.Contains(b.Sparkplug.Groups, g) {
			b.Sparkplug.Groups = append(b.Sparkplug.Groups, g)
		}
	}
	return b
}

// discard deletes the secrets and certificates the move created, then drops the
// device when err is a validation error.
func (m *move) discard(ctx context.Context, err error) error {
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
	return m.dropDevice(ctx, err)
}

func (m *move) dropDevice(ctx context.Context, reason error) error {
	return device.Drop(ctx, m.tx, m.ins, m.svc.cfg.Status, m.d, reason.Error())
}

// reportClientCertificate reports that b has no client certificate when p names one.
func (m *move) reportClientCertificate(
	ctx context.Context,
	p legacyProperties,
	b broker.Broker,
) error {
	t, ok := b.Transport.Variant.(tls.TLSTransport)
	if !ok || t.ClientCertificate != nil || (p.CertFile == "" && p.KeyFile == "") {
		return nil
	}
	return device.Report(
		ctx, m.tx, m.svc.cfg.Status, m.d,
		"Client certificate not moved in the update",
		fmt.Sprintf(
			"The Core cannot use the certificate file `%s` with the key file `%s`. "+
				"Add the client certificate again, and select it for this broker.",
			p.CertFile, p.KeyFile,
		),
	)
}

// keyBlocks returns the blocks of b that are not certificates. A legacy file can hold
// both a certificate and its key.
func keyBlocks(b []byte) []byte {
	var out []byte
	for {
		var block *pem.Block
		if block, b = pem.Decode(b); block == nil {
			return out
		}
		if block.Type != "CERTIFICATE" {
			out = append(out, pem.EncodeToMemory(block)...)
		}
	}
}

func (m *move) createCertificate(
	ctx context.Context,
	c certificate.Certificate,
	privateKey []byte,
) (certificate.Key, error) {
	if err := m.svc.cfg.Certificate.NewWriter(m.tx).
		WithRenameIfTaken(true).
		Create(ctx, &c, privateKey); err != nil {
		return certificate.Key{}, err
	}
	m.certs = append(m.certs, c.Base().Key)
	return c.Base().Key, nil
}

// readKeyPair reads the client certificate and key files of p. It returns false when it
// cannot read both.
func readKeyPair(p legacyProperties) (chain, key []byte, ok bool) {
	chain, chainErr := os.ReadFile(filepath.Clean(p.CertFile))
	key, keyErr := os.ReadFile(filepath.Clean(p.KeyFile))
	return chain, key, chainErr == nil && keyErr == nil
}

// transport returns the transport of p. A client certificate that the Core cannot use
// stays out of it. The server trust never changes for a file that cannot be read.
func (m *move) transport(
	ctx context.Context,
	p legacyProperties,
) (tls.Transport, error) {
	if !p.Secure {
		return tls.Transport{Variant: tls.PlaintextTransport{}}, nil
	}
	t := tls.TLSTransport{}
	t.SetDefaults()
	switch {
	case p.VerificationSkipped:
		t.ServerTrust.Variant = tls.ValidationDisabledServerTrust{}
	case p.CAFile != "":
		key, err := m.createCertificate(ctx, certificate.Certificate{
			Variant: certificate.FileCertificate{
				Base: certificate.Base{Name: m.d.Name + " CA"},
				Path: p.CAFile,
				Rack: m.d.Rack,
			},
		}, nil)
		if err != nil {
			return tls.Transport{}, err
		}
		t.ServerTrust.Variant = tls.CertificateAuthorityServerTrust{Certificate: key}
	}
	if p.CertFile == "" || p.KeyFile == "" {
		return tls.Transport{Variant: t}, nil
	}
	chain, privateKey, ok := readKeyPair(p)
	if !ok {
		return tls.Transport{Variant: t}, nil
	}
	key, err := m.createCertificate(ctx, certificate.Certificate{
		Variant: certificate.StoredCertificate{
			Base: certificate.Base{Name: m.d.Name + " client"},
			Pem:  device.Certificates(chain),
		},
	}, keyBlocks(privateKey))
	if errors.Is(err, validate.ErrValidation) {
		return tls.Transport{Variant: t}, nil
	}
	if err != nil {
		return tls.Transport{}, err
	}
	t.ClientCertificate = new(key)
	return tls.Transport{Variant: t}, nil
}

func (m *move) auth(ctx context.Context, p legacyProperties) (broker.Auth, error) {
	if p.Username == "" {
		if p.Password != "" {
			m.ins.L.Warn(
				"dropped the password of an MQTT device that has no user name",
				zap.String("key", m.d.Key),
				zap.String("name", m.d.Name),
			)
		}
		return broker.Auth{Variant: broker.NoneAuth{}}, nil
	}
	a := broker.UsernameAuth{Username: p.Username}
	if p.Password != "" {
		pw := secret.Secret{Variant: secret.StoredSecret{
			Base: secret.Base{Name: m.d.Name + " password"},
		}}
		if err := m.svc.cfg.Secret.NewWriter(m.tx).
			WithRenameIfTaken(true).
			Create(ctx, &pw, []byte(p.Password)); err != nil {
			return broker.Auth{}, err
		}
		m.secrets = append(m.secrets, pw.Base().Key)
		a.Password = new(pw.Base().Key)
	}
	return broker.Auth{Variant: a}, nil
}
