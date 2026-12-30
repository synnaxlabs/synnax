// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package opcua

import (
	"context"
	"fmt"
	"strings"
	"uuid"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/gorp/migrate"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	"github.com/synnaxlabs/synnax/pkg/service/opcua/server"
	v2 "github.com/synnaxlabs/synnax/pkg/service/opcua/versions/v2"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/types"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
)

// legacyConnection is a frozen copy of the connection properties of an OPC UA device in
// the legacy device table, as the Console of a 0.59 to 0.62 Core writes them.
type legacyConnection struct {
	Endpoint                      string `json:"endpoint"`
	Username                      string `json:"username"`
	Password                      string `json:"password"`
	SecurityMode                  string `json:"security_mode"`
	SecurityPolicy                string `json:"security_policy"`
	ClientCertificate             string `json:"client_certificate"`
	ClientPrivateKey              string `json:"client_private_key"`
	ServerCertificate             string `json:"server_certificate"`
	CertificateValidationDisabled bool   `json:"certificate_validation_disabled"`
	ClientTimeoutMs               int64  `json:"client_timeout_ms"`
	SecureChannelLifetimeMs       int64  `json:"secure_channel_lifetime_ms"`
	SessionTimeoutMs              int64  `json:"session_timeout_ms"`
}

type legacyProperties struct {
	Connection legacyConnection `json:"connection"`
	Read       legacyRead       `json:"read"`
	Write      legacyWrite      `json:"write"`
}

// legacyField binds a member of the structure value of a node to a channel.
type legacyField struct {
	NodeID  string      `json:"node_id"`
	Field   string      `json:"field"`
	Channel channel.Key `json:"channel"`
}

// legacyRead holds the read bindings of a legacy OPC UA device. The Console wrote each
// key of Channels, a node ID, in snake case, so a key alone loses the case of its node.
type legacyRead struct {
	Channels map[string]channel.Key `json:"channels"`
	Fields   []legacyField          `json:"fields"`
}

type legacyWrite struct {
	Channels map[string]channel.Key `json:"channels"`
}

// The smallest timeouts that a server accepts.
const (
	minClientTimeout         = 100 * telem.Millisecond
	minSecureChannelLifetime = telem.Second
	minSessionTimeout        = telem.Second
)

// readMigrations returns the migrations of the stored read configs in their v2 shape.
// The cutover runs them before the move, and the table then skips them.
func readMigrations() []gorp.Migration {
	return []gorp.Migration{v2.ReadMigration, readIndexMigration()}
}

// cutover moves the legacy devices into the server table. It first brings the stored
// read configs to their current shape, since the move fills their channels before their
// table opens. The table then skips those migrations.
func (s *Service) cutover(ctx context.Context, cfg ServiceConfig) error {
	if err := gorp.Migrate(ctx, gorp.MigrateConfig{
		Instrumentation: cfg.Instrumentation,
		DB:              cfg.DB,
		Namespace:       types.Name[ReadConfig](),
		Migrations:      readMigrations(),
	}); err != nil {
		return err
	}
	return gorp.Migrate(ctx, gorp.MigrateConfig{
		Instrumentation: cfg.Instrumentation,
		DB:              cfg.DB,
		Namespace:       "opcua_cutover",
		Migrations:      []gorp.Migration{s.legacyMigration(cfg)},
	})
}

// legacyMigration moves each OPC UA device of the legacy device table into the server
// table, under device.TypedKey of its key. Its password becomes a secret, its
// certificates become certificates, and its channels fill the entries of its tasks.
// Each moved device keeps its status. A device whose properties do not decode or whose
// server is invalid is dropped. Every OPC UA device leaves the legacy table.
func (s *Service) legacyMigration(cfg ServiceConfig) gorp.Migration {
	return migrate.New(
		"v63_opcua_typed_servers",
		func(ctx context.Context, tx gorp.Tx, ins alamos.Instrumentation) error {
			var rows []device.Device
			if err := gorp.BindValues(
				cfg.Legacy.NewRetrieve().
					Where(gorp.Match[device.Key, *device.Device](func(
						_ gorp.Context,
						d *device.Device,
					) (bool, error) {
						return strings.EqualFold(d.Make, deviceMake), nil
					})),
				&rows,
			).Exec(ctx, tx); err != nil {
				return err
			}
			if err := disableReplaced(ctx, tx, ins); err != nil {
				return err
			}
			if err := fillFromNodes(ctx, tx, cfg.Channel, rows); err != nil {
				return err
			}
			var renames device.Renames
			for _, d := range rows {
				m := move{cfg: cfg, svc: s, tx: tx, ins: ins, renames: &renames}
				if err := m.run(ctx, d); err != nil {
					return err
				}
				if err := cfg.Legacy.Delete(ctx, tx, d.Key); err != nil {
					return err
				}
			}
			return renames.Report(ctx, tx, ins, cfg.Status)
		},
	)
}

