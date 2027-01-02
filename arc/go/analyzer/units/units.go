// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package units checks the physical units of Arc values. It rejects operations on
// incompatible dimensions and gives the scale factor between two units.
package units

import (
	"github.com/antlr4-go/antlr/v4"
	"github.com/synnaxlabs/arc/analyzer/codes"
	"github.com/synnaxlabs/arc/analyzer/context"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/unit"
)

var (
	ErrDimensions             = errors.New("dimensions")
	ErrIncompatibleDimensions = errors.Wrap(ErrDimensions, "incompatible")
)

// ValidateBinaryOp validates dimensional compatibility for a binary operation.
// Returns false and adds diagnostics if the operation is dimensionally invalid.
// For additive operations (+, -), also checks for magnitude safety issues and
// adds warnings if precision loss may occur.
//
// Rules:
//   - Multiplication/Division (*, /): Always valid.
//   - Addition/Subtraction/Modulo/Comparison (+, -, %, ==, !=, <, >, <=, >=):
//     The units must convert (or one operand must have none).
//
// Note: Power operations (^) are handled separately by ValidatePowerOp.
func ValidateBinaryOp[AST antlr.ParserRuleContext](
	ctx context.Context[AST],
	op string,
	left, right types.Type,
) bool {
	// Multiplication and division are always dimensionally valid
	if op == "*" || op == "/" {
		return true
	}
	// If either operand lacks units, it's always valid
	// (dimensionless values are compatible with anything)
	if left.Unit == nil || right.Unit == nil {
		return true
	}
	if types.UnitsIncompatible(left.Unit, right.Unit) {
		ctx.Diagnostics.Add(codes.DimensionMismatch.Atf(
			ctx.AST, "%s vs %s", left.Unit.Name, right.Unit.Name,
		).WithNote(KindNote(left.Unit, right.Unit)))
		return false
	}
	if op == "+" || op == "-" {
		checkAdditiveScaleSafety(ctx, left, right)
	}
	return true
}

// ValidatePowerOp returns an error when exp, the exponent of a power, has a unit other
// than a ratio. The base can have any unit.
func ValidatePowerOp(exp types.Type) error {
	if exp.Unit == nil || exp.Unit.Dimensions.IsZero() && exp.Unit.Scale != 0 {
		return nil
	}
	return codes.DimensionMismatch.Mark(errors.Wrapf(
		ErrDimensions,
		"exponent in power operation must be dimensionless, got %s",
		exp.Unit.Name,
	))
}

// KindNote returns the reason that a and b do not convert when they have the same
// dimensions, or "" when they do not.
func KindNote(a, b *types.Unit) string {
	kinds := set.New(types.UnitKind(a), types.UnitKind(b))
	if kinds.Equal(set.New(unit.KindTorque, unit.KindEnergy)) {
		return "a torque and an energy do not convert"
	}
	return ""
}

// ScaleFactor returns the factor needed to convert from 'from' unit to 'to' unit.
// The dimensions must be compatible. Returns (factor, error).
// To convert: value_in_to_units = value_in_from_units * factor.
func ScaleFactor(from, to *types.Unit) (float64, error) {
	if from == nil && to == nil {
		return 1.0, nil
	}
	if from == nil || to == nil {
		return 0, codes.DimensionMismatch.Mark(errors.Wrap(
			ErrDimensions,
			"cannot convert between dimensioned and dimensionless values",
		))
	}
	if types.UnitsIncompatible(from, to) {
		return 0, codes.DimensionMismatch.Mark(errors.Wrapf(
			ErrIncompatibleDimensions, "cannot convert %s to %s", from.Name, to.Name,
		))
	}
	return types.UnitFactor(from, to), nil
}
