// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package v8 holds the frozen version 8 format of a schematic. Migrations read it to
// upgrade stored and imported schematics.
package v8

import (
	"context"
	"math"

	"github.com/synnaxlabs/gorp/migrate"
	v7 "github.com/synnaxlabs/synnax/pkg/service/schematic/versions/v7"
	"github.com/synnaxlabs/x/encoding/msgpack"
)

// MigrateSchematic lifts a v7 schematic into the v8 shape, dropping each node's
// measured dimensions.
func MigrateSchematic(ctx context.Context, old v7.Schematic) (Schematic, error) {
	return autoMigrateSchematic(ctx, old)
}

// MigrateNode lifts a v7 node into the v8 shape, dropping its measured dimensions.
func MigrateNode(ctx context.Context, old v7.Node) (Node, error) {
	return autoMigrateNode(ctx, old)
}

// Migration lifts stored schematics from v7 to v8.
var Migration = migrate.NewEntry("v57_drop_node_measured", MigrateSchematic)

// A v0.57 scale draws as a vertical bar whatever orientation it stores, and sizes the
// bar together with the tick gutter beside it.
const (
	verticalScale   = "top"
	horizontalScale = "right"
	scaleGutter     = 26
)

// NormalizeScales restates each scale in s that states neither top nor right as a
// vertical bar sized without its gutter, leaving the rest of the configs untouched. It
// serves imports, where a v0.57 body and a v0.58 body share a version.
func NormalizeScales(s Schematic) {
	for _, cfg := range s.Configs {
		o, ok := cfg["orientation"].(string)
		if isScale(cfg) && (!ok || (o != verticalScale && o != horizontalScale)) {
			restateScale(cfg)
		}
	}
}

func isScale(cfg msgpack.EncodedJSON) bool {
	variant, ok := cfg["variant"].(string)
	return ok && variant == "scale"
}

func restateScale(cfg msgpack.EncodedJSON) {
	cfg["orientation"] = verticalScale
	narrowScaleBar(cfg)
}

// narrowScaleBar takes the gutter off cfg's width. Hidden ticks reserved none.
func narrowScaleBar(cfg msgpack.EncodedJSON) {
	if indicator, ok := cfg["indicator"].(map[string]any); ok {
		if shown, ok := indicator["showScale"].(bool); ok && !shown {
			return
		}
	}
	dims, ok := cfg["dimensions"].(map[string]any)
	if !ok {
		return
	}
	width, ok := dims["width"].(float64)
	if !ok {
		return
	}
	dims["width"] = math.Max(0, width-scaleGutter)
}

// ScaleMigration restates the axis and bar width of every stored v0.57 scale.
var ScaleMigration = migrate.NewEntry(
	"v58_scale_geometry",
	func(_ context.Context, s Schematic) (Schematic, error) {
		for _, cfg := range s.Configs {
			if isScale(cfg) {
				restateScale(cfg)
			}
		}
		return s, nil
	},
)
