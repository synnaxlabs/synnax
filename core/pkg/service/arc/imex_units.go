// Copyright 2026 Synnax Labs, Inc.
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
	"maps"
	"slices"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/channel/resolver"
	channelversions "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v3"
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
// stored Arc that the file changes, or nil for a new one. A channel that only a names
// and that gets no unit from the file had none there, or the file is from before files
// named units, so the numbers are in the first unit of the channel.
func (s *Service) unitsOfFile(
	ctx context.Context,
	tx gorp.Tx,
	a Arc,
	file []channelversions.FileUnit,
	prev *Arc,
) ([]channel.UnitUse, error) {
	var (
		stored []channel.UnitUse
		held   []channel.Key
	)
	if prev != nil {
		b := prev.Base()
		// The Core lists the channels of an Arc at its first compile, which can be
		// later.
		named, err := s.sourceChannels(ctx, tx, *prev)
		if err != nil {
			return nil, err
		}
		stored = b.Units
		held = append(heldChannels{params: s.params}.all(b), named...)
	}
	uses, settled, err := s.cfg.Channel.NewWriter(tx).
		UsesOfFile(ctx, file, stored, held)
	if err != nil {
		return nil, err
	}
	b := a.Base()
	b.Units = uses
	if src, ok := b.Source.Variant.(TextSource); ok {
		b.Source.Variant = withDocument(src)
	}
	a.SetBase(b)
	used, err := s.sourceChannels(ctx, tx, a)
	if err != nil {
		return nil, err
	}
	return s.cfg.Channel.PinFirstUnits(ctx, tx, uses, lo.Without(used, settled...))
}

// sourceChannels returns the channels that the source of a names. The Core need not
// hold a, and a need not compile.
func (s *Service) sourceChannels(
	ctx context.Context,
	snap gorp.Snapshot,
	a Arc,
) ([]channel.Key, error) {
	scope, err := s.checkedRoot(
		ctx, snap, new(resolver.Lookups), a.Base(), unitView{},
	)
	if err != nil {
		return nil, err
	}
	// scope collects the names that the analysis looks up, also when it fails.
	analyzeSource(ctx, scope.root, a)
	return slices.Collect(maps.Keys(scope.named)), ctx.Err()
}