// move moves one device. It keeps the secrets and certificates that it creates, so it
// can delete them when it drops the device.
type move struct {
	cfg     ServiceConfig
	svc     *Service
	tx      gorp.Tx
	ins     alamos.Instrumentation
	renames *device.Renames

	secrets []secret.Key
	certs   []certificate.Key
}

func (m *move) run(ctx context.Context, d device.Device) error {
	var p legacyProperties
	err := device.Decode(d, &p)
	if err != nil {
		return device.Drop(ctx, m.tx, m.ins, m.cfg.Status, d, err.Error())
	}
	next := m.server(d, p.Connection)
	if next.Group, err = device.KeepGroup(
		ctx, m.tx, m.ins, d, resource.TypeOPCUAServer, next.Rack.ResourceID(),
	); err != nil {
		return err
	}
	if err = m.credentials(ctx, d, p.Connection, &next); err == nil {
		err = m.svc.Servers.NewWriter(m.tx).
			WithRenameIfTaken(true).
			WithHandlesLater().
			Create(ctx, &next)
	}
	if err != nil {
		if !errors.Is(err, validate.ErrValidation) {
			return err
		}
		if discardErr := m.discard(ctx); discardErr != nil {
			return discardErr
		}
		return device.Drop(ctx, m.tx, m.ins, m.cfg.Status, d, err.Error())
	}
	m.renames.Add(next.ResourceID(), d.Name, next.Name)
	d.Name = next.Name
	if err := m.reportTimeouts(ctx, d, p.Connection, next.Connection); err != nil {
		return err
	}
	return device.CarryStatus[server.StatusDetails](
		ctx, m.tx, m.cfg.Status, d.Key, next.ResourceID(),
	)
}

// discard deletes the password and certificates that the move of a device stored.
func (m *move) discard(ctx context.Context) error {
	if err := m.cfg.Certificate.NewWriter(m.tx).Delete(ctx, m.certs...); err != nil {
		return err
	}
	return m.cfg.Secret.NewWriter(m.tx).Delete(ctx, m.secrets...)
}

// server converts the legacy device d with connection c into a server with a
// placeholder key in place of each credential that credentials stores.
func (m *move) server(d device.Device, c legacyConnection) server.Server {
	next := server.Server{
		Key:  device.TypedKey(d.Key),
		Rack: d.Rack,
		Name: d.Name,
	}
	next.SetDefaults()
	conn := &next.Connection
	conn.Endpoint = c.Endpoint
	if !strings.Contains(conn.Endpoint, "://") {
		conn.Endpoint = "opc.tcp://" + conn.Endpoint
	}
	timeouts(c, conn)
	m.auth(d, c, conn)
	m.security(d, c, conn)
	return next
}

func timeouts(c legacyConnection, conn *server.Connection) {
	conn.ClientTimeout = timeout(
		c.ClientTimeoutMs,
		conn.ClientTimeout,
		minClientTimeout,
	)
	conn.SecureChannelLifetime = timeout(
		c.SecureChannelLifetimeMs,
		conn.SecureChannelLifetime,
		minSecureChannelLifetime,
	)
	conn.SessionTimeout = timeout(
		c.SessionTimeoutMs,
		conn.SessionTimeout,
		minSessionTimeout,
	)
	if conn.ClientTimeout >= conn.SessionTimeout {
		conn.ClientTimeout = conn.SessionTimeout - telem.Millisecond
	}
}

// reportTimeouts reports each timeout of c, or the default of one that c does not set,
// that took another value in conn, because a server does not accept it.
func (m *move) reportTimeouts(
	ctx context.Context,
	d device.Device,
	c legacyConnection,
	conn server.Connection,
) error {
	var (
		changes []string
		def     server.Connection
	)
	def.SetDefaults()
	for _, t := range []struct {
		name      string
		ms        int64
		def, next telem.TimeSpan
	}{
		{"client_timeout_ms", c.ClientTimeoutMs, def.ClientTimeout, conn.ClientTimeout},
		{
			"secure_channel_lifetime_ms",
			c.SecureChannelLifetimeMs,
			def.SecureChannelLifetime,
			conn.SecureChannelLifetime,
		},
		{
			"session_timeout_ms",
			c.SessionTimeoutMs,
			def.SessionTimeout,
			conn.SessionTimeout,
		},
	} {
		// A device with no value had the default.
		if t.ms <= 0 {
			t.ms = int64(t.def / telem.Millisecond)
		}
		if next := int64(t.next / telem.Millisecond); t.ms != next {
			changes = append(
				changes,
				fmt.Sprintf("`%s` %d is now %d", t.name, t.ms, next),
			)
		}
	}
	if len(changes) == 0 {
		return nil
	}
	return device.Report(
		ctx, m.tx, m.cfg.Status, d, "Changed limits in the update", fmt.Sprintf(
			"A server does not accept these values, so each took the nearest one: %s.",
			strings.Join(changes, ", "),
		),
	)
}

