// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v4

import (
	"context"
	"encoding/json/v2"
	"reflect"
	"uuid"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/gorp/migrate"
	device "github.com/synnaxlabs/synnax/pkg/service/ni/device/versions/v2"
	v3 "github.com/synnaxlabs/synnax/pkg/service/ni/versions/v3"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/successor"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"go.uber.org/zap"
)

// QuarantinedConfigKVPrefix is the KV key prefix under which the v4 migrations stage a
// config that names a legacy device with no NI device successor. The rest of the key
// is the config key, and the value is the v3 config as JSON.
const QuarantinedConfigKVPrefix = "sy_ni_quarantined_config/"

// QuarantinedConfigKVKey returns the KV key of the quarantined config with key.
func QuarantinedConfigKVKey(key uuid.UUID) []byte {
	return []byte(QuarantinedConfigKVPrefix + key.String())
}

// MigrateWriteConfig lifts a v3 write config to v4. The v4 config holds its own device
// field, which the stored migrations set.
func MigrateWriteConfig(ctx context.Context, old v3.WriteConfig) (WriteConfig, error) {
	cfg, err := autoMigrateWriteConfig(ctx, old)
	cfg.PersistConfig = old.PersistConfig
	return cfg, err
}

// The device steps leave the key zero. The stored migrations set it from the legacy
// device's successor, and an imported config keeps it zero.

func migrateBaseAIChannelDevice(
	context.Context,
	string,
) device.Key {
	return device.Key{}
}

func migrateBaseCIChannelDevice(
	context.Context,
	string,
) device.Key {
	return device.Key{}
}

func migrateAITempBuiltinChannelDevice(context.Context, string) device.Key {
	return device.Key{}
}

func migrateDigitalReadConfigDevice(context.Context, string) device.Key {
	return device.Key{}
}

// errNoSuccessor reports a legacy device key that no NI device replaces.
var errNoSuccessor = errors.New("no NI device replaces the legacy device")

// niDevice returns the key of the NI device that replaces the legacy device with key.
func niDevice(tx gorp.Tx, key string) (device.Key, error) {
	id, err := successor.Retrieve(tx, key)
	if errors.Is(err, query.ErrNotFound) ||
		(err == nil && id.Type != resource.TypeNIDevice) {
		return device.Key{}, errors.Wrapf(errNoSuccessor, "device %q", key)
	}
	if err != nil {
		return device.Key{}, err
	}
	return uuid.Parse(id.Key)
}

// rekeyVariant returns a copy of variant, a channel struct, with its Device field set
// to the successor of the legacy key that old, the v3 channel, holds.
func rekeyVariant[V any](tx gorp.Tx, old any, variant V) (V, error) {
	key, err := niDevice(tx, reflect.ValueOf(old).FieldByName("Device").String())
	if err != nil {
		return variant, err
	}
	v := reflect.New(reflect.TypeOf(variant)).Elem()
	v.Set(reflect.ValueOf(variant))
	v.FieldByName("Device").Set(reflect.ValueOf(key))
	return v.Interface().(V), nil
}

func rekeyAnalogRead(tx gorp.Tx, old v3.AnalogReadConfig, cfg *AnalogReadConfig) error {
	for i, ch := range old.Channels {
		v, err := rekeyVariant(tx, ch.Variant, cfg.Channels[i].Variant)
		if err != nil {
			return err
		}
		cfg.Channels[i].Variant = v
	}
	return nil
}

func rekeyCounterRead(
	tx gorp.Tx,
	old v3.CounterReadConfig,
	cfg *CounterReadConfig,
) error {
	for i, ch := range old.Channels {
		v, err := rekeyVariant(tx, ch.Variant, cfg.Channels[i].Variant)
		if err != nil {
			return err
		}
		cfg.Channels[i].Variant = v
	}
	return nil
}

func rekeyDigitalRead(
	tx gorp.Tx,
	old v3.DigitalReadConfig,
	cfg *DigitalReadConfig,
) (err error) {
	cfg.Device, err = niDevice(tx, old.Device)
	return err
}

func rekeyAnalogWrite(
	tx gorp.Tx,
	old v3.AnalogWriteConfig,
	cfg *AnalogWriteConfig,
) (err error) {
	cfg.Device, err = niDevice(tx, old.Device)
	return err
}

func rekeyDigitalWrite(
	tx gorp.Tx,
	old v3.DigitalWriteConfig,
	cfg *DigitalWriteConfig,
) (err error) {
	cfg.Device, err = niDevice(tx, old.Device)
	return err
}

// rekeyed returns the migration that lifts each stored config with lift and then
// rewrites its legacy device keys through rekey. It quarantines a config that names a
// legacy device with no successor under QuarantinedConfigKVPrefix and removes it.
func rekeyed[O, N gorp.Entry[uuid.UUID]](
	lift func(context.Context, O, alamos.Instrumentation) (N, error),
	rekey func(gorp.Tx, O, *N) error,
) gorp.Migration {
	return migrate.New(
		migrationKey,
		func(ctx context.Context, tx gorp.Tx, ins alamos.Instrumentation) error {
			var olds []O
			if err := gorp.NewRetrieve[uuid.UUID, O]().
				Entries(&olds).
				Exec(ctx, tx); err != nil || len(olds) == 0 {
				return err
			}
			var (
				w           = gorp.WrapWriter[uuid.UUID, N](tx)
				quarantined []uuid.UUID
			)
			for _, old := range olds {
				cfg, err := lift(ctx, old, ins)
				if err != nil {
					return errors.Wrapf(err, "config %s", old.GorpKey())
				}
				err = rekey(tx, old, &cfg)
				if errors.Is(err, errNoSuccessor) {
					if err = quarantine(ctx, tx, ins, old, err); err != nil {
						return err
					}
					quarantined = append(quarantined, old.GorpKey())
					continue
				}
				if err != nil {
					return errors.Wrapf(err, "config %s", old.GorpKey())
				}
				if err = w.Set(ctx, cfg); err != nil {
					return err
				}
			}
			return gorp.WrapWriter[uuid.UUID, O](tx).Delete(ctx, quarantined...)
		},
	)
}

func quarantine[O gorp.Entry[uuid.UUID]](
	ctx context.Context,
	tx gorp.Tx,
	ins alamos.Instrumentation,
	old O,
	reason error,
) error {
	b, err := json.Marshal(old)
	if err != nil {
		return errors.Wrapf(err, "config %s", old.GorpKey())
	}
	if err = tx.Set(ctx, QuarantinedConfigKVKey(old.GorpKey()), b); err != nil {
		return err
	}
	ins.L.Warn(
		"quarantined an NI task config",
		zap.Stringer("config", old.GorpKey()),
		zap.Error(reason),
	)
	return nil
}
