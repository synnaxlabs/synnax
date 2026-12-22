// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package calculation

import (
	"context"

	"github.com/samber/lo"
	"github.com/synnaxlabs/arc"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/calculation/compiler"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/channel/resolver"
	"github.com/synnaxlabs/x/diagnostics"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
)

// resets returns the reset channel of each windowed operation of ops that has one.
func resets(ops []Operation) []channel.Key {
	var keys []channel.Key
	for _, op := range ops {
		if w := windowOf(op); w.Reset != nil {
			keys = append(keys, *w.Reset)
		}
	}
	return keys
}

// newAnalyzer returns an analyzer that resolves channels through symbols, reads folders
// through snap, and records the reads of the channels that each analysis keeps in
// lookups. lookups may be nil when no caller checks the reads again.
func (s *Service) newAnalyzer(
	snap gorp.Snapshot,
	symbols arc.SymbolResolver,
	lookups *resolver.Lookups,
) *compiler.Analyzer {
	return compiler.NewAnalyzer(symbols, snap).WithChannels(s.channels, lookups)
}

// Inputs returns the stored channels that the calculations of outputs read, directly or
// through other calculations, and the channels that reset their operations. A
// calculation whose expression fails analysis reads the channels that it resolved.
// It does not follow the calculations of stops. Inputs returns the error of a channel
// read that fails, and reads through snap.
func (s *Service) Inputs(
	ctx context.Context,
	snap gorp.Snapshot,
	outputs channel.Keys,
	stops ...channel.Key,
) (channel.Keys, error) {
	visited := set.New(stops...)
	outputs = lo.Filter(outputs.Unique(), func(k channel.Key, _ int) bool {
		return !visited.Contains(k)
	})
	visited.Add(outputs...)
	level, err := s.Outputs(ctx, snap, outputs...)
	if err != nil || len(level) == 0 {
		return nil, err
	}
	var inputs channel.Keys
	analyzer := s.newAnalyzer(snap, resolver.New(s.channels, snap), nil)
	for len(level) > 0 {
		var next channel.Keys
		for _, c := range level {
			reads, err := calculationReads(ctx, analyzer, c)
			if err != nil {
				return nil, err
			}
			for _, k := range reads {
				inputs = append(inputs, k)
				if !visited.Contains(k) {
					visited.Add(k)
					next = append(next, k)
				}
			}
		}
		if level, err = s.Outputs(ctx, snap, next...); err != nil {
			return nil, err
		}
	}
	return inputs.Unique(), nil
}

// calculationReads returns the channels that c reads, as expressionReads does, and the
// channels that reset its operations.
func calculationReads(
	ctx context.Context,
	analyzer *compiler.Analyzer,
	c Calculation,
) (channel.Keys, error) {
	reads, err := expressionReads(ctx, analyzer, c)
	return append(reads, resets(c.Operations)...), err
}

// expressionReads returns the channels that the expression of c reads. The analysis
// keeps the stored reads of c, which can be empty after an upgrade. When the expression
// fails analysis, it returns the channels the analysis resolved.
func expressionReads(
	ctx context.Context,
	analyzer *compiler.Analyzer,
	c Calculation,
) (channel.Keys, error) {
	result, err := analyzer.AnalyzeExpression(
		ctx,
		channel.Channel{Leaseholder: c.Output.Lease(), LocalKey: c.Output.LocalKey()},
		c.Expression,
		compiler.HasDerivative(c.Operations),
		c.Reads...,
	)
	if _, ok := errors.AsType[*diagnostics.Diagnostics](err); err != nil && !ok {
		return nil, err
	}
	return result.Deps, nil
}
