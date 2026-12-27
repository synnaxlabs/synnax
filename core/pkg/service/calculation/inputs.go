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
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/calculation/compiler"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/channel/resolver"
	"github.com/synnaxlabs/synnax/pkg/service/project"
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

// newAnalyzer returns an analyzer that resolves channels through symbols, as
// compiler.NewAnalyzer takes it, reads folders through snap, and records the reads of
// the channels that each analysis keeps in lookups. lookups may be nil when no caller
// checks the reads again.
func (s *Service) newAnalyzer(
	snap gorp.Snapshot,
	symbols func(reader *project.Key) arc.SymbolResolver,
	lookups *resolver.Lookups,
) *compiler.Analyzer {
	return compiler.NewAnalyzer(symbols, snap).WithChannels(s.channels, lookups)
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
	visited := set.New(outputs...)
	level, err := s.Outputs(ctx, snap, visited.Slice()...)
	if err != nil || len(level) == 0 {
		return nil, err
	}
	var inputs channel.Keys
	analyzer := s.newAnalyzer(snap, resolver.ByReader(s.channels, snap), nil)
	for len(level) > 0 {
		var next channel.Keys
		for _, c := range level {
			reads, err := s.calculationReads(ctx, snap, analyzer, c)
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

// calculationReads returns the channels that c reads, as analyze resolves them, and the
// channels that reset its operations.
func (s *Service) calculationReads(
	ctx context.Context,
	snap gorp.Snapshot,
	analyzer *compiler.Analyzer,
	c Calculation,
) (channel.Keys, error) {
	result, err := s.analyze(ctx, snap, analyzer, c)
	if err != nil {
		return nil, err
	}
	return append(result.Deps, resets(c.Operations)...), nil
}

// analyze returns what an analysis of the expression of c resolved. The analysis keeps
// the stored reads of c, which can be empty after an upgrade. An expression that fails
// analysis is no error.
func (s *Service) analyze(
	ctx context.Context,
	snap gorp.Snapshot,
	analyzer *compiler.Analyzer,
	c Calculation,
) (compiler.AnalysisResult, error) {
	result, err := s.analyzeStored(ctx, snap, analyzer, c)
	if _, ok := errors.AsType[*diagnostics.Diagnostics](err); err != nil && !ok {
		return compiler.AnalysisResult{}, err
	}
	return result, nil
}

// analyzeStored analyzes the expression of c, whose output snap holds, as a compile of
// c does.
func (s *Service) analyzeStored(
	ctx context.Context,
	snap gorp.Snapshot,
	analyzer *compiler.Analyzer,
	c Calculation,
) (compiler.AnalysisResult, error) {
	output, err := s.output(ctx, snap, c)
	if err != nil {
		return compiler.AnalysisResult{}, err
	}
	return analyzer.AnalyzeExpression(
		ctx,
		output,
		c.Expression,
		compiler.HasDerivative(c.Operations),
		c.Reads...,
	)
}

// output returns the channel that c writes as snap holds it.
func (s *Service) output(
	ctx context.Context,
	snap gorp.Snapshot,
	c Calculation,
) (channel.Channel, error) {
	var output channel.Channel
	err := s.channels.NewRetrieve().
		Where(channel.MatchKeys(c.Output)).
		Entry(&output).
		Exec(ctx, snap)
	return output, err
}
