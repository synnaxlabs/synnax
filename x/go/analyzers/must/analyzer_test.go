// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package must_test

import (
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/x/analyzers/must"
	"golang.org/x/tools/go/analysis"
	"golang.org/x/tools/go/analysis/analysistest"
)

// fixTexts runs the analyzer on the testdata package pkg and returns the new text of
// each edit that its suggested fixes make.
func fixTexts(pkg string) []string {
	GinkgoHelper()
	results := analysistest.Run(GinkgoT(), analysistest.TestData(), must.Analyzer, pkg)
	Expect(results).ToNot(BeEmpty())
	var texts []string
	for _, r := range results {
		for _, d := range r.Diagnostics {
			for _, fix := range d.SuggestedFixes {
				for _, edit := range fix.TextEdits {
					texts = append(texts, string(edit.NewText))
				}
			}
		}
	}
	return texts
}

var _ = Describe("Analyzer", func() {
	It("Should keep a nil-accepting matcher's meaning through Error()", func() {
		succeed := func() (int, error) { return 1, nil }
		Expect(succeed()).Error().To(Or(Succeed(), MatchError("unreachable")))
	})

	It("Should detect Expect(err).ToNot(HaveOccurred()) patterns", func() {
		testdata := analysistest.TestData()
		results := analysistest.Run(
			GinkgoT(), testdata, must.Analyzer, "example",
		)
		Expect(results).ToNot(BeEmpty())
	})

	It("Should not duplicate the testutil import when it already exists", func() {
		Expect(fixTexts("hasimport")).
			ToNot(ContainElement(ContainSubstring("testutil")))
	})

	It("Should qualify MustSucceed with a testutil import that has no dot", func() {
		analysistest.RunWithSuggestedFixes(
			GinkgoT(), analysistest.TestData(), must.Analyzer, "namedimport",
		)
	})

	It("Should qualify MustSucceed and MustSucceed2 with a testutil alias", func() {
		analysistest.RunWithSuggestedFixes(
			GinkgoT(), analysistest.TestData(), must.Analyzer, "aliasimport",
		)
	})

	It("Should add a dot import when testutil is only a blank import", func() {
		texts := fixTexts("blankimport")
		Expect(texts).To(ContainElements(
			"result := MustSucceed(returnsValErr())",
			"\t. \"github.com/synnaxlabs/x/testutil\"\n",
		))
	})

	It("Should add testutil import when it does not exist", func() {
		testdata := analysistest.TestData()
		results := analysistest.Run(
			GinkgoT(), testdata, must.Analyzer, "example",
		)
		Expect(results).ToNot(BeEmpty())
		foundImportEdit := false
		for _, r := range results {
			for _, d := range r.Diagnostics {
				if !strings.Contains(d.Message, "import") {
					continue
				}
				for _, fix := range d.SuggestedFixes {
					for _, edit := range fix.TextEdits {
						if strings.Contains(string(edit.NewText), "testutil") {
							foundImportEdit = true
						}
					}
				}
			}
		}
		Expect(foundImportEdit).To(BeTrue())
	})

	It("Should produce correct fixed output with import", func() {
		testdata := analysistest.TestData()
		results := analysistest.Run(
			GinkgoT(), testdata, must.Analyzer, "example",
		)
		Expect(results).ToNot(BeEmpty())
		mustSucceedCount := 0
		for _, r := range results {
			for _, d := range r.Diagnostics {
				if strings.Contains(d.Message, "MustSucceed") {
					mustSucceedCount++
				}
			}
		}
		Expect(mustSucceedCount).To(BeNumerically(">=", 4))
	})

	It(
		"Should only emit a single import edit across multiple diagnostics in the same file",
		func() {
			testdata := analysistest.TestData()
			results := analysistest.Run(
				GinkgoT(), testdata, must.Analyzer, "example",
			)
			Expect(results).ToNot(BeEmpty())
			importEditCount := 0
			for _, r := range results {
				for _, d := range r.Diagnostics {
					for _, fix := range d.SuggestedFixes {
						for _, edit := range fix.TextEdits {
							if strings.Contains(string(edit.NewText), "testutil") {
								importEditCount++
							}
						}
					}
				}
			}
			Expect(importEditCount).To(Equal(1))
		},
	)

	It(
		"Should emit the import as its own separate diagnostic, not bundled into a code fix",
		func() {
			testdata := analysistest.TestData()
			results := analysistest.Run(
				GinkgoT(), testdata, must.Analyzer, "example",
			)
			Expect(results).ToNot(BeEmpty())
			// The import must be its own diagnostic so that golangci-lint can apply
			// it independently. If it's bundled as a second TextEdit inside a code
			// replacement diagnostic, golangci-lint silently drops it.
			foundImportDiagnostic := false
			for _, r := range results {
				for _, d := range r.Diagnostics {
					if strings.Contains(d.Message, "import") {
						Expect(d.SuggestedFixes).To(HaveLen(1))
						Expect(d.SuggestedFixes[0].TextEdits).To(HaveLen(1))
						Expect(string(d.SuggestedFixes[0].TextEdits[0].NewText)).To(
							ContainSubstring("testutil"),
						)
						foundImportDiagnostic = true
					}
				}
			}
			Expect(foundImportDiagnostic).To(BeTrue())
			// Also verify no code replacement diagnostic has a testutil import
			// edit bundled into it.
			for _, r := range results {
				for _, d := range r.Diagnostics {
					if !strings.Contains(d.Message, "import") {
						for _, fix := range d.SuggestedFixes {
							for _, edit := range fix.TextEdits {
								Expect(string(edit.NewText)).ToNot(
									ContainSubstring("testutil"),
								)
							}
						}
					}
				}
			}
		},
	)

	It("Should assert a captured error inline", func() {
		texts := fixTexts("example")
		Expect(texts).To(ContainElements(
			"Expect(returnsValErr()).Error().To(MatchError(errSentinel))",
			"Expect(returnsErr()).Should(Equal(errSentinel))",
			"Expect(returnsErr()).To(Succeed())",
			"Expect(returnsValErr()).Error().To(SatisfyAll(MatchError(errSentinel)))",
			"Expect(returnsValErr()).Error().To(SatisfyAny(MatchError(errSentinel), Equal(errSentinel)))",
			"Expect(returnsValErr()).Error().To(And(MatchError(errSentinel)))",
			"Expect(returnsValErr()).Error().Should(Or(Succeed(), MatchError(errSentinel)))",
		))
	})

	It("Should remove LHS and assignment when all LHS vars are blank", func() {
		Expect(fixTexts("example")).To(ContainElement(BeElementOf(
			"MustSucceed(returnsValErr())",
			"MustSucceed2(returnsTwoValErr())",
		)))
	})

	It("Should assign a result that is already declared with =", func() {
		texts := fixTexts("example")
		Expect(texts).To(ContainElement("r = MustSucceed(returnsValErr())"))
	})

	It("Should replace an asserted ok value with MustBeOK, but not changed", func() {
		analysistest.RunWithSuggestedFixes(
			GinkgoT(), analysistest.TestData(), must.Analyzer, "okalias",
		)
	})

	It("Should call MustBeOK without a qualifier inside testutil", func() {
		analysistest.RunWithSuggestedFixes(
			GinkgoT(),
			analysistest.TestData(),
			must.Analyzer,
			"github.com/synnaxlabs/x/testutil",
		)
	})

	It("Should add a dot import for MustBeOK when testutil is missing", func() {
		analysistest.RunWithSuggestedFixes(
			GinkgoT(), analysistest.TestData(), must.Analyzer, "okdot",
		)
	})

	It("Should replace Ok and Empty diagnostics checks with HaveNoDiagnostics", func() {
		analysistest.RunWithSuggestedFixes(
			GinkgoT(), analysistest.TestData(), must.Analyzer, "nodiag",
		)
	})

	It("Should qualify HaveNoDiagnostics with a diagnostics testutil alias", func() {
		analysistest.RunWithSuggestedFixes(
			GinkgoT(), analysistest.TestData(), must.Analyzer, "diagalias",
		)
	})

	It("Should qualify HaveNoDiagnostics with an unaliased import", func() {
		analysistest.RunWithSuggestedFixes(
			GinkgoT(), analysistest.TestData(), must.Analyzer, "diagplain",
		)
	})

	It("Should not add an import when diagnostics testutil is a dot import", func() {
		analysistest.RunWithSuggestedFixes(
			GinkgoT(), analysistest.TestData(), must.Analyzer, "diagdot",
		)
	})

	It("Should call HaveNoDiagnostics without a qualifier inside its package", func() {
		analysistest.RunWithSuggestedFixes(
			GinkgoT(),
			analysistest.TestData(),
			must.Analyzer,
			"github.com/synnaxlabs/x/diagnostics/testutil",
		)
	})

	It("Should add both testutil imports when a file needs both", func() {
		analysistest.RunWithSuggestedFixes(
			GinkgoT(), analysistest.TestData(), must.Analyzer, "diagboth",
		)
	})

	It("Should not flag the specs of the diagnostics package itself", func() {
		analysistest.Run(
			GinkgoT(),
			analysistest.TestData(),
			must.Analyzer,
			"github.com/synnaxlabs/x/diagnostics",
		)
	})

	It("Should not treat Expect on a Gomega value as the global Expect", func() {
		analysistest.Run(GinkgoT(), analysistest.TestData(), must.Analyzer, "gomega")
	})

	It("Should report without a fix when deleting the binding breaks the code", func() {
		results := analysistest.Run(
			GinkgoT(), analysistest.TestData(), must.Analyzer, "kept",
		)
		var diagnostics []analysis.Diagnostic
		for _, r := range results {
			diagnostics = append(diagnostics, r.Diagnostics...)
		}
		Expect(diagnostics).To(HaveEach(HaveField("SuggestedFixes", BeEmpty())))
	})
})
