// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package labjack

import (
	"context"
	"regexp"
	"strconv"
	"strings"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/gorp/migrate"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/labjack/device"
	legacy "github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
)

// legacyMigration first switches off the outputs that a 0.62 Driver never drove, and
// gives the entries of the stored tasks the channels that only the port maps of their
// devices hold. It then moves each LabJack device of the legacy device table into the
// device table, under legacy.TypedKey of its key. Each moved device keeps its status. A
// device whose properties do not decode or whose typed row is invalid is dropped. Every
// LabJack device leaves the legacy table.
func (s *Service) legacyMigration(
	devices *legacy.Service,
	statuses *status.Service,
	channels *channel.Service,
) gorp.Migration {
	return migrate.New(
		"v63_labjack_typed_devices",
		func(ctx context.Context, tx gorp.Tx, ins alamos.Instrumentation) error {
			var rows []legacy.Device
			if err := gorp.BindValues(
				devices.NewRetrieve().
					Where(gorp.Match[legacy.Key, *legacy.Device](func(
						_ gorp.Context,
						d *legacy.Device,
					) (bool, error) {
						return strings.EqualFold(d.Make, "LabJack"), nil
					})),
				&rows,
			).Exec(ctx, tx); err != nil {
				return err
			}
			if err := disableReplaced(ctx, tx, ins); err != nil {
				return err
			}
			if err := fillFromPorts(ctx, tx, channels, rows); err != nil {
				return err
			}
			var renames legacy.Renames
			for _, d := range rows {
				if err := s.move(ctx, tx, ins, statuses, d, &renames); err != nil {
					return err
				}
				if err := devices.Delete(ctx, tx, d.Key); err != nil {
					return err
				}
			}
			return renames.Report(ctx, tx, ins, statuses)
		},
	)
}

// legacyIdentifier is a frozen copy of the pattern that a 0.62 Core accepts for the
// identifier of a LabJack device.
var legacyIdentifier = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]{1,11}$`)

// legacyModels maps each LJM device type that a 0.62 Core stores to its model.
var legacyModels = map[string]device.Model{
	"LJM_dtT4": device.ModelT4,
	"LJM_dtT7": device.ModelT7,
	"LJM_dtT8": device.ModelT8,
}

type legacyPair struct {
	Command channel.Key `json:"command"`
	State   channel.Key `json:"state"`
}

// legacyProperties is a frozen copy of the properties of a LabJack device in the legacy
// device table, as the Console of a 0.59 to 0.62 Core writes them.
type legacyProperties struct {
	Identifier string `json:"identifier"`
	AI         struct {
		Channels map[string]channel.Key `json:"channels"`
	} `json:"AI"`
	AO struct {
		Channels map[string]legacyPair `json:"channels"`
	} `json:"AO"`
	DI struct {
		Channels map[string]channel.Key `json:"channels"`
	} `json:"DI"`
	DO struct {
		Channels map[string]legacyPair `json:"channels"`
	} `json:"DO"`
}

// drop is legacy.Drop with the text of err as the reason.
func drop(
	ctx context.Context,
	tx gorp.Tx,
	ins alamos.Instrumentation,
	statuses *status.Service,
	d legacy.Device,
	err error,
) error {
	reason := errors.MessageWithout(err, validate.ErrValidation)
	return legacy.Drop(ctx, tx, ins, statuses, d, reason)
}

func (s *Service) move(
	ctx context.Context,
	tx gorp.Tx,
	ins alamos.Instrumentation,
	statuses *status.Service,
	d legacy.Device,
	renames *legacy.Renames,
) error {
	next, err := typedDevice(d)
	if err != nil {
		return drop(ctx, tx, ins, statuses, d, err)
	}
	var found []device.Device
	if err = s.Devices.NewRetrieve().
		Where(device.MatchSerials(next.Serial)).
		Entries(&found).
		Exec(ctx, tx); err != nil {
		return err
	}
	w := s.Devices.NewWriter(tx).WithRenameIfTaken(true)
	next.Key = legacy.TypedKey(d.Key)
	if next.Group, err = legacy.KeepGroup(
		ctx, tx, ins, d, resource.TypeLabjackDevice, next.Rack.ResourceID(),
	); err != nil {
		return err
	}
	if err = w.Create(ctx, &next); err != nil {
		if errors.Is(err, validate.ErrValidation) {
			return drop(ctx, tx, ins, statuses, d, err)
		}
		return err
	}
	renames.Add(next.ResourceID(), d.Name, next.Name)
	d.Name = next.Name
	if len(found) > 0 && found[0].Key != next.Key {
		if err = w.Delete(ctx, found[0].Key); err != nil {
			return err
		}
	}
	return legacy.CarryStatus[device.StatusDetails](
		ctx, tx, statuses, d.Key, next.ResourceID(),
	)
}

// connection maps the LJM connection type that a 0.62 Driver stores as the location of
// a LabJack device.
func connection(location string) device.Connection {
	switch {
	case strings.Contains(location, "WIFI"):
		return device.ConnectionWifi
	case strings.Contains(location, "TCP"),
		strings.Contains(location, "ETHERNET"),
		strings.Contains(location, "NETWORK"):
		return device.ConnectionEthernet
	default:
		return device.ConnectionUSB
	}
}

// typedDevice converts the legacy device d into a LabJack device with no key. An
// identifier that a 0.62 Core would refuse is cleared.
func typedDevice(d legacy.Device) (device.Device, error) {
	var p legacyProperties
	if err := legacy.Decode(d, &p); err != nil {
		return device.Device{}, err
	}
	serial, err := strconv.ParseUint(d.Key, 10, 32)
	if err != nil {
		return device.Device{}, errors.Wrapf(
			validate.ErrValidation, "key %q is not a serial number", d.Key,
		)
	}
	model, ok := legacyModels[d.Model]
	if !ok {
		return device.Device{}, errors.Wrapf(
			validate.ErrValidation, "unknown model %q", d.Model,
		)
	}
	next := device.Device{
		Rack:       d.Rack,
		Name:       d.Name,
		Serial:     uint32(serial),
		Connection: connection(d.Location),
		Model:      model,
	}
	if legacyIdentifier.MatchString(p.Identifier) {
		next.Identifier = p.Identifier
	}
	return next, nil
}
