// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package can

import (
	"cmp"
	"context"
	"strings"
	"uuid"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/gorp/migrate"
	canbus "github.com/synnaxlabs/synnax/pkg/service/can/bus"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
)

// defaultDataBitrate is the data bitrate that the Console gave a legacy CAN FD device.
const defaultDataBitrate = 2000000

// legacyFD is a frozen copy of the CAN FD settings of a legacy CAN device.
type legacyFD struct {
	DataBitrate uint32 `json:"data_bitrate"`
}

// legacyRead is a frozen copy of the channels that a deploy made for one message of a
// legacy CAN device. The bus does not keep the index channel of the message, which each
// channel record holds.
type legacyRead struct {
	Channels map[string]channel.Key `json:"channels"`
}

// legacyProperties is a frozen copy of the properties of a CAN device in the legacy
// device table. The fields hold the defaults of the Console before they decode.
type legacyProperties struct {
	Backend    string                 `json:"backend"`
	Port       string                 `json:"port"`
	Bitrate    uint32                 `json:"bitrate"`
	FD         *legacyFD              `json:"fd"`
	ListenOnly bool                   `json:"listen_only"`
	Read       map[string]legacyRead  `json:"read"`
	Write      map[string]channel.Key `json:"write"`
}

func newLegacyProperties() legacyProperties {
	return legacyProperties{Backend: string(canbus.BackendSocketcan), Bitrate: 500000}
}

// legacyMigration moves each CAN device of the legacy device table into the bus table
// under the same key, so the task configs that name the device name the bus. Each
// moved device keeps its status and the channels that deploys made. A device whose key
// is not a UUID, whose properties do not decode, or whose bus is invalid is dropped.
// Every CAN device leaves the legacy table.
func legacyMigration(cfg ServiceConfig, buses *canbus.Service) gorp.Migration {
	return migrate.New(
		"v63_can_typed_buses",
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
			var renames device.Renames
			for _, d := range rows {
				if err := moveDevice(
					ctx, tx, ins, cfg, buses, d, &renames,
				); err != nil {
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

func moveDevice(
	ctx context.Context,
	tx gorp.Tx,
	ins alamos.Instrumentation,
	cfg ServiceConfig,
	buses *canbus.Service,
	d device.Device,
	renames *device.Renames,
) error {
	key, err := uuid.Parse(d.Key)
	if err != nil {
		return device.Drop(
			ctx, tx, ins, cfg.Status, d, "the device key is not a UUID",
		)
	}
	p := newLegacyProperties()
	if err = device.Decode(d, &p); err != nil {
		return device.Drop(ctx, tx, ins, cfg.Status, d, err.Error())
	}
	next := newBus(key, d, p)
	dropped, err := buses.DropDangling(ctx, tx, &next)
	if err != nil {
		return err
	}
	if dropped {
		ins.L.Warn(
			"dropped channels that no longer exist from a CAN bus",
			zap.String("key", d.Key),
			zap.String("name", d.Name),
		)
	}
	if err = buses.NewWriter(tx).
		WithRenameIfTaken(true).
		WithHandlesLater().
		Create(ctx, &next); err != nil {
		if !errors.Is(err, validate.ErrValidation) {
			return err
		}
		return device.Drop(ctx, tx, ins, cfg.Status, d, err.Error())
	}
	renames.Add(next.ResourceID(), d.Name, next.Name)
	if d.Group != nil {
		ins.L.Warn(
			"a CAN device left its group because typed devices have no groups",
			zap.String("key", d.Key),
			zap.String("name", d.Name),
		)
	}
	return device.CarryStatus[canbus.StatusDetails](
		ctx, tx, cfg.Status, d.Key, canbus.ResourceID(key),
	)
}

// newAdapter converts the backend and port of the legacy properties p into an adapter.
// An unknown backend gives an adapter with no variant, which fails validation.
func newAdapter(p legacyProperties) canbus.Adapter {
	if canbus.Backend(p.Backend) != canbus.BackendSocketcan {
		return canbus.Adapter{}
	}
	return canbus.Adapter{Variant: canbus.SocketcanAdapter{Interface: p.Port}}
}

// newBus converts the legacy device d with properties p into a bus with key.
func newBus(key canbus.Key, d device.Device, p legacyProperties) canbus.Bus {
	next := canbus.Bus{
		Key:        key,
		Rack:       d.Rack,
		Name:       d.Name,
		Adapter:    newAdapter(p),
		Bitrate:    p.Bitrate,
		ListenOnly: p.ListenOnly,
	}
	if p.FD != nil {
		next.Fd = &canbus.FD{DataBitrate: cmp.Or(p.FD.DataBitrate, defaultDataBitrate)}
	}
	if len(p.Read) > 0 {
		next.Reads = make(map[string]canbus.ReadChannels, len(p.Read))
		for k, r := range p.Read {
			next.Reads[k] = canbus.ReadChannels{Channels: r.Channels}
		}
	}
	if len(p.Write) > 0 {
		next.Writes = make(map[string]canbus.WriteChannel, len(p.Write))
		for k, ch := range p.Write {
			next.Writes[k] = canbus.WriteChannel{Channel: ch}
		}
	}
	return next
}
