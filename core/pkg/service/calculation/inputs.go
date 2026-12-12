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

	"github.com/synnaxlabs/arc"
	"github.com/synnaxlabs/arc/parser"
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

// pending is a stored calculation in the form that a walk of its reads needs.
type pending struct {
	// Output holds only the key of the channel that the calculation writes.
	Output     channel.Channel
	Expression string
	Operations []Operation
}

// newAnalyzer returns an analyzer that resolves channels through symbols.
func (s *Service) newAnalyzer(symbols arc.SymbolResolver) *compiler.Analyzer {
	return compiler.NewAnalyzer(
		symbols,
		parser.Config{AllowDashedNames: resolver.AllowDashedNames(s.channels)},
	)
}

// Inputs returns the stored channels that the calculations of outputs read, directly or
// through other calculations, and the channels that reset their operations. A
// calculation whose expression fails analysis reads the channels that it resolved.
// Inputs returns the error of a channel read that fails, and reads through snap.
func (s *Service) Inputs(
	ctx context.Context,
	snap gorp.Snapshot,
	outputs channel.Keys,
) (channel.Keys, error) {
	var (
		visited = set.New[channel.Key]()
		inputs  channel.Keys
	)
	var stored channel.Keys
	for _, k := range outputs {
		if !visited.Contains(k) {
			visited.Add(k)
			stored = append(stored, k)
		}
	}
	level, err := s.pendingOf(ctx, snap, stored)
	if err != nil {
		return nil, err
	}
	if len(level) == 0 {
		return nil, nil
	}
	analyzer := s.newAnalyzer(resolver.New(s.channels, snap))
	for len(level) > 0 {
		var next channel.Keys
		for _, p := range level {
			reads, err := calculationReads(ctx, analyzer, p)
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
		if level, err = s.pendingOf(ctx, snap, next); err != nil {
			return nil, err
		}
	}
	return inputs.Unique(), nil
}

// pendingOf returns the calculation that writes each of keys, as snap sees it.
func (s *Service) pendingOf(
	ctx context.Context,
	snap gorp.Snapshot,
	keys channel.Keys,
) ([]pending, error) {
	calcs, err := s.Outputs(ctx, snap, keys...)
	if err != nil || len(calcs) == 0 {
		return nil, err
	}
	level := make([]pending, 0, len(calcs))
	for output, c := range calcs {
		level = append(level, pending{
			Output: channel.Channel{
				Leaseholder: output.Lease(),
				LocalKey:    output.LocalKey(),
			},
			Expression: c.Expression,
			Operations: c.Operations,
		})
	}
	return level, nil
}

// calculationReads returns the channels that p reads, and the channels that reset its
// operations. When its expression fails analysis, it returns the channels the analysis
// resolved.
func calculationReads(
	ctx context.Context,
	analyzer *compiler.Analyzer,
	p pending,
) (channel.Keys, error) {
	result, err := analyzer.AnalyzeExpression(
		ctx,
		p.Output,
		p.Expression,
		compiler.HasDerivative(p.Operations),
	)
	if _, ok := errors.AsType[*diagnostics.Diagnostics](err); err != nil && !ok {
		return nil, err
	}
	return append(result.Deps, resets(p.Operations)...), nil
}
