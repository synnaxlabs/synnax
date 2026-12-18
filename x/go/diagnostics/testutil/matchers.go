// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package testutil provides Gomega matchers for diagnostics in specs.
package testutil

import (
	"fmt"

	"github.com/onsi/gomega/types"
	"github.com/synnaxlabs/x/diagnostics"
	"github.com/synnaxlabs/x/errors"
)

// HaveNoDiagnostics returns a matcher that succeeds when a diagnostics.Diagnostics or a
// *diagnostics.Diagnostics holds no diagnostic of any severity. Warnings, info, and
// hints fail the match. The failure message prints each diagnostic with its location
// and severity.
func HaveNoDiagnostics() types.GomegaMatcher { return noDiagnosticsMatcher{} }

type noDiagnosticsMatcher struct{}

func (noDiagnosticsMatcher) Match(actual any) (bool, error) {
	diags, err := toDiagnostics(actual)
	if err != nil {
		return false, err
	}
	return len(diags) == 0, nil
}

func (noDiagnosticsMatcher) FailureMessage(actual any) string {
	diags, err := toDiagnostics(actual)
	if err != nil {
		return err.Error()
	}
	return fmt.Sprintf(
		"Expected no diagnostics, but found %d:\n%s",
		len(diags),
		diags.String(),
	)
}

func (noDiagnosticsMatcher) NegatedFailureMessage(any) string {
	return "Expected at least one diagnostic, but found none"
}

func toDiagnostics(actual any) (diagnostics.Diagnostics, error) {
	switch d := actual.(type) {
	case diagnostics.Diagnostics:
		return d, nil
	case *diagnostics.Diagnostics:
		if d == nil {
			return nil, nil
		}
		return *d, nil
	default:
		return nil, errors.Newf(
			"HaveNoDiagnostics expects a diagnostics.Diagnostics or "+
				"*diagnostics.Diagnostics, but got %T",
			actual,
		)
	}
}
