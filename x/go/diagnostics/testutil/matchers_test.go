// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package testutil_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/x/diagnostics"
	. "github.com/synnaxlabs/x/diagnostics/testutil"
	"go.lsp.dev/protocol"
)

func diagnosticAt(
	line, character uint32,
	severity protocol.DiagnosticSeverity,
	message string,
) diagnostics.Diagnostic {
	start := protocol.Position{Line: line, Character: character}
	return diagnostics.Diagnostic{
		Message:  message,
		Severity: severity,
		Range:    protocol.Range{Start: start, End: start},
	}
}

var _ = Describe("HaveNoDiagnostics", func() {
	It("Should pass on empty Diagnostics", func() {
		Expect(diagnostics.Diagnostics{}).To(HaveNoDiagnostics())
		Expect(diagnostics.Diagnostics(nil)).To(HaveNoDiagnostics())
	})

	It("Should pass on a pointer to empty Diagnostics", func() {
		Expect(&diagnostics.Diagnostics{}).To(HaveNoDiagnostics())
		Expect((*diagnostics.Diagnostics)(nil)).To(HaveNoDiagnostics())
	})

	DescribeTable("Should fail on a diagnostic of any severity",
		func(severity protocol.DiagnosticSeverity) {
			diags := diagnostics.Diagnostics{diagnosticAt(0, 0, severity, "x")}
			Expect(diags).ToNot(HaveNoDiagnostics())
			Expect(&diags).ToNot(HaveNoDiagnostics())
		},
		Entry("error", protocol.DiagnosticSeverityError),
		Entry("warning", protocol.DiagnosticSeverityWarning),
		Entry("information", protocol.DiagnosticSeverityInformation),
		Entry("hint", protocol.DiagnosticSeverityHint),
	)

	It("Should print each diagnostic with its location and severity", func() {
		diags := diagnostics.Diagnostics{
			diagnosticAt(2, 4, protocol.DiagnosticSeverityError, "undefined symbol"),
			diagnosticAt(5, 1, protocol.DiagnosticSeverityWarning, "unused variable"),
		}
		msg := HaveNoDiagnostics().FailureMessage(diags)
		Expect(msg).To(ContainSubstring("3:4 error: undefined symbol"))
		Expect(msg).To(ContainSubstring("6:1 warning: unused variable"))
	})

	It("Should pass on empty Files", func() {
		Expect(diagnostics.NewFiles()).To(HaveNoDiagnostics())
		Expect((*diagnostics.Files)(nil)).To(HaveNoDiagnostics())
	})

	It("Should fail on Files that hold a warning", func() {
		files := diagnostics.NewFiles()
		files.Report(
			"a.oracle",
			diagnosticAt(1, 2, protocol.DiagnosticSeverityWarning, "unused import"),
		)
		Expect(files).ToNot(HaveNoDiagnostics())
		Expect(HaveNoDiagnostics().FailureMessage(files)).To(SatisfyAll(
			ContainSubstring("found 1"),
			ContainSubstring("a.oracle:\n2:2 warning: unused import"),
		))
	})

	It("Should return an error for a value that is not Diagnostics", func() {
		Expect(HaveNoDiagnostics().Match("not diagnostics")).Error().
			To(MatchError(ContainSubstring("but got string")))
	})

	It("Should explain a negated failure", func() {
		Expect(HaveNoDiagnostics().NegatedFailureMessage(diagnostics.Diagnostics{})).
			To(Equal("Expected at least one diagnostic, but found none"))
	})
})
