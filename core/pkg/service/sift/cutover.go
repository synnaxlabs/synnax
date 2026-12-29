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
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer/late"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/synnax/pkg/service/sift/environment"
	"github.com/synnaxlabs/synnax/pkg/service/sift/ingest"
	v0 "github.com/synnaxlabs/synnax/pkg/service/sift/versions/v0"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/errors"
	xnet "github.com/synnaxlabs/x/net"
	"github.com/synnaxlabs/x/query"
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
			var renames device.Renames
			for _, d := range rows {
				if err := s.move(ctx, tx, ins, d, &renames); err != nil {
					return err
				}
				if err := legacy.Delete(ctx, tx, d.Key); err != nil {
					return err
				}
			}
			if err := renames.Report(ctx, tx, ins, s.cfg.Status); err != nil {
				return err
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
	renames *device.Renames,
) error {
	key := device.TypedKey(d.Key)
	exists, err := s.Environments.NewRetrieve().
		Where(environment.MatchKeys(key)).
		Exists(ctx, tx)
	if err != nil || exists {
		return err
	}
	var props legacyProperties
	if err = device.Decode(d, &props); err != nil {
		return device.Drop(ctx, tx, ins, s.cfg.Status, d, err.Error())
	}
	next := environment.Environment{Key: key, Rack: d.Rack, Name: d.Name}
	next.SetDefaults()
	if next.APIKey, err = s.keptAPIKey(ctx, tx, props.APIKey); err != nil {
		return err
	}
	if next.Address, err = parseURI(props.URI); err != nil {
		return device.Drop(ctx, tx, ins, s.cfg.Status, d, err.Error())
	}
	if isLocal(next.Address.Host) {
		next.Transport.Variant = environment.PlaintextTransport{}
	}
	if next.Group, err = device.KeepGroup(
		ctx, tx, ins, d, resource.TypeSiftEnvironment, next.Rack.ResourceID(),
	); err != nil {
		return err
	}
	if err = s.Environments.NewWriter(tx).
		WithRenameIfTaken(true).
		Create(ctx, &next); err != nil {
		if !errors.Is(err, validate.ErrValidation) {
			return err
		}
		return device.Drop(ctx, tx, ins, s.cfg.Status, d, err.Error())
	}
	renames.Add(next.ResourceID(), d.Name, next.Name)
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
// is not host:port. Its errors hold no text of uri, which can hold credentials.
func parseURI(uri string) (xnet.Address, error) {
	t := target(uri)
	u, err := url.Parse("//" + t)
	if err != nil {
		return xnet.Address{}, errors.New("uri is not valid")
	}
	if strings.ContainsAny(t, "/?#") || u.User != nil {
		return xnet.Address{}, errors.New("uri is not host:port")
	}
	host, err := device.NormalHost(u.Hostname())
	if err != nil {
		return xnet.Address{}, err
	}
	addr := xnet.Address{Host: host}
	if u.Port() == "" {
		return addr, nil
	}
	p, err := strconv.ParseUint(u.Port(), 10, 16)
	if err != nil || p == 0 {
		return xnet.Address{}, errors.New("uri has a bad port")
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

// PositionMigration returns the migration that keeps the progress of each stream and
// each upload by data channel. v0.62 kept one position for each index, and in Behind an
// earlier one for each channel whose values lagged its index. A channel that had
// neither keeps no position. The migration also drops the index channels from the
// channels of each upload, as v0.62 sent nothing for them. It reads the indexes of the
// channels, so it must run before the migration that removes them.
func (s *Service) PositionMigration() gorp.Migration {
	return migrate.New(
		"v63_sift_channel_positions",
		func(ctx context.Context, tx gorp.Tx, _ alamos.Instrumentation) error {
			if err := s.moveStreamPositions(ctx, tx); err != nil {
				return err
			}
			return s.moveUploadPositions(ctx, tx)
		},
	)
}

func (s *Service) moveStreamPositions(ctx context.Context, tx gorp.Tx) error {
	var cfgs []StreamConfig
	if err := gorp.BindValues(gorp.NewRetrieve[uuid.UUID, *StreamConfig](), &cfgs).
		Exec(ctx, tx); err != nil {
		return err
	}
	for _, c := range cfgs {
		var old status.Status[v0.StreamDetails]
		err := s.cfg.Status.NewRetrieve[v0.StreamDetails]().
			Where(status.MatchKeys[v0.StreamDetails](ProgressKey(c.Key))).
			Entry(&old).
			Exec(ctx, tx)
		if errors.Is(err, query.ErrNotFound) {
			continue
		}
		if err != nil {
			return err
		}
		from := make(ingest.Positions)
		for _, p := range old.Details.Behind {
			from[p.Channel] = p.Time
		}
		_, positions, err := ownPositions(
			ctx, tx, c.Channels, old.Details.Positions, from,
		)
		if err != nil {
			return err
		}
		next := withDetails(old, StreamDetails{
			Start:       old.Details.Start,
			Positions:   positions,
			RunsThrough: old.Details.RunsThrough,
			Fills:       []late.Fill{},
		})
		if err = s.cfg.Status.NewWriter(tx).Set(ctx, &next); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) moveUploadPositions(ctx context.Context, tx gorp.Tx) error {
	var old []status.Status[v0.UploadDetails]
	if err := s.cfg.Status.NewRetrieve[v0.UploadDetails]().
		WherePrefix(uploadKeyPrefix).
		Entries(&old).
		Exec(ctx, tx); err != nil {
		return err
	}
	next := make([]UploadStatus, len(old))
	for i, u := range old {
		d := u.Details
		// The device step gave each upload the key of an environment.
		env, err := uuid.Parse(d.Device)
		if err != nil {
			return errors.Wrapf(err, "environment of upload %s", u.Key)
		}
		keys, positions, err := ownPositions(ctx, tx, d.Channels, d.Positions, nil)
		if err != nil {
			return err
		}
		next[i] = withDetails(u, UploadDetails{
			Device:    env,
			Range:     d.Range,
			TimeRange: d.TimeRange,
			Channels:  keys,
			Asset:     d.Asset,
			Positions: positions,
			Samples:   uint64(d.Samples),
			Ended: u.Variant == status.VariantSuccess ||
				u.Variant == status.VariantError,
		})
	}
	return s.cfg.Status.NewWriter(tx).SetMany(ctx, &next)
}

// ownPositions returns the data channels of keys, and the position of each of them: the
// one in behind, else the one in byIndex of its index. tx must hold the indexes of the
// channels.
func ownPositions(
	ctx context.Context,
	tx gorp.Tx,
	keys channel.Keys,
	byIndex []v0.Position,
	behind ingest.Positions,
) (channel.Keys, []Position, error) {
	facts, err := channel.IndexFactsOf(ctx, tx, keys)
	if err != nil {
		return nil, nil, err
	}
	indexes := make(ingest.Positions, len(byIndex))
	for _, p := range byIndex {
		indexes[p.Index] = p.Time
	}
	data := lo.Reject(keys, func(key channel.Key, _ int) bool {
		return facts[key].IsIndex
	})
	own := make(ingest.Positions, len(data))
	for _, key := range data {
		if pos, ok := behind[key]; ok {
			own[key] = pos
		} else if pos, ok = indexes[facts[key].Index]; ok {
			own[key] = pos
		}
	}
	return data, toPositions(own), nil
}

// withDetails returns s with details in place of its own.
func withDetails[From, To any](s status.Status[From], details To) status.Status[To] {
	return status.Status[To]{
		Key:         s.Key,
		Name:        s.Name,
		Variant:     s.Variant,
		Message:     s.Message,
		Description: s.Description,
		Time:        s.Time,
		Labels:      s.Labels,
		Owner:       s.Owner,
		Details:     details,
	}
}
