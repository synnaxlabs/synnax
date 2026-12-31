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
	"cmp"
	"context"
	"maps"
	"slices"
	"strings"

	"github.com/samber/lo"
	"github.com/synnaxlabs/arc"
	"github.com/synnaxlabs/arc/analyzer/codes"
	"github.com/synnaxlabs/arc/graph"
	arctext "github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/channel/resolver"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/diagnostics"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"go.lsp.dev/protocol"
)

const (
	// programChange is the message of a change that the analysis of an Arc does not
	// show, such as one in a module that it imports.
	programChange = "the program, or a module that it imports, converts other numbers"
	// programRefusal is the message of such a refusal.
	programRefusal = "a module that the program imports does not compile"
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
	arcs, err := s.users(ctx, tx, slices.Collect(maps.Keys(first))...)
	if err != nil {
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

// settle sets b.settled when the Arc of b ignores the unit of a channel and gets the
// same numbers and does the same with the unit. It reads through snap and records each
// lookup in b.
func (s *Service) settle(ctx context.Context, snap gorp.Snapshot, b *Build) error {
	base := b.entry.Base()
	units := channel.FollowUnits(base.Units)
	if len(units) == len(base.Units) {
		return nil
	}
	followed := base
	followed.Units = units
	text := b.text("")
	taken, err := s.checkedUnits(ctx, snap, b.lookups, b.named, []programText{text})
	if err != nil {
		return err
	}
	text.units = units
	after, err := s.readUnits(ctx, snap, b.named, []programText{text})
	if err != nil || !slices.Equal(taken.all, after.all) {
		return err
	}
	switch v := b.entry.Variant.(type) {
	case AutomationArc:
		program, compiled, err := s.compileUnits(
			ctx, snap, b.lookups, v, followed, unitView{},
		)
		if err != nil || !compiled {
			return err
		}
		b.settled, err = sameProgram(b.program, program)
		return err
	case ModuleArc:
		before, err := s.analyzeUnits(ctx, snap, b.lookups, b.entry, base, unitView{})
		if err != nil {
			return err
		}
		after, err := s.analyzeUnits(
			ctx, snap, b.lookups, b.entry, followed, unitView{},
		)
		if err != nil {
			return err
		}
		b.settled = len(unitChanges(before, after)) == 0
	}
	return nil
}

// unitView is how an analysis reads the units of channels.
type unitView struct {
	// relabeled is a channel with other texts of its units than the store has, or nil.
	relabeled *channel.Channel
	// reported is true when the analysis reports each conversion between units.
	reported bool
}

// compileUnits compiles a as if base were its base, with the units of view. It returns
// false when a does not compile.
func (s *Service) compileUnits(
	ctx context.Context,
	snap gorp.Snapshot,
	lookups *resolver.Lookups,
	a AutomationArc,
	base Base,
	view unitView,
) (program arc.Program, compiled bool, err error) {
	scope, err := s.checkedRoot(ctx, snap, lookups, base, view)
	if err != nil {
		return arc.Program{}, false, err
	}
	program, compileErr := s.compileWith(ctx, scope.root, a)
	return program, compileErr == nil, nil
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

// analyzeUnits returns the diagnostics of the source of a as if base were its base,
// with each conversion between units, which it reads as view does. It reads through
// snap and records each lookup in lookups.
func (s *Service) analyzeUnits(
	ctx context.Context,
	snap gorp.Snapshot,
	lookups *resolver.Lookups,
	a Arc,
	base Base,
	view unitView,
) (diagnostics.Diagnostics, error) {
	view.reported = true
	scope, err := s.checkedRoot(ctx, snap, lookups, base, view)
	if err != nil {
		return nil, err
	}
	var found *diagnostics.Diagnostics
	switch src := a.Base().Source.Variant.(type) {
	case TextSource:
		parsed, diag := arctext.Parse(src.Text.Materialize())
		if diag != nil && !diag.Ok() {
			return *diag, nil
		}
		if a.Type() == TypeModule {
			_, found = arctext.AnalyzeModule(ctx, parsed, scope.root)
		} else {
			_, found = arctext.Analyze(ctx, parsed, scope.root)
		}
	case GraphSource:
		_, found = graph.Analyze(ctx, src.Graph, scope.root)
	}
	if found == nil {
		return nil, nil
	}
	return *found, nil
}

// unitChanges returns what differs in after, the diagnostics of a source with other
// units than those of before: each new error, each new conversion between units, and
// each conversion that is gone. A line is from 1.
func unitChanges(before, after diagnostics.Diagnostics) []channel.UnitChange {
	var changes []channel.UnitChange
	add := func(d diagnostics.Diagnostic, suffix string) {
		changes = append(changes, channel.UnitChange{
			Line: d.Range.Start.Line + 1,
			Message: strings.TrimPrefix(d.Message, codes.UnitConverted.Message+": ") +
				suffix,
			Refused: d.Severity == protocol.DiagnosticSeverityError,
		})
	}
	for _, d := range newUnitDiagnostics(before, after) {
		add(d, "")
	}
	for _, b := range before {
		if b.Code == codes.UnitConverted.Code &&
			!slices.ContainsFunc(after, func(d diagnostics.Diagnostic) bool {
				return d.Range == b.Range &&
					(d.Code == b.Code || d.Severity == protocol.DiagnosticSeverityError)
			}) {
			add(b, " until this change")
		}
	}
	slices.SortStableFunc(changes, func(a, b channel.UnitChange) int {
		return cmp.Compare(a.Line, b.Line)
	})
	return changes
}

// newUnitDiagnostics returns each error and each conversion between units of after that
// before does not have.
func newUnitDiagnostics(before, after diagnostics.Diagnostics) diagnostics.Diagnostics {
	return lo.Filter(after, func(d diagnostics.Diagnostic, _ int) bool {
		return (d.Severity == protocol.DiagnosticSeverityError || isConversion(d)) &&
			!slices.ContainsFunc(before, func(b diagnostics.Diagnostic) bool {
				return b.Code == d.Code && b.Range == d.Range && b.Message == d.Message
			})
	})
}

// unitWarnings returns a warning at each place of a document that changes once the
// record reads its channels in their units. analyze analyzes the document with the
// units that a record names. It returns nil when units ignores no unit.
func unitWarnings(
	units []channel.UnitUse,
	analyze func([]channel.UnitUse) diagnostics.Diagnostics,
) error {
	following := channel.FollowUnits(units)
	if len(following) == len(units) {
		return nil
	}
	warnings := newUnitDiagnostics(analyze(units), analyze(following))
	if len(warnings) == 0 {
		return nil
	}
	for i := range warnings {
		warnings[i].Severity = protocol.DiagnosticSeverityWarning
		warnings[i].Message = "with the units of the channels, " +
			strings.TrimPrefix(warnings[i].Message, codes.UnitConverted.Message+": ")
	}
	return &warnings
}

// isConversion returns whether d reports a conversion between units.
func isConversion(d diagnostics.Diagnostic) bool {
	return d.Code == codes.UnitConverted.Code || d.Code == codes.UnitConvertedTwice.Code
}

// UnitChanges returns the Arc with key and what changes in it once it reads each of its
// channels in the unit of the channel. It returns nothing when the Arc then does the
// same, or ignores no unit. It returns query.ErrNotFound when the Arc does not exist.
func (s *Service) UnitChanges(
	ctx context.Context,
	key Key,
) ([]channel.UnitEffect, error) {
	return s.changesOf(ctx, key, nil)
}

// LabelChanges returns the Arcs that take other numbers when the units of ch have the
// texts that ch holds, in place of the ones that the channel has.
func (s *Service) LabelChanges(
	ctx context.Context,
	ch channel.Channel,
) ([]channel.UnitEffect, error) {
	arcs, err := s.users(ctx, s.cfg.DB, ch.Key())
	if err != nil {
		return nil, err
	}
	var effects []channel.UnitEffect
	for _, a := range arcs {
		effect, err := s.changesOf(ctx, a.Base().Key, &ch)
		if err != nil && !errors.Is(err, query.ErrNotFound) {
			return nil, err
		}
		effects = append(effects, effect...)
	}
	return effects, nil
}

// users returns the Arcs that read or write a channel of keys.
func (s *Service) users(
	ctx context.Context,
	snap gorp.Snapshot,
	keys ...channel.Key,
) ([]Arc, error) {
	var arcs []Arc
	err := gorp.BindValues(s.table.NewRetrieve().
		Where(gorp.Or(
			s.channelRefs.reads.Filter(keys...),
			s.channelRefs.writes.Filter(keys...),
			s.channelRefs.writeInputs.Filter(keys...),
		)), &arcs).
		Exec(ctx, snap)
	return arcs, err
}

// changesOf returns the Arc with key and what changes in it with the new units of
// relabeled. When relabeled is nil, the changes are those of the units that the Arc
// ignores. It returns nothing for an Arc that then does the same.
func (s *Service) changesOf(
	ctx context.Context,
	key Key,
	relabeled *channel.Channel,
) ([]channel.UnitEffect, error) {
	return resolver.CompileConsistent(ctx, s.cfg.DB, func(
		snap gorp.Snapshot,
		lookups *resolver.Lookups,
	) ([]channel.UnitEffect, error) {
		a, hash, err := s.retrieveHashed(ctx, snap, key)
		if err != nil {
			return nil, err
		}
		base := a.Base()
		s.recordArc(lookups, key, hash, base)
		next := base
		if relabeled == nil {
			next.Units = channel.FollowUnits(base.Units)
			if len(next.Units) == len(base.Units) {
				return nil, nil
			}
		}
		changes, err := s.compareUnits(
			ctx, snap, lookups, a, next, unitView{relabeled: relabeled},
		)
		if err != nil || len(changes) == 0 {
			return nil, err
		}
		return []channel.UnitEffect{{
			Record: ResourceID(key), Name: base.Name, Changes: changes,
		}}, nil
	})
}

// compareUnits returns what changes in a as if next were its base, with the units of
// view.
func (s *Service) compareUnits(
	ctx context.Context,
	snap gorp.Snapshot,
	lookups *resolver.Lookups,
	a Arc,
	next Base,
	view unitView,
) ([]channel.UnitChange, error) {
	before, err := s.analyzeUnits(ctx, snap, lookups, a, a.Base(), unitView{})
	if err != nil {
		return nil, err
	}
	after, err := s.analyzeUnits(ctx, snap, lookups, a, next, view)
	if err != nil {
		return nil, err
	}
	changes := unitChanges(before, after)
	if automation, ok := a.Variant.(AutomationArc); ok && len(changes) == 0 {
		return s.programChanges(ctx, snap, lookups, automation, next, view)
	}
	if _, isGraph := next.Source.Variant.(GraphSource); isGraph {
		for i := range changes {
			changes[i].Line = 0
		}
	}
	return changes, nil
}

// programChanges returns one change when a does something else with base and view, such
// as a change in a module that it imports. The analysis of a does not report those.
func (s *Service) programChanges(
	ctx context.Context,
	snap gorp.Snapshot,
	lookups *resolver.Lookups,
	a AutomationArc,
	base Base,
	view unitView,
) ([]channel.UnitChange, error) {
	before, compiled, err := s.compileUnits(
		ctx, snap, lookups, a, a.Base, unitView{},
	)
	if err != nil || !compiled {
		return nil, err
	}
	after, compiled, err := s.compileUnits(ctx, snap, lookups, a, base, view)
	if err != nil {
		return nil, err
	}
	if !compiled {
		return []channel.UnitChange{{Message: programRefusal, Refused: true}}, nil
	}
	same, err := sameProgram(before, after)
	if err != nil || same {
		return nil, err
	}
	return []channel.UnitChange{{Message: programChange}}, nil
}
