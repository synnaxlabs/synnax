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

// unitsOfFile returns the units of a, the Arc of a file with fields. prev is the stored
// Arc that the file changes, or nil for a new one. A channel of prev that the file does
// not name keeps its unit. Any other channel of an old file had none, so a ignores it.
func (s *Service) unitsOfFile(
	ctx context.Context,
	tx gorp.Tx,
	a Arc,
	fields treeFields,
	prev *Arc,
) ([]channel.UnitUse, error) {
	var (
		file   = fields.units
		stored []channel.UnitUse
		held   []channel.Key
		err    error
	)
	if prev != nil {
		stored = prev.Base().Units
		if held, err = s.sourceChannels(ctx, tx, *prev); err != nil {
			return nil, err
		}
	}
	if fields.old {
		named, err := s.sourceChannels(ctx, tx, a)
		if err != nil {
			return nil, err
		}
		for _, key := range lo.Without(named, held...) {
			file = append(file, channelversions.FileUnit{Channel: key})
		}
	}
	return s.cfg.Channel.NewWriter(tx).UsesOfFile(ctx, file, stored, held)
}

// sourceChannels returns the channels that the source of a names. The lists of a can
// lack some of them, since the Core fills the lists at the first compile of a.
func (s *Service) sourceChannels(
	ctx context.Context,
	snap gorp.Snapshot,
	a Arc,
) ([]channel.Key, error) {
	named, err := s.namedBy(ctx, snap, a, make(set.Set[Key]))
	if err != nil {
		return nil, err
	}
	return lo.Union(heldChannels{params: s.params}.all(a.Base()), named), nil
}
