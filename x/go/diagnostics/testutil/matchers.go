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

// HaveNoDiagnostics returns a matcher that succeeds when a diagnostics.Diagnostics, a
// *diagnostics.Diagnostics, or a *diagnostics.Files holds no diagnostic of any
// severity. Warnings, info, and hints fail the match. The failure message prints each
// diagnostic with its severity, and with its location when the diagnostic has a range.
func HaveNoDiagnostics() types.GomegaMatcher { return noDiagnosticsMatcher{} }

type noDiagnosticsMatcher struct{}

func (noDiagnosticsMatcher) Match(actual any) (bool, error) {
	count, _, err := describe(actual)
	if err != nil {
		return false, err
	}
	return count == 0, nil
}

func (noDiagnosticsMatcher) FailureMessage(actual any) string {
	count, text, err := describe(actual)
	if err != nil {
		return err.Error()
	}
	return fmt.Sprintf("Expected no diagnostics, but found %d:\n%s", count, text)
}

func (noDiagnosticsMatcher) NegatedFailureMessage(any) string {
	return "Expected at least one diagnostic, but found none"
}

// describe returns the number of diagnostics in actual and their text.
func describe(actual any) (int, string, error) {
	switch d := actual.(type) {
	case diagnostics.Diagnostics:
		return len(d), d.String(), nil
	case *diagnostics.Diagnostics:
		if d == nil {
			return 0, "", nil
		}
		return len(*d), d.String(), nil
	case *diagnostics.Files:
		if d == nil {
			return 0, "", nil
		}
		return len(d.Flat()), d.String(), nil
	default:
		return 0, "", errors.Newf(
			"HaveNoDiagnostics expects a diagnostics.Diagnostics, "+
				"*diagnostics.Diagnostics, or *diagnostics.Files, but got %T",
			actual,
		)
	}
}
