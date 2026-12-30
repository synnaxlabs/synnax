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

	"github.com/synnaxlabs/arc"
	"github.com/synnaxlabs/arc/analyzer/codes"
	"github.com/synnaxlabs/arc/graph"
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/symbol"
	arctext "github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/channel/resolver"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/diagnostics"
	"go.lsp.dev/protocol"
)

// AdoptUnits makes each Arc that uses a channel of labels which gets its first unit
// ignore that unit. The Arc has numbers from before the unit, so a unit in its text,
// such as 50psi beside a channel in bar, would change what it does. An Arc that keep
// accepts does not change, and nil keep accepts none.
func (s *Service) AdoptUnits(
	ctx context.Context,
	tx gorp.Tx,
	labels map[channel.Key]channel.UnitLabel,
	keep func(holder gorp.Target) bool,
) error {
	first := channel.FirstUnits(labels)
	if len(first) == 0 {
		return nil
	}
	keys := slices.Collect(maps.Keys(first))
	var arcs []Arc
	if err := gorp.BindValues(s.table.NewRetrieve().
		Where(gorp.Or(
			s.channelRefs.reads.Filter(keys...),
			s.channelRefs.writes.Filter(keys...),
			s.channelRefs.writeInputs.Filter(keys...),
		)), &arcs).
		Exec(ctx, tx); err != nil {
		return err
	}
	w := s.NewWriter(tx)
	for _, a := range arcs {
		b := a.Base()
		if keep != nil && keep(gorp.NewTarget(string(resource.TypeArc), b.Key)) {
			continue
		}
		units := channel.IgnoreUnits(b.Units, w.held.all(b), first)
		if len(units) == len(b.Units) {
			continue
		}
		if err := w.storeBase(ctx, b.Key, func(b *Base) {
			b.Units = units
		}); err != nil {
			return err
		}
	}
	return nil
}

// settle sets b.settled when the Arc of b ignores the unit of a channel and does the
// same with the unit. It reads through snap and records each lookup in b.
func (s *Service) settle(ctx context.Context, snap gorp.Snapshot, b *Build) error {
	base := b.entry.Base()
	units := channel.FollowUnits(base.Units)
	if len(units) == len(base.Units) {
		return nil
	}
	followed := base
	followed.Units = units
	switch v := b.entry.Variant.(type) {
	case AutomationArc:
		root, _, err := s.checkedRoot(ctx, snap, b.lookups, followed)
		if err != nil {
			return err
		}
		program, err := s.compileWith(ctx, root, v)
		if err != nil {
			// The Arc does not compile with the units, so it keeps ignoring them.
			return nil
		}
		b.settled, err = sameProgram(b.program, program)
		return err
	case ModuleArc:
		before, err := s.analyzeUnits(ctx, snap, b.lookups, b.entry, base)
		if err != nil {
			return err
		}
		after, err := s.analyzeUnits(ctx, snap, b.lookups, b.entry, followed)
		if err != nil {
			return err
		}
		b.settled = len(unitChanges(before.found, after.found)) == 0 &&
			sameExports(before.symbols, after.symbols)
	}
	return nil
}

// sameProgram returns whether a and b do the same.
func sameProgram(a, b arc.Program) (bool, error) {
	hashA, err := HashProgram(a)
	if err != nil {
		return false, err
	}
	hashB, err := HashProgram(b)
	return hashA == hashB, err
}

// unitAnalysis is an analysis of an Arc that reports each conversion between units.
type unitAnalysis struct {
	symbols *symbol.Symbol
	found   diagnostics.Diagnostics
}

// analyzeUnits analyzes the source of a as if base were its base. It reads through snap
// and records each lookup in lookups.
func (s *Service) analyzeUnits(
	ctx context.Context,
	snap gorp.Snapshot,
	lookups *resolver.Lookups,
	a Arc,
	base Base,
) (unitAnalysis, error) {
	root, _, err := s.checkedRoot(
		ctx, snap, lookups, base, symbol.WithConversionsReported(),
	)
	if err != nil {
		return unitAnalysis{}, err
	}
	var (
		analysis ir.IR
		found    *diagnostics.Diagnostics
	)
	switch src := a.Base().Source.Variant.(type) {
	case TextSource:
		parsed, diag := arctext.Parse(src.Text.Materialize())
		if diag != nil && !diag.Ok() {
			return unitAnalysis{found: *diag}, nil
		}
		if a.Type() == TypeModule {
			analysis, found = arctext.AnalyzeModule(ctx, parsed, root)
		} else {
			analysis, found = arctext.Analyze(ctx, parsed, root)
		}
	case GraphSource:
		analysis, found = graph.Analyze(ctx, src.Graph, root)
	}
	if found == nil {
		found = &diagnostics.Diagnostics{}
	}
	return unitAnalysis{symbols: analysis.Symbols, found: *found}, nil
}

// unitChanges returns each error and each conversion between units of after that before
// does not have.
func unitChanges(before, after diagnostics.Diagnostics) []diagnostics.Diagnostic {
	return slices.DeleteFunc(slices.Clone(after), func(d diagnostics.Diagnostic) bool {
		return d.Severity != protocol.DiagnosticSeverityError &&
			d.Code != codes.UnitConverted.Code &&
			d.Code != codes.UnitConvertedTwice.Code ||
			slices.ContainsFunc(before, func(b diagnostics.Diagnostic) bool {
				return b.Code == d.Code && b.Range == d.Range && b.Message == d.Message
			})
	})
}

// sameExports returns whether an importer sees the same types in two analyses of one
// module.
func sameExports(a, b *symbol.Symbol) bool {
	if a == nil || b == nil {
		return a == b
	}
	return slices.EqualFunc(a.Children(), b.Children(), func(a, b *symbol.Symbol) bool {
		return !a.Exported && !b.Exported ||
			a.Name == b.Name && types.Equal(a.Type, b.Type)
	})
}