func (m *move) auth(d device.Device, c legacyConnection, conn *server.Connection) {
	switch {
	case strings.TrimSpace(c.Username) != "":
		auth := server.UsernameAuth{Username: c.Username}
		if c.Password != "" {
			auth.Password = new(uuid.New())
		}
		conn.Auth.Variant = auth
	case c.Password != "":
		m.ins.L.Warn(
			"dropped the password of an OPC UA device that has no user name",
			zap.String("key", d.Key),
			zap.String("name", d.Name),
		)
	}
}

func (m *move) security(d device.Device, c legacyConnection, conn *server.Connection) {
	mode, policy := c.SecurityMode, c.SecurityPolicy
	if mode == "" || mode == "None" {
		if policy == "" || policy == "None" {
			return
		}
		mode = "Sign"
	}
	if policy == "" || policy == "None" {
		policy = string(server.SecurityPolicyBasic256Sha256)
	}
	channel := server.SecuredChannel{Policy: server.SecurityPolicy(policy)}
	switch {
	case c.CertificateValidationDisabled:
		channel.ServerTrust.Variant = server.ValidationDisabledTrust{}
	case strings.Contains(c.ServerCertificate, pemHeader):
		channel.ServerTrust.Variant = server.PinnedTrust{Certificate: uuid.New()}
	default:
		channel.ServerTrust.Variant = server.FirstUseTrust{}
	}
	if c.ClientCertificate != "" && c.ClientPrivateKey != "" {
		channel.ClientCertificate = new(uuid.New())
	} else if c.ClientCertificate != "" || c.ClientPrivateKey != "" {
		m.ins.L.Warn(
			"an OPC UA device without both a client certificate and its private key "+
				"uses the Driver certificate",
			zap.String("key", d.Key),
			zap.String("name", d.Name),
		)
	}
	if mode == "SignAndEncrypt" {
		conn.Security.Variant = server.SignAndEncryptSecurity{SecuredChannel: channel}
	} else {
		conn.Security.Variant = server.SignSecurity{SecuredChannel: channel}
	}
}

// timeout converts ms milliseconds into a TimeSpan. A value that is not positive takes
// def, and a value below lowest takes lowest.
func timeout(ms int64, def, lowest telem.TimeSpan) telem.TimeSpan {
	if ms <= 0 {
		return def
	}
	return max(telem.TimeSpan(ms)*telem.Millisecond, lowest)
}

// credentials stores the password and certificates of the legacy device d with
// connection c, and puts their keys in place of the placeholders of next. A server
// certificate that does not parse is cleared, so next trusts the first certificate.
func (m *move) credentials(
	ctx context.Context,
	d device.Device,
	c legacyConnection,
	next *server.Server,
) error {
	conn := &next.Connection
	if auth, ok := conn.Auth.Variant.(server.UsernameAuth); ok && auth.Password != nil {
		s := secret.Secret{Variant: secret.StoredSecret{
			Base: secret.Base{Name: d.Name + " password"},
		}}
		if err := m.cfg.Secret.NewWriter(m.tx).
			WithRenameIfTaken(true).
			Create(ctx, &s, []byte(c.Password)); err != nil {
			return errors.Wrapf(err, "password of device %s", d.Key)
		}
		m.secrets = append(m.secrets, s.Base().Key)
		auth.Password = new(s.Base().Key)
		conn.Auth.Variant = auth
	}
	return withChannel(&conn.Security, func(channel *server.SecuredChannel) error {
		return m.certificates(ctx, d, c, channel)
	})
}

// withChannel calls f with the secured channel of sec, and stores the changes that f
// makes. It does nothing when sec has no secured channel.
func withChannel(
	sec *server.Security,
	f func(*server.SecuredChannel) error,
) error {
	switch v := sec.Variant.(type) {
	case server.SignSecurity:
		if err := f(&v.SecuredChannel); err != nil {
			return err
		}
		sec.Variant = v
	case server.SignAndEncryptSecurity:
		if err := f(&v.SecuredChannel); err != nil {
			return err
		}
		sec.Variant = v
	}
	return nil
}

func (m *move) certificates(
	ctx context.Context,
	d device.Device,
	c legacyConnection,
	channel *server.SecuredChannel,
) error {
	w := m.cfg.Certificate.NewWriter(m.tx).WithRenameIfTaken(true)
	if _, ok := channel.ServerTrust.Variant.(server.PinnedTrust); ok {
		key, err := migrateServerCertificate(ctx, w, m.ins, d, c.ServerCertificate)
		if err != nil {
			return err
		}
		channel.ServerTrust.Variant = server.FirstUseTrust{}
		if key != "" {
			pinned := uuid.MustParse(key)
			m.certs = append(m.certs, pinned)
			channel.ServerTrust.Variant = server.PinnedTrust{Certificate: pinned}
		}
	}
	if channel.ClientCertificate == nil {
		return nil
	}
	key, err := migrateClientCertificate(
		ctx,
		w,
		m.cfg.Status.NewWriter(m.tx),
		d,
		c.ClientCertificate,
		c.ClientPrivateKey,
	)
	if err != nil {
		return err
	}
	client := uuid.MustParse(key)
	m.certs = append(m.certs, client)
	channel.ClientCertificate = new(client)
	return nil
}
