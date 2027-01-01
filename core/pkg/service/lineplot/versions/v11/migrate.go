// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package v11 holds the version 11 format of a line plot, which is the current format.
// The Core stores and exports line plots in it, and its migration upgrades version 10
// line plots to it.
package v11

import (
	"context"
	"math"
	"slices"

	"github.com/synnaxlabs/gorp/migrate"
	v10 "github.com/synnaxlabs/synnax/pkg/service/lineplot/versions/v10"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	text "github.com/synnaxlabs/synnax/pkg/service/text/versions/v0"
	xmath "github.com/synnaxlabs/x/math"
	spatial "github.com/synnaxlabs/x/spatial/versions/v0"
)

// MigrateLinePlot migrates old to v11. It drops each repeated range reference and the
// x2 channel, axis, and rules. Each line keeps its key.
func MigrateLinePlot(ctx context.Context, old v10.LinePlot) (LinePlot, error) {
	old.Lines = slices.DeleteFunc(slices.Clone(old.Lines), func(l v10.Line) bool {
		return l.XChannel != old.Channels.X1
	})
	old.Rules = slices.DeleteFunc(slices.Clone(old.Rules), func(r v10.Rule) bool {
		return r.Axis == v10.AxisKeyX2
	})
	lp, err := autoMigrateLinePlot(ctx, old)
	if err != nil {
		return LinePlot{}, err
	}
	lp.Ranges = UniqueRanges(lp.Ranges)
	lp.Lines = ReconcileLines(lp.Key, lp.Channels, lp.Lines)
	return lp, nil
}

// MigrateTitle migrates old to v11. The title keeps the size and the weight that its
// level gave it.
func MigrateTitle(ctx context.Context, old v10.Title) (Title, error) {
	t, err := autoMigrateTitle(ctx, old)
	if err != nil {
		return Title{}, err
	}
	t.TextStyle = text.FromPageLevel(old.Level)
	return t, nil
}

// MigrateChannels migrates old to v11. An x1 channel of 0 becomes absent.
func MigrateChannels(ctx context.Context, old v10.Channels) (Channels, error) {
	c, err := autoMigrateChannels(ctx, old)
	if err != nil {
		return Channels{}, err
	}
	if old.X1 != 0 {
		c.X1 = &old.X1
	}
	return c, nil
}

// MigrateLine migrates old to v11.
func MigrateLine(ctx context.Context, old v10.Line) (Line, error) {
	return autoMigrateLine(ctx, old)
}

// MigrateRule migrates old to v11.
func MigrateRule(ctx context.Context, old v10.Rule) (Rule, error) {
	return autoMigrateRule(ctx, old)
}

// MigrateAxes migrates old to v11. The x1 axis plots against values when its tick
// type is linear, and against absolute time otherwise. The Core fixes a kind that
// does not match the x1 channel when it opens the line plot service. Each label keeps
// the size and the weight that its level gave it. A tick spacing below the least of its
// axis rises to that least.
func MigrateAxes(_ context.Context, old v10.Axes) (Axes, error) {
	var a Axes
	a.SetDefaults()
	x := old.X1
	a.X1.Label, a.X1.LabelDirection = x.Label, x.LabelDirection
	a.X1.LabelStyle = text.FromPageLevel(x.LabelLevel)
	a.X1.TickSpacing = migrateTickSpacing(x.TickSpacing, 50)
	a.X1.Bounds, a.X1.ManualBounds = migrateBounds(x)
	if x.Type != nil && *x.Type == v10.TickTypeLinear {
		a.X1.Kind = XAxisKind{Variant: ValueXAxisKind{}}
	}
	for _, y := range []struct {
		to   *YAxis
		from v10.Axis
	}{{&a.Y1, old.Y1}, {&a.Y2, old.Y2}, {&a.Y3, old.Y3}, {&a.Y4, old.Y4}} {
		f := y.from
		y.to.Label, y.to.LabelDirection = f.Label, f.LabelDirection
		y.to.LabelStyle = text.FromPageLevel(f.LabelLevel)
		y.to.TickSpacing = migrateTickSpacing(f.TickSpacing, 15)
		y.to.Bounds, y.to.ManualBounds = migrateBounds(f)
	}
	return a, nil
}

// migrateTickSpacing returns old, or least when old is smaller or not finite.
func migrateTickSpacing(old, least float64) float64 {
	if !xmath.Finite(old) {
		return least
	}
	return max(old, least)
}

// migrateBounds returns the bounds of old in v11. Only a manual edge gives the bounds
// meaning, so an axis with no manual edge keeps no bounds. A single manual edge keeps
// its value, and the auto edge moves where needed to keep the pair valid. Two manual
// edges swap when reversed, and return to auto when equal.
func migrateBounds(old v10.Axis) (*spatial.ClosedBounds, ManualBounds) {
	lower, upper := old.Bounds.Lower, old.Bounds.Upper
	m := old.ManualBounds
	switch {
	case !m.Lower && !m.Upper:
		return nil, m
	case m.Lower && m.Upper && lower == upper:
		return nil, ManualBounds{}
	case m.Lower && m.Upper:
		lower, upper = min(lower, upper), max(lower, upper)
	case m.Lower && upper <= lower:
		upper = lower + step(lower)
	case m.Upper && lower >= upper:
		lower = upper - step(upper)
	}
	return &spatial.ClosedBounds{Lower: lower, Upper: upper}, m
}

var Migration = migrate.NewEntry("v63_lineplot_range_compare", MigrateLinePlot)

// step returns an amount that changes v when added to it. A step of 1 is lost above
// 2^53, which nanosecond timestamps pass.
func step(v float64) float64 { return max(1, math.Abs(v)*0x1p-51) }

// NameMigration corrects the name of each stored line plot that breaks the rule of
// resource.Name.
var NameMigration = resource.NewNameMigration[Key](
	"Line plot",
	func(p *LinePlot) string { return p.Name },
	func(p *LinePlot, name string) { p.Name = name },
)
