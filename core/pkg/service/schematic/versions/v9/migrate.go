// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package v9 holds the frozen version 9 format of a schematic. Migrations read it to
// upgrade stored and imported schematics.
package v9

import (
	"context"
	jsonv2 "encoding/json/v2"
	"slices"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp/migrate"
	v8 "github.com/synnaxlabs/synnax/pkg/service/schematic/versions/v8"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	"go.uber.org/zap"
)

// MigrateSchematic lifts a v8 schematic into the v9 shape for an import, filling each
// config's schema defaults. It keeps no partial result: it wraps validate.ErrValidation
// naming every node whose config the union rejects. It restates old's v0.57 scales in
// place.
func MigrateSchematic(
	ctx context.Context,
	old v8.Schematic,
	opts ...jsonv2.Options,
) (Schematic, error) {
	v8.NormalizeScales(old)
	out, losses, err := lift(ctx, old, opts...)
	if err != nil {
		return Schematic{}, err
	}
	if len(losses) > 0 {
		return Schematic{}, rejectedConfigsError(losses)
	}
	return out, nil
}

// migrateStored lifts a stored v8 schematic. A config the union rejects is reset to its
// variant's defaults, or dropped when the variant is unknown, so one bad entry cannot
// fail the upgrade. It logs each loss so a vanished symbol can be traced to its cause.
func migrateStored(
	ctx context.Context,
	old v8.Schematic,
	ins alamos.Instrumentation,
) (Schematic, error) {
	out, losses, err := lift(ctx, old)
	if err != nil {
		return Schematic{}, err
	}
	for key, loss := range losses {
		fields := []zap.Field{
			zap.Stringer("schematic", old.Key),
			zap.String("node", key),
			zap.Error(loss.err),
		}
		if loss.reset {
			ins.L.Warn(
				"reset a rejected schematic config to its variant's defaults",
				fields...,
			)
		} else {
			ins.L.Warn("dropped a schematic config naming no known variant", fields...)
		}
	}
	return out, nil
}

// lift runs the v8 to v9 migration and reports, keyed by node, every config the union
// rejected and how the lift carried it.
func lift(
	ctx context.Context,
	old v8.Schematic,
	opts ...jsonv2.Options,
) (Schematic, map[string]configLoss, error) {
	out, err := autoMigrateSchematic(ctx, old)
	if err != nil {
		return Schematic{}, nil, err
	}
	var losses map[string]configLoss
	out.Configs, losses = typeConfigs(old.Configs, opts...)
	return out, losses, nil
}

// configLoss describes how the lift carried a stored config the union rejected.
type configLoss struct {
	// err is why the union rejected the stored config.
	err error
	// reset is true when the config was replaced by its variant's defaults, false when
	// it was dropped because the variant is unknown.
	reset bool
}

// typeConfigs decodes v8's opaque config entries into the element config union. The
// entries reach here in the camelCase form the Console wrote verbatim and never
// validated, so each is normalized to the snake_case wire form and has its stored telem
// pipelines, legacy page keys, legacy redlines, legacy flags, legacy color names, and
// zero colors rewritten into the typed shape first. Each entry fills the schema
// defaults of the fields it does not carry. An entry the union rejects is replaced by
// its variant's defaults when the variant is known and left out otherwise; both are
// reported in the returned losses. opts decode the channel links of an import.
func typeConfigs(
	raw map[string]msgpack.EncodedJSON,
	opts ...jsonv2.Options,
) (map[string]ElementConfig, map[string]configLoss) {
	var (
		out    = make(map[string]ElementConfig, len(raw))
		losses map[string]configLoss
	)
	for k, entry := range raw {
		var (
			normalized = NormalizeConfigKeys(entry)
			cfg        ElementConfig
			err        error
		)
		if normalized != nil {
			extractTelemArgs(normalized)
			normalizePage(normalized)
			err = bandRedline(normalized)
			invertLegacyFlags(normalized)
			renameColors(normalized)
			stripZeroColors(map[string]any(normalized))
			dropNonPositiveScale(normalized)
		}
		if err == nil {
			cfg, err = DecodeWithDefaults(normalized, opts...)
		}
		if err == nil {
			out[k] = cfg
			continue
		}
		if losses == nil {
			losses = make(map[string]configLoss)
		}
		loss := configLoss{err: err}
		if normalized != nil {
			cfg, fallbackErr := defaultConfig(normalized)
			if fallbackErr == nil {
				out[k] = cfg
				loss.reset = true
			}
		}
		losses[k] = loss
	}
	return out, losses
}

// rejectedConfigsError joins per-node decode failures into one validation error, in
// node order so the message is stable.
func rejectedConfigsError(losses map[string]configLoss) error {
	keys := make([]string, 0, len(losses))
	for k := range losses {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	joined := make([]error, len(keys))
	for i, k := range keys {
		joined[i] = errors.Wrapf(losses[k].err, "node %s", k)
	}
	return errors.Join(joined...)
}

// Migration types stored schematic element configs, lifting them from v8 to v9.
var Migration = migrate.NewInstrumentedEntry(
	"v58_type_element_configs", migrateStored,
)

// ScaleMigration resets every stored config scale that is not positive to the schema
// default of 1. A zero scale sizes a symbol to nothing, so it hides the symbol while
// its label and control state still render.
var ScaleMigration = migrate.NewEntry(
	"v59_positive_scale",
	func(_ context.Context, s Schematic) (Schematic, error) {
		for k, cfg := range s.Configs {
			fields, err := ElementConfigFields(cfg)
			if err != nil {
				return Schematic{}, err
			}
			if !dropNonPositiveScale(fields) {
				continue
			}
			fields["scale"] = 1.0
			if s.Configs[k], err = DecodeElementConfig(fields); err != nil {
				return Schematic{}, err
			}
		}
		return s, nil
	},
)
