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
	"iter"
	"slices"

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

// Resets returns the reset channel of each windowed operation of ops that has one.
func Resets(ops []Operation) []channel.Key {
	var keys []channel.Key
	for _, op := range ops {
		if w := WindowOf(op); w.Reset != nil {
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

// reading is a calculation with what its text and its operations read.
type reading struct {
	Calculation
	result compiler.AnalysisResult
	// reads holds the channels that the expression reads, as analyze resolves them, and
	// the channels that reset the operations.
	reads channel.Keys
}

// walk yields each calculation that writes one of outputs, or that such a calculation
// reads through any number of others. It yields each one once, in the order of its
// distance to outputs, and stops at the first error.
func (s *Service) walk(
	ctx context.Context,
	snap gorp.Snapshot,
	analyzer *compiler.Analyzer,
	outputs channel.Keys,
) iter.Seq2[reading, error] {
	return func(yield func(reading, error) bool) {
		visited := set.New(outputs...)
		for level := outputs.Unique(); len(level) > 0; {
			calcs, err := s.Outputs(ctx, snap, level...)
			if err != nil {
				yield(reading{}, err)
				return
			}
			var next channel.Keys
			for _, key := range level {
				c, ok := calcs[key]
				if !ok {
					continue
				}
				result, err := s.analyze(ctx, snap, analyzer, c)
				r := reading{
					Calculation: c,
					result:      result,
					reads:       slices.Concat(result.Deps, Resets(c.Operations)),
				}
				if !yield(r, err) || err != nil {
					return
				}
				for _, k := range r.reads {
					if !visited.Contains(k) {
						visited.Add(k)
						next = append(next, k)
					}
				}
			}
			level = next
		}
	}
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
	analyzer := s.newAnalyzer(snap, resolver.ByReader(s.channels, snap), nil)
	var inputs channel.Keys
	for r, err := range s.walk(ctx, snap, analyzer, outputs) {
		if err != nil {
			return nil, err
		}
		inputs = append(inputs, r.reads...)
	}
	return inputs.Unique(), nil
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
