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
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/samber/lo"
	"github.com/synnaxlabs/arc"
	"github.com/synnaxlabs/arc/analyzer/codes"
	"github.com/synnaxlabs/arc/graph"
	"github.com/synnaxlabs/arc/symbol"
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
	// decimalsChange is the message of a change that makes a running Arc read a channel
	// of whole numbers in another unit.
	decimalsChange = "cuts the fraction of each converted sample until its next deploy"
	// moduleChange is programChange for a module.
	moduleChange = "the module, or a module that it imports, converts other numbers, or " +
		"exports one in another unit"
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
	users, err := s.unitUsers(ctx, tx, slices.Collect(maps.Keys(first))...)
	if err != nil {
		return err
	}
	w := s.NewWriter(tx)
	for _, u := range users {
		b := u.arc.Base()
		if keep != nil && keep(gorp.NewTarget(string(resource.TypeArc), b.Key)) {
			continue
		}
		units := channel.IgnoreUnits(b.Units, u.channels, first)
		if err := w.storeUnits(ctx, b, units); err != nil {
			return err
		}
	}
	return nil
}

// KeepUnits makes each Arc that uses the channel with key, and that names no unit for
// it, keep the unit that move leaves. So each number in the Arc still means what it
// did. An Arc that keep accepts does not change, and nil keep accepts none.
func (s *Service) KeepUnits(
	ctx context.Context,
	tx gorp.Tx,
	key channel.Key,
	move channel.UnitMove,
	keep func(holder gorp.Target) bool,
) error {
	users, err := s.unitUsers(ctx, tx, key)
	if err != nil {
		return err
	}
	w := s.NewWriter(tx)
	for _, u := range users {
		b := u.arc.Base()
		if keep != nil && keep(gorp.NewTarget(string(resource.TypeArc), b.Key)) {
			continue
		}
		units := move.Uses(b.Units, key)
		if err := w.storeUnits(ctx, b, units); err != nil {
			return err
		}
	}
	return nil
}

// storeUnits stores units as the units of the Arc with base b, unless b has them.
func (w Writer) storeUnits(ctx context.Context, b Base, units []channel.UnitUse) error {
	if slices.Equal(units, b.Units) {
		return nil
	}
	return w.storeBase(ctx, b.Key, func(b *Base) { b.Units = units })
}

// settle sets b.followed when the Arc of b ignores the unit of a channel and gets the
// same numbers and does the same with the unit. It reads through snap and records each
// lookup in b.
func (s *Service) settle(ctx context.Context, snap gorp.Snapshot, b *Build) error {
	base := b.entry.Base()
	next := base
	next.Units = channel.FollowUnits(base.Units)
	if len(next.Units) == len(base.Units) {
		return nil
	}
	text := b.text("")
	taken, err := s.checkedUnits(ctx, snap, b.lookups, b.named, []programText{text})
	if err != nil {
		return err
	}
	text.units = next.Units
	after, err := s.readUnits(ctx, snap, b.named, []programText{text})
	if err != nil || !slices.Equal(taken.all, after.all) {
		return err
	}
	var same bool
	switch b.entry.Variant.(type) {
	case AutomationArc:
		program, compiled, err := s.compileUnits(
			ctx, snap, b.lookups, b.entry, next, unitView{},
		)
		if err != nil || !compiled {
			return err
		}
		if same, err = sameProgram(b.program, program); err != nil {
			return err
		}
	case ModuleArc:
		changes, err := s.compareUnits(
			ctx, snap, b.lookups, b.entry, next, unitView{},
		)
		if err != nil {
			return err
		}
		same = len(changes) == 0
	}
	if same {
		b.followed = lo.Without(base.Units, next.Units...)
	}
	return nil
}

// unitView is how an analysis reads the units of channels.
type unitView struct {
	// changes are changes of channels that the store does not have.
	changes channel.Changes
	// reported is true when the analysis reports each conversion between units.
	reported bool
}

// compileUnits compiles a as if base were its base, with the units of view, and a
// module on its own. It returns false when a does not compile.
func (s *Service) compileUnits(
	ctx context.Context,
	snap gorp.Snapshot,
	lookups *resolver.Lookups,
	a Arc,
	base Base,
	view unitView,
) (program arc.Program, compiled bool, err error) {
	scope, err := s.checkedRoot(ctx, snap, lookups, base, view)
	if err != nil {
		return arc.Program{}, false, err
	}
	program, compiled = s.compileArc(ctx, scope.root, a)
	return program, compiled, nil
}

// compileArc compiles a with root, a module on its own. It returns false when a does
// not compile.
func (s *Service) compileArc(
	ctx context.Context,
	root *symbol.Symbol,
	a Arc,
) (program arc.Program, compiled bool) {
	var err error
	switch v := a.Variant.(type) {
	case AutomationArc:
		program, err = s.compileWith(ctx, root, v)
	case ModuleArc:
		src, ok := v.Source.Variant.(TextSource)
		if !ok {
			return arc.Program{}, false
		}
		program, err = arc.CompileModule(ctx, src.Text.Materialize(), root)
	}
	return program, err == nil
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
	return analyzeSource(ctx, scope.root, a), nil
}

