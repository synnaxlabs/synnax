// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package units

import (
	"github.com/antlr4-go/antlr/v4"
	"github.com/synnaxlabs/arc/analyzer/codes"
	"github.com/synnaxlabs/arc/analyzer/context"
	"github.com/synnaxlabs/arc/types"
)

// Scale ratio thresholds for magnitude safety warnings.
// These represent the maximum scale difference before precision loss becomes likely.
const (
	// scaleRatioThresholdF64 is the maximum scale ratio for f64 additive operations
	// before warning about precision loss. Set conservatively at 1e12 (~12 orders
	// of magnitude) to leave headroom for the value magnitudes themselves.
	// f64 has ~15-16 significant decimal digits.
	scaleRatioThresholdF64 = 1e12

	// scaleRatioThresholdF32 is the maximum scale ratio for f32 additive operations.
	// f32 has ~7 significant decimal digits.
	scaleRatioThresholdF32 = 1e5
)

// checkAdditiveScaleSafety warns when a sum or difference of left and right can lose
// precision, because the ratio of their unit scales is too large for the float type,
// such as 5000K + 6pK.
func checkAdditiveScaleSafety[AST antlr.ParserRuleContext](
	ctx context.Context[AST],
	left, right types.Type,
) {
	if left.Unit == nil || right.Unit == nil {
		return
	}

	// Skip units that do not convert (will be caught by dimensional validation)
	if types.UnitsIncompatible(left.Unit, right.Unit) {
		return
	}

	leftScale := left.Unit.Scale
	rightScale := right.Unit.Scale

	var scaleRatio float64
	if leftScale > rightScale {
		scaleRatio = leftScale / rightScale
	} else {
		scaleRatio = rightScale / leftScale
	}

	threshold := scaleRatioThresholdF64
	if left.Kind == types.KindF32 || right.Kind == types.KindF32 {
		threshold = scaleRatioThresholdF32
	}

	if scaleRatio >= threshold {
		ctx.Diagnostics.Add(codes.UnitPrecisionLoss.Atf(
			ctx.AST,
			"adding values with very different units can truncate the smaller value",
		))
	}
}
