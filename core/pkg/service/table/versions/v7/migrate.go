// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package v7 holds the version 7 format of a table, which is the current format. The
// Core stores and exports tables in it, and its migration upgrades version 6 tables to
// it.
package v7

import (
	"context"
	"fmt"
	"math"

	"github.com/synnaxlabs/gorp/migrate"
	servicecolor "github.com/synnaxlabs/synnax/pkg/service/color/versions/v0"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	v6 "github.com/synnaxlabs/synnax/pkg/service/table/versions/v6"
	text "github.com/synnaxlabs/synnax/pkg/service/text/versions/v0"
	vis "github.com/synnaxlabs/synnax/pkg/service/vis/versions/v0"
	oldcolor "github.com/synnaxlabs/x/color/versions/v2"
	xcolor "github.com/synnaxlabs/x/color/versions/v3"
	spatial "github.com/synnaxlabs/x/spatial/versions/v0"
	telem "github.com/synnaxlabs/x/telem/versions/v0"
)

// MigrateTable lifts a v6 table to v7, which stores each cell color as a reference and
// each staleness timeout as a span. The table always shows its gridlines, as v6 did.
func MigrateTable(ctx context.Context, old v6.Table) (Table, error) {
	t, err := autoMigrateTable(ctx, old)
	if err != nil {
		return Table{}, err
	}
	t.Gridlines = GridlinesAlways
	return t, nil
}

// Migration lifts stored tables from v6 to v7.
var Migration = migrate.NewEntry("v63_color_ref", MigrateTable)

// MigrateRow lifts a v6 row to v7.
func MigrateRow(ctx context.Context, old v6.Row) (Row, error) {
	return autoMigrateRow(ctx, old)
}

// MigrateCell lifts a v6 cell to v7, which holds the fill and the alignment on the cell
// and not in its config. A value cell with redline bands loses its fill: v6 painted it
// only below the lowest band, and v7 paints a fill behind the whole cell.
func MigrateCell(ctx context.Context, old v6.Cell) (Cell, error) {
	c, err := autoMigrateCell(ctx, old)
	if err != nil {
		return Cell{}, err
	}
	switch o := old.Config.Variant.(type) {
	case v6.TextCellConfig:
		c.FillColor = fixed(o.FillColor)
		c.Align = migrateAlign(o.Align)
	case v6.ValueCellConfig:
		if len(o.Redline.Bands) == 0 {
			c.FillColor = fixed(o.FillColor)
		}
	}
	return c, nil
}

// migrateAlign returns the place of a text that v6 aligned with a. Stretched text drew
// at the left, and an absent place centers it.
func migrateAlign(a v6.FlexAlignment) *spatial.LocationXY {
	at := spatial.LocationXY{Y: spatial.YCenterLocationCenter}
	switch a {
	case v6.FlexAlignmentStart, v6.FlexAlignmentStretch:
		at.X = spatial.XCenterLocationLeft
	case v6.FlexAlignmentEnd:
		at.X = spatial.XCenterLocationRight
	case v6.FlexAlignmentCenter:
		fallthrough
	default:
		return nil
	}
	return &at
}

// MigrateCellConfig lifts a v6 cell config to v7. Each color becomes a fixed color, and
// an absent color stays absent. The level and the weight of a text become a fixed size
// and weight. A value cell becomes a readout; see migrateValue.
func MigrateCellConfig(ctx context.Context, old v6.CellConfig) (CellConfig, error) {
	if o, ok := old.Variant.(v6.ValueCellConfig); ok {
		readout, err := migrateValue(ctx, o)
		if err != nil {
			return CellConfig{}, err
		}
		return CellConfig{Variant: readout}, nil
	}
	c, err := autoMigrateCellConfig(ctx, old)
	if err != nil {
		return CellConfig{}, err
	}
	if o, ok := old.Variant.(v6.TextCellConfig); ok {
		v := as[TextCellConfig](c.Variant)
		v.TextColor = fixed(o.TextColor)
		v.TextStyle = migrateTextStyle(o)
		c.Variant = v
	}
	return c, nil
}

// migrateTextStyle returns the size at which v6 drew the level of a text cell, with the
// weight that the cell stored, rounded. A weight that is not in 1 through 1000 becomes
// 400.
func migrateTextStyle(old v6.TextCellConfig) text.Ref {
	f := as[text.FixedRef](text.FromCanvasLevel(old.Level).Variant)
	if old.Weight >= 1 && old.Weight <= 1000 {
		f.Weight = uint16(math.Round(old.Weight))
	}
	return text.Ref{Variant: f}
}

// migrateValue lifts a v6 value cell to a readout. A staleness timeout in seconds
// becomes a span of at least 1 second. The old default of 5 seconds, or a timeout that
// is not a positive number, becomes the new default. A rolling average clamps to 1
// through 65535, and a precision clamps to 0 through 17. The staleness color goes, as a
// stale readout shows a badge. The readout gets a hidden sparkline with the default
// settings.
func migrateValue(
	ctx context.Context,
	old v6.ValueCellConfig,
) (ReadoutCellConfig, error) {
	redline, err := xcolor.MigrateScale(ctx, old.Redline)
	if err != nil {
		return ReadoutCellConfig{}, err
	}
	r := ReadoutCellConfig{
		Channel:          old.Channel,
		RollingAverage:   uint16(min(max(old.RollingAverage, 1), math.MaxUint16)),
		Precision:        migratePrecision(old.Precision),
		Notation:         old.Notation,
		StalenessTimeout: migrateStalenessTimeout(old.StalenessTimeout),
		Units:            old.Units,
		Redline:          redline,
		TextColor:        fixed(old.TextColor),
		TextStyle:        text.FromCanvasLevel(old.Level),
	}
	r.Sparkline.SetDefaults()
	return r, nil
}

// as returns a migrated variant as a T. It panics when v is not a T, since a generated
// migration keeps each variant's kind.
func as[T any](v any) T {
	t, ok := v.(T)
	if !ok {
		panic(fmt.Sprintf("migrated variant is a %T, not a %T", v, t))
	}
	return t
}

func fixed(c *oldcolor.Color) *servicecolor.Ref {
	if c == nil {
		return nil
	}
	return &servicecolor.Ref{Variant: servicecolor.FixedRef{Value: *c}}
}

func migratePrecision(p *int32) *uint8 {
	if p == nil {
		return nil
	}
	return new(uint8(min(max(*p, 0), 17)))
}

// maxStalenessTimeout is the largest span a JavaScript number holds exactly.
const maxStalenessTimeout telem.TimeSpan = 1<<53 - 1

func migrateStalenessTimeout(seconds float64) telem.TimeSpan {
	if math.IsNaN(seconds) || seconds <= 0 {
		return vis.MigrateStalenessTimeout(5 * telem.Second)
	}
	ns := math.Round(max(seconds, 1) * float64(telem.Second))
	return vis.MigrateStalenessTimeout(
		telem.TimeSpan(min(ns, float64(maxStalenessTimeout))),
	)
}

// NameMigration corrects the name of each stored table that breaks the rule of
// resource.Name.
var NameMigration = resource.NewNameMigration[Key](
	"Table",
	func(t *Table) string { return t.Name },
	func(t *Table, name string) { t.Name = name },
)
