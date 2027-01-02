// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package types provides type inference and checking for Arc language analysis.
package types

import (
	"fmt"
	"strings"

	"github.com/antlr4-go/antlr/v4"
	"github.com/synnaxlabs/arc/analyzer/codes"
	"github.com/synnaxlabs/arc/analyzer/constraints"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/errors"
)

// typeMismatchError represents a type mismatch with an optional hint for fixing it.
type typeMismatchError struct {
	Message string
	Hint    string
	// Cast is the type that the hint says to cast the value to, if any.
	Cast string
}

func (e *typeMismatchError) Error() string { return e.Message }

// GetHint implements the hint interface of diagnostics.
func (e *typeMismatchError) GetHint() string { return e.Hint }

// Check verifies type compatibility between t1 and t2, adding constraints for type
// variables or recursively checking wrapped types for channels and series.
func Check(
	cs *constraints.System,
	t1, t2 types.Type,
	source antlr.ParserRuleContext,
	reason string,
) error {
	if t1.Kind == types.KindInvalid || t2.Kind == types.KindInvalid {
		return nil
	}
	// A constraint keeps the types as given, because a later edge can still bind the
	// variable that a unit comes from.
	left, right := t1, t2
	t1, t2 = cs.FixUnitOf(t1), cs.FixUnitOf(t2)

	if t1.Kind != types.KindVariable && t2.Kind != types.KindVariable &&
		!types.StructuralMatch(t1, t2) {
		return newTypeMismatchError(t1, t2, reason)
	}

	if t1.Kind == types.KindVariable && t2.Kind == types.KindVariable &&
		t2.Constraint != nil {
		// The untyped value takes the target's type, and never changes it, so a later
		// write can still fix an untyped target's type.
		target := cs.ApplySubstitutions(t1)
		if !untypedFits(target, t2) {
			return newTypeMismatchError(target, t2, reason)
		}
		return cs.AddEquality(t2, target, source, reason)
	}
	if t1.Kind == types.KindVariable || t2.Kind == types.KindVariable {
		return cs.AddEquality(left, right, source, reason)
	}

	if t1.Kind == types.KindSeries || t1.Kind == types.KindChan {
		err := Check(cs, t1.Unwrap(), t2.Unwrap(), source, elementReason(reason))
		// A cast of the whole value does not convert its elements.
		if mismatch, ok := errors.AsType[*typeMismatchError](err); ok {
			mismatch.Cast = ""
		}
		return err
	}

	if t1.Kind != t2.Kind || !types.UnitsAssignable(t1.Unit, t2.Unit) {
		return newTypeMismatchError(t1, t2, reason)
	}
	if types.HasUnitOf(left) || types.HasUnitOf(right) {
		return cs.AddEquality(left, right, source, reason)
	}
	return nil
}

// elementReason returns reason for a check of the elements of a type. It names the
// elements once, also for the elements of a chan series.
func elementReason(reason string) string {
	const elements = " (element types)"
	return strings.TrimSuffix(reason, elements) + elements
}

// CheckConverted checks actual against expected when the lowering converts between
// their units. Two untyped types stay apart, so each keeps its own unit.
func CheckConverted(
	cs *constraints.System,
	expected, actual types.Type,
	source antlr.ParserRuleContext,
	reason string,
) error {
	expected = types.WithUnit(cs.FixUnitOf(cs.ApplySubstitutions(expected)), nil)
	actual = types.WithUnit(cs.FixUnitOf(cs.ApplySubstitutions(actual)), nil)
	if expected.Kind == types.KindVariable && actual.Kind == types.KindVariable {
		if constrainedTo(expected, types.KindIntegerConstant) !=
			constrainedTo(actual, types.KindIntegerConstant) {
			return newTypeMismatchError(expected, actual, reason)
		}
		return nil
	}
	return Check(cs, expected, actual, source, reason)
}

// newTypeMismatchError creates a typeMismatchError for type mismatches.
// If both types are numeric, it includes a cast suggestion hint.
func newTypeMismatchError(
	expected, actual types.Type,
	reason string,
) error {
	var msg string
	if reason != "" {
		msg = fmt.Sprintf(
			"type mismatch: expected %v, got %v in %s",
			expected,
			actual,
			reason,
		)
	} else {
		msg = fmt.Sprintf("type mismatch: expected %v, got %v", expected, actual)
	}
	var hint, cast string
	if expected.IsNumeric() && actual.IsNumeric() {
		name := constraints.ConcreteTypeForHint(expected)
		hint = fmt.Sprintf("hint: use %s(value) to convert", name)
		if expected.Unwrap().Kind == expected.Kind &&
			actual.Unwrap().Kind == actual.Kind {
			cast = name
		}
	} else if expected.IsBool() && actual.IsNumeric() {
		hint = constraints.BoolHint
	}
	return codes.TypeMismatch.Mark(
		&typeMismatchError{Message: msg, Hint: hint, Cast: cast},
	)
}

// CastOf returns the type that a cast of the value fixes err with, if there is one.
func CastOf(err error) (string, bool) {
	mismatch, ok := errors.AsType[*typeMismatchError](err)
	if !ok || mismatch.Cast == "" {
		return "", false
	}
	return mismatch.Cast, true
}
