// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package calculation

// ExpressionChangedError is the error of a SetExpression whose base differs from the
// stored expression of the calculation.
type ExpressionChangedError struct {
	// Key is the key of the calculation.
	Key Key
	// Expression is the stored expression of the calculation.
	Expression string
}

// Error implements error.
func (ExpressionChangedError) Error() string {
	return "the expression changed after the edit started"
}
