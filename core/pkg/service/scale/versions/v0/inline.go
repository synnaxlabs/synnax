// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package v0 holds the version 0 scale, the current one, and lifts the scales that task
// configs held inline before scales were records.
package v0

import (
	"cmp"
	"context"
	"encoding/json/v2"
	"slices"
	"uuid"

	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/gorp/migrate"
	task "github.com/synnaxlabs/synnax/pkg/service/task/versions/v2"
	curve "github.com/synnaxlabs/x/curve/versions/v0"
	"github.com/synnaxlabs/x/errors"
	spatial "github.com/synnaxlabs/x/spatial/versions/v0"
)

// NewInline returns old, the scale that a task config held for its channel with the
// given key. It returns false when old applies no scaling.
func NewInline(channel string, old task.Scale) (Inline, bool) {
	if old.Variant == nil {
		return Inline{}, false
	}
	if _, none := old.Variant.(task.NoneScale); none {
		return Inline{}, false
	}
	return Inline{Channel: channel, Curve: curveOf(old)}, true
}

// Add adds old, the scale that a task config held for its channel with the given key.
// It adds nothing when old applies no scaling.
func (l *InlineList) Add(channel string, old task.Scale) {
	if in, ok := NewInline(channel, old); ok {
		l.Scales = append(l.Scales, in)
	}
}

// OrNil returns l, or nil when it holds no scale.
func (l InlineList) OrNil() *InlineList {
	if len(l.Scales) == 0 {
		return nil
	}
	return &l
}

// curveOf returns the curve that gives the same values as old, or nil when old was not
// finished and so gives none. It puts the points of a table in order of reading, and
// the two points of a map too, which leaves its line the same.
func curveOf(old task.Scale) *curve.Curve {
	var c curve.Curve
	switch s := old.Variant.(type) {
	case task.LinearScale:
		c.Variant = curve.LinearCurve{Slope: s.Slope, Offset: s.Offset}
	case task.MapScale:
		m := curve.MapCurve{
			PreScaled: spatial.ClosedBounds{
				Lower: s.PreScaledMin,
				Upper: s.PreScaledMax,
			},
			Scaled: spatial.Endpoints{Lower: s.ScaledMin, Upper: s.ScaledMax},
		}
		if s.PreScaledMin > s.PreScaledMax {
			m.PreScaled.Lower, m.PreScaled.Upper = m.PreScaled.Upper, m.PreScaled.Lower
			m.Scaled.Lower, m.Scaled.Upper = m.Scaled.Upper, m.Scaled.Lower
		}
		c.Variant = m
	case task.PolynomialScale:
		c.Variant = curve.PolynomialCurve{Coeffs: s.Coeffs}
	case task.TableScale:
		if len(s.PreScaledVals) != len(s.ScaledVals) {
			return nil
		}
		points := lo.Map(s.PreScaledVals, func(v float64, i int) curve.Breakpoint {
			return curve.Breakpoint{PreScaled: v, Scaled: s.ScaledVals[i]}
		})
		slices.SortStableFunc(points, func(a, b curve.Breakpoint) int {
			return cmp.Compare(a.PreScaled, b.PreScaled)
		})
		c.Variant = curve.TableCurve{Breakpoints: points}
	}
	if c.Validate() != nil {
		return nil
	}
	return &c
}

// NewStageMigration returns the migration named name that stages the scales that
// scalesOf returns for each stored config, as JSON under prefix plus the config key. It
// must run before the migration that drops them from the config. Then a
// config.StagedMigration moves them into records.
func NewStageMigration[T any, E interface {
	*T
	gorp.Entry[uuid.UUID]
}](name, prefix string, scalesOf func(T) *InlineList) gorp.Migration {
	return migrate.New(
		name,
		func(ctx context.Context, tx gorp.Tx, _ alamos.Instrumentation) error {
			var olds []T
			if err := gorp.BindValues(gorp.NewRetrieve[uuid.UUID, E](), &olds).
				Exec(ctx, tx); err != nil {
				return err
			}
			for i, old := range olds {
				scales := scalesOf(old)
				if scales == nil {
					continue
				}
				key := E(&olds[i]).GorpKey().String()
				b, err := json.Marshal(scales)
				if err != nil {
					return errors.Wrapf(err, "config %s", key)
				}
				if err := tx.Set(ctx, []byte(prefix+key), b); err != nil {
					return err
				}
			}
			return nil
		},
	)
}
