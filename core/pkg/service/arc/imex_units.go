// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package arc

import (
	"context"
	"slices"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channelversions "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v3"
	"github.com/synnaxlabs/x/set"
)

// exportUnits returns the units that the file of the Arc with base b names.
func (s *Service) exportUnits(
	ctx context.Context,
	snap gorp.Snapshot,
	b Base,
) ([]channelversions.FileUnit, error) {
	return s.cfg.Channel.FileUnits(
		ctx, snap, heldChannels{params: s.params}.all(b), b.Units,
	)
}

// unitsOfFile returns the units of a, the Arc of a file that names file. prev is the
// stored Arc that the file changes, or nil for a new one. A channel of prev that file
// does not name keeps its unit, and any other one has the unit of a.
func (s *Service) unitsOfFile(
	ctx context.Context,
	tx gorp.Tx,
	a Arc,
	file []channelversions.FileUnit,
	prev *Arc,
) ([]channel.UnitUse, error) {
	var (
		stored = a.Base().Units
		held   []channel.Key
		err    error
	)
	if prev != nil {
		if held, err = s.sourceChannels(ctx, tx, *prev); err != nil {
			return nil, err
		}
		added := lo.Reject(stored, func(u channel.UnitUse, _ int) bool {
			return slices.Contains(held, u.Channel)
		})
		stored = slices.Concat(prev.Base().Units, added)
	}
	return s.cfg.Channel.NewWriter(tx).UsesOfFile(ctx, file, stored, held)
}

// unitsOfOldFile returns the units of a, the Arc of a file from before channels had
// units. a ignores the unit of each channel that it names.
func (s *Service) unitsOfOldFile(
	ctx context.Context,
	tx gorp.Tx,
	a Arc,
) ([]channel.UnitUse, error) {
	keys, err := s.sourceChannels(ctx, tx, a)
	if err != nil {
		return nil, err
	}
	file := lo.Map(keys, func(k channel.Key, _ int) channelversions.FileUnit {
		return channelversions.FileUnit{Channel: k}
	})
	return s.cfg.Channel.NewWriter(tx).UsesOfFile(ctx, file, nil, nil)
}

// sourceChannels returns the channels that the source of a names. The lists of a can
// lack some of them, since the Core fills the lists at the first compile of a.
func (s *Service) sourceChannels(
	ctx context.Context,
	snap gorp.Snapshot,
	a Arc,
) ([]channel.Key, error) {
	named, err := s.namedBy(ctx, snap, a, make(set.Set[Key]))
	return lo.Union(heldChannels{params: s.params}.all(a.Base()), named), err
}