// analyzeSource returns the diagnostics of the source of a against root.
func analyzeSource(
	ctx context.Context,
	root *symbol.Symbol,
	a Arc,
) diagnostics.Diagnostics {
	var found *diagnostics.Diagnostics
	switch src := a.Base().Source.Variant.(type) {
	case TextSource:
		parsed, diag := arctext.Parse(src.Text.Materialize())
		if diag != nil && !diag.Ok() {
			return *diag
		}
		if a.Type() == TypeModule {
			_, found = arctext.AnalyzeModule(ctx, parsed, root)
		} else {
			_, found = arctext.Analyze(ctx, parsed, root)
		}
	case GraphSource:
		_, found = graph.Analyze(ctx, src.Graph, root)
	}
	return lo.FromPtr(found)
}

// unitChanges returns what differs in after, the diagnostics of a source with other
// units than those of before: each new error, each new conversion between units, and
// each conversion that is gone. A line is from 1.
func unitChanges(before, after diagnostics.Diagnostics) []channel.ProgramChange {
	var changes []channel.ProgramChange
	add := func(d diagnostics.Diagnostic, suffix string) {
		changes = append(changes, channel.ProgramChange{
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
	slices.SortStableFunc(changes, func(a, b channel.ProgramChange) int {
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
) ([]channel.AffectedProgram, error) {
	program, err := s.changesOf(ctx, key, unitView{})
	if err != nil || len(program.Changes) == 0 {
		return nil, err
	}
	return []channel.AffectedProgram{program}, nil
}

// AffectedBy returns the Arcs that take other numbers after changes. For a corrected
// unit, those are the Arcs that do something else with the new text. For another unit
// of the new samples, or another data type, those are the Arcs that cannot take the
// channel as they did. The others convert those samples, or keep the unit that they
// had. It changes nothing.
func (s *Service) AffectedBy(
	ctx context.Context,
	changes channel.Changes,
) ([]channel.AffectedProgram, error) {
	if len(changes) == 0 {
		return nil, nil
	}
	arcs, err := s.users(ctx, s.cfg.DB, changes.Keys()...)
	if err != nil {
		return nil, err
	}
	var programs []channel.AffectedProgram
	for _, a := range arcs {
		found, err := s.channelChanges(ctx, a, changes)
		if errors.Is(err, query.ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if base := a.Base(); len(found) > 0 {
			programs = append(programs, channel.AffectedProgram{
				Record: ResourceID(base.Key), Name: base.Name, Changes: lo.Uniq(found),
			})
		}
	}
	return programs, nil
}

// channelChanges returns what changes in a after changes.
func (s *Service) channelChanges(
	ctx context.Context,
	a Arc,
	changes channel.Changes,
) (found []channel.ProgramChange, err error) {
	var (
		base   = a.Base()
		held   = heldChannels{params: s.params}
		reads  = held.reads(&a)
		writes = slices.Concat(
			held.writes(&a),
			held.writeInputs(&a),
		)
		view                        = unitView{changes: changes}
		corrected, retyped, rounded bool
	)
	for _, c := range changes {
		var (
			key     = c.Next.Key()
			read    = slices.Contains(reads, key)
			written = slices.Contains(writes, key)
		)
		if read {
			found = append(found, c.SampleChanges(base.Units)...)
		}
		if written {
			found = append(found, c.WriteChanges(base.Units)...)
		}
		if read || written {
			corrected = corrected || c.Corrects()
			retyped = retyped || c.Retypes(base.Units)
			rounded = rounded || read && c.Moves() && c.Retypes(base.Units)
		}
	}
	// A program that keeps its units compiles to the same code, unless a channel now
	// gives it another data type.
	var changed []channel.ProgramChange
	if corrected {
		var program channel.AffectedProgram
		program, err = s.changesOf(ctx, base.Key, view)
		changed = program.Changes
	} else if retyped {
		changed, err = s.refusals(ctx, base.Key, view)
	}
	if err != nil {
		return nil, err
	}
	found = append(found, changed...)
	if rounded && len(found) == 0 && a.Type() == TypeAutomation {
		found = []channel.ProgramChange{{Message: decimalsChange}}
	}
	return found, nil
}

// refusals returns each reason why the Arc with key does not compile with view, and
// none when it does not compile without it.
func (s *Service) refusals(
	ctx context.Context,
	key Key,
	view unitView,
) ([]channel.ProgramChange, error) {
	return resolver.CompileConsistent(ctx, s.cfg.DB, func(
		snap gorp.Snapshot,
		lookups *resolver.Lookups,
	) ([]channel.ProgramChange, error) {
		a, hash, err := s.retrieveHashed(ctx, snap, key)
		if err != nil {
			return nil, err
		}
		base := a.Base()
		s.recordArc(lookups, key, hash, base)
		_, compiled, err := s.compileUnits(ctx, snap, lookups, a, base, unitView{})
		if err != nil || !compiled {
			return nil, err
		}
		if _, compiled, err = s.compileUnits(
			ctx, snap, lookups, a, base, view,
		); err != nil || compiled {
			return nil, err
		}
		changes, err := s.compareUnits(ctx, snap, lookups, a, base, view)
		if err != nil {
			return nil, err
		}
		return lo.Filter(changes, func(c channel.ProgramChange, _ int) bool {
			return c.Refused
		}), nil
	})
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

// changesOf returns the Arc with key and what changes in it with the units of view.
// When view is the zero value, the changes are those of the units that the Arc ignores.
// The result has no changes for an Arc that then does the same.
func (s *Service) changesOf(
	ctx context.Context,
	key Key,
	view unitView,
) (channel.AffectedProgram, error) {
	return resolver.CompileConsistent(ctx, s.cfg.DB, func(
		snap gorp.Snapshot,
		lookups *resolver.Lookups,
	) (channel.AffectedProgram, error) {
		a, hash, err := s.retrieveHashed(ctx, snap, key)
		if err != nil {
			return channel.AffectedProgram{}, err
		}
		base := a.Base()
		s.recordArc(lookups, key, hash, base)
		next := base
		program := channel.AffectedProgram{Record: ResourceID(key), Name: base.Name}
		if len(view.changes) == 0 {
			next.Units = channel.FollowUnits(base.Units)
			if len(next.Units) == len(base.Units) {
				return program, nil
			}
			if program.Changes, err = s.movedUnits(
				ctx, snap, base.Units, next.Units,
			); err != nil {
				return program, err
			}
		}
		changes, err := s.compareUnits(ctx, snap, lookups, a, next, view)
		program.Changes = append(program.Changes, changes...)
		return program, err
	})
}

// movedUnits returns a change for each channel that a program takes in another unit
// with after than with before.
func (s *Service) movedUnits(
	ctx context.Context,
	snap gorp.Snapshot,
	before, after []channel.UnitUse,
) (changes []channel.ProgramChange, err error) {
	channels, err := s.retrieveChannels(ctx, snap, lo.Map(
		before, func(u channel.UnitUse, _ int) channel.Key { return u.Channel },
	))
	for _, c := range channels {
		// An ignored unit has no text in UnitOf, but its key names the first unit.
		was, _ := channel.UnitOf(c, before)
		now, _ := channel.UnitOf(c, after)
		if c.Units[was] != c.Units[now] {
			changes = append(changes, channel.ProgramChange{Message: fmt.Sprintf(
				"takes %s in %s, not in %s",
				channel.DisplayName(c),
				c.Units[now],
				c.Units[was],
			)})
		}
	}
	return changes, err
}

// compareUnits returns what changes in a as if next were its base, with the units of
// view, each change once.
func (s *Service) compareUnits(
	ctx context.Context,
	snap gorp.Snapshot,
	lookups *resolver.Lookups,
	a Arc,
	next Base,
	view unitView,
) ([]channel.ProgramChange, error) {
	before, err := s.analyzeUnits(ctx, snap, lookups, a, a.Base(), unitView{})
	if err != nil {
		return nil, err
	}
	after, err := s.analyzeUnits(ctx, snap, lookups, a, next, view)
	if err != nil {
		return nil, err
	}
	changes := unitChanges(before, after)
	if len(changes) == 0 {
		return s.programChanges(ctx, snap, lookups, a, next, view)
	}
	if _, isGraph := next.Source.Variant.(GraphSource); isGraph {
		for i := range changes {
			changes[i].Line = 0
		}
	}
	return lo.Uniq(changes), nil
}

// programChanges returns one change when a does something else with base and view, such
// as a change in a module that it imports. The analysis of a does not report those.
func (s *Service) programChanges(
	ctx context.Context,
	snap gorp.Snapshot,
	lookups *resolver.Lookups,
	a Arc,
	base Base,
	view unitView,
) ([]channel.ProgramChange, error) {
	before, compiled, err := s.compileUnits(
		ctx, snap, lookups, a, a.Base(), unitView{},
	)
	if err != nil || !compiled {
		return nil, err
	}
	after, compiled, err := s.compileUnits(ctx, snap, lookups, a, base, view)
	if err != nil {
		return nil, err
	}
	if !compiled {
		return []channel.ProgramChange{{Message: programRefusal, Refused: true}}, nil
	}
	same, err := sameProgram(before, after)
	if err != nil {
		return nil, err
	}
	message := programChange
	if a.Type() == TypeModule {
		message = moduleChange
		same = same && symbol.SameExports(before.Symbols, after.Symbols)
	}
	if same {
		return nil, nil
	}
	return []channel.ProgramChange{{Message: message}}, nil
}
