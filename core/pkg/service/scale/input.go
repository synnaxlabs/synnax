// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package scale

import (
	"context"
	"encoding/json/v2"

	"github.com/samber/lo"
	"github.com/synnaxlabs/arc/analyzer/units"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/x/content"
	"github.com/synnaxlabs/x/validate"
)

// HashedTables returns the tables of the records that Service.Hash reads.
func HashedTables() []string { return []string{tableName} }

// Hash writes to h the curve and the input unit of each scale with keys, read through
// snap, so an edit to either changes the hash. The rest of a scale does not change what
// a task writes, so an edit to it does not. For a key that no scale has, it writes only
// that the scale is absent.
func (s *Service) Hash(
	ctx context.Context,
	snap gorp.Snapshot,
	h *content.Hash,
	keys ...Key,
) error {
	scales, err := s.byKey(ctx, snap, keys)
	if err != nil {
		return err
	}
	for _, key := range keys {
		sc, ok := scales[key]
		h.Bool(ok)
		if !ok {
			continue
		}
		b, err := json.Marshal(sc.Curve, json.Deterministic(true))
		if err != nil {
			return err
		}
		h.Bytes(b)
		h.String(sc.InputUnit)
	}
	return nil
}

// Input is an input of a task that uses a scale, or an output, which uses it backwards.
type Input struct {
	// Name names the input or the output in an error, such as port AIN0.
	Name string
	// Unit is the unit of the port, or empty when it is not known.
	Unit string
	// Scale is the key of the scale.
	Scale Key
}

// CheckUnits returns an error wrapping validate.ErrValidation when an input of inputs
// is in another unit than its scale, read through snap, takes. An empty unit, and text
// that is not the name of a unit, pass. So does a scale that does not exist, which the
// reference check of a write reports.
func (s *Service) CheckUnits(
	ctx context.Context,
	snap gorp.Snapshot,
	inputs []Input,
) error {
	scales, err := s.byKey(ctx, snap, lo.Map(inputs, func(in Input, _ int) Key {
		return in.Scale
	}))
	if err != nil {
		return err
	}
	for _, in := range inputs {
		if sc := scales[in.Scale]; differ(in.Unit, sc.InputUnit) {
			return validate.Errorf(
				"%s is in %s, but its scale %q takes %s",
				in.Name, in.Unit, sc.Name, sc.InputUnit,
			)
		}
	}
	return nil
}

// differ reports whether a and b both name a unit, and not the same one.
func differ(a, b string) bool {
	ua, ok := units.Resolve(a)
	if !ok {
		return false
	}
	ub, ok := units.Resolve(b)
	return ok && (ua.Dimensions != ub.Dimensions || ua.Scale != ub.Scale)
}

func (s *Service) byKey(
	ctx context.Context,
	snap gorp.Snapshot,
	keys []Key,
) (map[Key]Scale, error) {
	if len(keys) == 0 {
		return nil, nil
	}
	var found []Scale
	if err := s.NewRetrieve().
		Where(MatchKeys(lo.Uniq(keys)...)).
		SkipMissingKeys().
		Entries(&found).
		Exec(ctx, snap); err != nil {
		return nil, err
	}
	return lo.KeyBy(found, func(sc Scale) Key { return sc.Key }), nil
}
