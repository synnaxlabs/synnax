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
	"net/url"
	"strconv"
	"strings"
	"uuid"

	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/gorp/migrate"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/synnax/pkg/service/sift/environment"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/errors"
	xnet "github.com/synnaxlabs/x/net"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
)

// legacyProperties is a frozen copy of the properties of a Sift device in the legacy
// device table.
type legacyProperties struct {
	URI    string     `json:"uri"`
	APIKey secret.Key `json:"api_key"`
}

// DeviceMigration returns the migration that moves each Sift device of legacy into the
// environment table, under device.TypedKey of its key, and deletes the device. The
// environment keeps the secret of the device's API key and its status. A device with no
// API key, or whose secret was deleted, moves with no API key and an error status. A
// device whose properties do not decode, whose URI does not parse, or whose environment
// is invalid is dropped. A device that already has an environment is skipped. A stream
// config whose device did not move loses its environment, and each upload status takes
// the key of the environment of its device.
func (s *Service) DeviceMigration(legacy *device.Service) gorp.Migration {
	return migrate.New(
		"v63_sift_typed_environments",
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
			for _, d := range rows {
				if err := s.move(ctx, tx, ins, d); err != nil {
					return err
				}
				if err := legacy.Delete(ctx, tx, d.Key); err != nil {
					return err
				}
			}
			if err := s.clearMissingEnvironments(ctx, tx, ins); err != nil {
				return err
			}
			return s.rekeyUploads(ctx, tx)
		},
	)
}

func (s *Service) move(
	ctx context.Context,
	tx gorp.Tx,
	ins alamos.Instrumentation,
	d device.Device,
) error {
	key := device.TypedKey(d.Key)
	exists, err := s.Environments.NewRetrieve().
		Where(environment.MatchKeys(key)).
		Exists(ctx, tx)
	if err != nil || exists {
		return err
	}
	var props legacyProperties
	if err = d.Properties.Unmarshal(&props); err != nil {
		device.Drop(ins, d, errors.Wrap(err, "properties do not decode").Error())
		return nil
	}
	next := environment.Environment{Key: key, Rack: d.Rack, Name: d.Name}
	next.SetDefaults()
	if next.APIKey, err = s.keptAPIKey(ctx, tx, props.APIKey); err != nil {
		return err
	}
	if next.Address, err = parseURI(props.URI); err != nil {
		device.Drop(ins, d, err.Error())
		return nil
	}
	if isLocal(next.Address.Host) {
		next.Transport.Variant = environment.PlaintextTransport{}
	}
	if next.Group, err = device.KeepGroup(
		ctx, tx, ins, d, resource.TypeSiftEnvironment, next.Rack.ResourceID(),
	); err != nil {
		return err
	}
	if err = s.Environments.NewWriter(tx).Create(ctx, &next); err != nil {
		if !errors.Is(err, validate.ErrValidation) {
			return err
		}
		device.Drop(ins, d, err.Error())
		return nil
	}
	// Create gave an environment with no API key an error status that says to set one.
	if next.APIKey == nil {
		return nil
	}
	return device.CarryStatus[environment.StatusDetails](
		ctx, tx, s.cfg.Status, d.Key, next.ResourceID(),
	)
}

// keptAPIKey returns key when it names a stored secret, and nil when the device had no
// API key or a user deleted its secret.
func (s *Service) keptAPIKey(
	ctx context.Context,
	tx gorp.Tx,
	key secret.Key,
) (*secret.Key, error) {
	if key == uuid.Nil() {
		return nil, nil
	}
	exists, err := s.cfg.Secret.NewRetrieve().
		Where(secret.MatchKeys(key)).
		Exists(ctx, tx)
	if err != nil || !exists {
		return nil, err
	}
	return &key, nil
}

// parseURI splits a legacy Sift URI into an address, after it drops an http or https
// scheme and a trailing slash. A URI with another scheme, a path, a query, or user info
// is not host:port.
func parseURI(uri string) (xnet.Address, error) {
	t := target(uri)
	u, err := url.Parse("//" + t)
	if err != nil {
		return xnet.Address{}, errors.Wrapf(err, "uri %q", uri)
	}
	if strings.ContainsAny(t, "/?#") || u.User != nil {
		return xnet.Address{}, errors.Newf("uri %q is not host:port", uri)
	}
	addr := xnet.Address{Host: u.Hostname()}
	if u.Port() == "" {
		return addr, nil
	}
	p, err := strconv.ParseUint(u.Port(), 10, 16)
	if err != nil || p == 0 {
		return xnet.Address{}, errors.Newf("uri %q has a bad port", uri)
	}
	addr.Port = new(uint16(p))
	return addr, nil
}

// clearMissingEnvironments clears the environment of each stored stream config whose
// environment does not exist, as its device did not move.
func (s *Service) clearMissingEnvironments(
	ctx context.Context,
	tx gorp.Tx,
	ins alamos.Instrumentation,
) error {
	var cfgs []StreamConfig
	if err := gorp.BindValues(gorp.NewRetrieve[uuid.UUID, *StreamConfig](), &cfgs).
		Exec(ctx, tx); err != nil {
		return err
	}
	keys := make(set.Set[environment.Key])
	for _, c := range cfgs {
		if c.Device != nil {
			keys.Add(*c.Device)
		}
	}
	if len(keys) == 0 {
		return nil
	}
	var found []environment.Environment
	if err := s.Environments.NewRetrieve().
		Where(environment.MatchKeys(keys.Slice()...)).
		SkipMissingKeys().
		Entries(&found).
		Exec(ctx, tx); err != nil {
		return err
	}
	for _, e := range found {
		keys.Remove(e.Key)
	}
	var cleared []StreamConfig
	for _, c := range cfgs {
		if c.Device == nil || !keys.Contains(*c.Device) {
			continue
		}
		ins.L.Warn(
			"cleared the environment of a Sift stream config, as its device did not move",
			zap.Stringer("config", c.Key),
			zap.Stringer("environment", *c.Device),
		)
		c.Device = nil
		cleared = append(cleared, c)
	}
	return gorp.WrapWriter[uuid.UUID, *StreamConfig](
		tx,
	).Set(ctx, lo.ToSlicePtr(cleared)...)
}

// rekeyUploads sets the device of each upload status to device.TypedKey of the legacy
// device key it holds. It reads the details as a map, as a legacy key need not decode
// as an environment key.
func (s *Service) rekeyUploads(ctx context.Context, tx gorp.Tx) error {
	var uploads []status.Status[map[string]any]
	if err := s.cfg.Status.NewRetrieve[map[string]any]().
		WherePrefix(uploadKeyPrefix).
		Entries(&uploads).
		Exec(ctx, tx); err != nil {
		return err
	}
	for i := range uploads {
		d := uploads[i].Details
		if legacyKey, ok := d["device"].(string); ok && legacyKey != "" {
			d["device"] = device.TypedKey(legacyKey).String()
		}
	}
	return s.cfg.Status.NewWriter(tx).SetMany(ctx, &uploads)
}
