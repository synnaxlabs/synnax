// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package diagnostics_test

import (
	"context"

	"github.com/antlr4-go/antlr/v4"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/x/diagnostics"
	"github.com/synnaxlabs/x/errors"
	"go.lsp.dev/protocol"
)

// fakeToken is a minimal antlr.Token with a fixed line, column, and text. source is the
// code the token is in, and start and stop are its first and last index there.
type fakeToken struct {
	line, column int
	text         string
	source       string
	start, stop  int
}

var _ antlr.Token = (*fakeToken)(nil)

func (t *fakeToken) GetSource() *antlr.TokenSourceCharStreamPair { return nil }
func (t *fakeToken) GetTokenType() int                           { return 0 }
func (t *fakeToken) GetChannel() int                             { return 0 }
func (t *fakeToken) GetStart() int                               { return t.start }
func (t *fakeToken) GetStop() int                                { return t.stop }
func (t *fakeToken) GetLine() int                                { return t.line }
func (t *fakeToken) GetColumn() int                              { return t.column }
func (t *fakeToken) GetText() string                             { return t.text }
func (t *fakeToken) SetText(text string)                         { t.text = text }
func (t *fakeToken) GetTokenIndex() int                          { return 0 }
func (t *fakeToken) SetTokenIndex(int)                           {}
func (t *fakeToken) GetTokenSource() antlr.TokenSource           { return nil }
func (t *fakeToken) GetInputStream() antlr.CharStream {
	return antlr.NewInputStream(t.source)
}
func (t *fakeToken) String() string { return t.text }

// ruleCtxAt builds a parser rule context spanning the given tokens; stop may be nil.
func ruleCtxAt(start, stop antlr.Token) antlr.ParserRuleContext {
	ctx := antlr.NewBaseParserRuleContext(nil, -1)
	ctx.SetStart(start)
	ctx.SetStop(stop)
	return ctx
}

// hintedError is an error carrying a fix hint via GetHint.
type hintedError struct{ msg, hint string }

func (e hintedError) Error() string   { return e.msg }
func (e hintedError) GetHint() string { return e.hint }

func info(msg string) diagnostics.Diagnostic {
	return diagnostics.Diagnostic{
		Severity: protocol.DiagnosticSeverityInformation,
		Message:  msg,
	}
}

func hint(msg string) diagnostics.Diagnostic {
	return diagnostics.Diagnostic{
		Severity: protocol.DiagnosticSeverityHint,
		Message:  msg,
	}
}

var _ = Describe("Diagnostics", func() {
	It("Should unwrap to the errors the diagnostics were created from", func() {
		var d diagnostics.Diagnostics
		d.Add(diagnostics.Error(context.Canceled, nil))
		Expect(&d).To(MatchError(context.Canceled))
	})

	It("Should drop a diagnostic whose cause was already reported", func() {
		var d diagnostics.Diagnostics
		d.Add(diagnostics.Error(errors.Wrap(diagnostics.ErrReported, "follow-up"), nil))
		Expect(d.Empty()).To(BeTrue())
	})

	Describe("Deduplication", func() {
		It("Should not add duplicate errors with same location and message", func() {
			var d diagnostics.Diagnostics
			err := errors.New("undefined symbol: x")
			d.Add(diagnostics.Error(err, nil))
			d.Add(diagnostics.Error(err, nil))
			d.Add(diagnostics.Error(err, nil))
			Expect(d).To(HaveLen(1))
		})

		It("Should allow errors with different messages at same location", func() {
			var d diagnostics.Diagnostics
			d.Add(
				diagnostics.Diagnostic{
					Range: protocol.Range{
						Start: protocol.Position{Line: 1, Character: 0},
					},
					Message:  "error one",
					Severity: protocol.DiagnosticSeverityError,
				},
			)
			d.Add(
				diagnostics.Diagnostic{
					Range: protocol.Range{
						Start: protocol.Position{Line: 1, Character: 0},
					},
					Message:  "error two",
					Severity: protocol.DiagnosticSeverityError,
				},
			)
			Expect(d).To(HaveLen(2))
		})

		It("Should allow errors with same message at different locations", func() {
			var d diagnostics.Diagnostics
			d.Add(
				diagnostics.Diagnostic{
					Range: protocol.Range{
						Start: protocol.Position{Line: 1, Character: 0},
					},
					Message:  "same error",
					Severity: protocol.DiagnosticSeverityError,
				},
			)
			d.Add(
				diagnostics.Diagnostic{
					Range: protocol.Range{
						Start: protocol.Position{Line: 2, Character: 0},
					},
					Message:  "same error",
					Severity: protocol.DiagnosticSeverityError,
				},
			)
			d.Add(
				diagnostics.Diagnostic{
					Range: protocol.Range{
						Start: protocol.Position{Line: 1, Character: 5},
					},
					Message:  "same error",
					Severity: protocol.DiagnosticSeverityError,
				},
			)
			Expect(d).To(HaveLen(3))
		})

		It("Should deduplicate warnings", func() {
			var d diagnostics.Diagnostics
			d.Add(diagnostics.Warningf(nil, "unused variable"))
			d.Add(diagnostics.Warningf(nil, "unused variable"))
			Expect(d).To(HaveLen(1))
		})

		It("Should deduplicate info messages", func() {
			var d diagnostics.Diagnostics
			d.Add(info("info message"))
			d.Add(info("info message"))
			Expect(d).To(HaveLen(1))
		})

		It("Should deduplicate hints", func() {
			var d diagnostics.Diagnostics
			d.Add(hint("hint message"))
			d.Add(hint("hint message"))
			Expect(d).To(HaveLen(1))
		})

		It("Should keep higher severity when error comes first", func() {
			var d diagnostics.Diagnostics
			d.Add(
				diagnostics.Diagnostic{
					Range: protocol.Range{
						Start: protocol.Position{Line: 1, Character: 0},
					},
					Message:  "same message",
					Severity: protocol.DiagnosticSeverityError,
				},
			)
			d.Add(
				diagnostics.Diagnostic{
					Range: protocol.Range{
						Start: protocol.Position{Line: 1, Character: 0},
					},
					Message:  "same message",
					Severity: protocol.DiagnosticSeverityWarning,
				},
			)
			Expect(d).To(HaveLen(1))
			Expect(d[0].Severity).To(Equal(protocol.DiagnosticSeverityError))
		})

		It("Should replace warning with error when error comes second", func() {
			var d diagnostics.Diagnostics
			d.Add(
				diagnostics.Diagnostic{
					Range: protocol.Range{
						Start: protocol.Position{Line: 1, Character: 0},
					},
					Message:  "same message",
					Severity: protocol.DiagnosticSeverityWarning,
				},
			)
			d.Add(
				diagnostics.Diagnostic{
					Range: protocol.Range{
						Start: protocol.Position{Line: 1, Character: 0},
					},
					Message:  "same message",
					Severity: protocol.DiagnosticSeverityError,
				},
			)
			Expect(d).To(HaveLen(1))
			Expect(d[0].Severity).To(Equal(protocol.DiagnosticSeverityError))
		})

		It("Should keep error when hint comes second", func() {
			var d diagnostics.Diagnostics
			d.Add(
				diagnostics.Diagnostic{
					Range: protocol.Range{
						Start: protocol.Position{Line: 1, Character: 0},
					},
					Message:  "issue",
					Severity: protocol.DiagnosticSeverityError,
				},
			)
			d.Add(
				diagnostics.Diagnostic{
					Range: protocol.Range{
						Start: protocol.Position{Line: 1, Character: 0},
					},
					Message:  "issue",
					Severity: protocol.DiagnosticSeverityHint,
				},
			)
			Expect(d).To(HaveLen(1))
			Expect(d[0].Severity).To(Equal(protocol.DiagnosticSeverityError))
		})

		It("Should replace info with warning", func() {
			var d diagnostics.Diagnostics
			d.Add(
				diagnostics.Diagnostic{
					Range: protocol.Range{
						Start: protocol.Position{Line: 1, Character: 0},
					},
					Message:  "x",
					Severity: protocol.DiagnosticSeverityInformation,
				},
			)
			d.Add(
				diagnostics.Diagnostic{
					Range: protocol.Range{
						Start: protocol.Position{Line: 1, Character: 0},
					},
					Message:  "x",
					Severity: protocol.DiagnosticSeverityWarning,
				},
			)
			Expect(d).To(HaveLen(1))
			Expect(d[0].Severity).To(Equal(protocol.DiagnosticSeverityWarning))
		})

		It("Should replace hint with info", func() {
			var d diagnostics.Diagnostics
			d.Add(
				diagnostics.Diagnostic{
					Range: protocol.Range{
						Start: protocol.Position{Line: 1, Character: 0},
					},
					Message:  "x",
					Severity: protocol.DiagnosticSeverityHint,
				},
			)
			d.Add(
				diagnostics.Diagnostic{
					Range: protocol.Range{
						Start: protocol.Position{Line: 1, Character: 0},
					},
					Message:  "x",
					Severity: protocol.DiagnosticSeverityInformation,
				},
			)
			Expect(d).To(HaveLen(1))
			Expect(d[0].Severity).To(Equal(protocol.DiagnosticSeverityInformation))
		})

		It("Should keep warning over hint", func() {
			var d diagnostics.Diagnostics
			d.Add(
				diagnostics.Diagnostic{
					Range: protocol.Range{
						Start: protocol.Position{Line: 1, Character: 0},
					},
					Message:  "x",
					Severity: protocol.DiagnosticSeverityWarning,
				},
			)
			d.Add(
				diagnostics.Diagnostic{
					Range: protocol.Range{
						Start: protocol.Position{Line: 1, Character: 0},
					},
					Message:  "x",
					Severity: protocol.DiagnosticSeverityHint,
				},
			)
			Expect(d).To(HaveLen(1))
			Expect(d[0].Severity).To(Equal(protocol.DiagnosticSeverityWarning))
		})

		It("Should converge to highest severity across multiple adds", func() {
			var d diagnostics.Diagnostics
			d.Add(
				diagnostics.Diagnostic{
					Range: protocol.Range{
						Start: protocol.Position{Line: 1, Character: 0},
					},
					Message:  "x",
					Severity: protocol.DiagnosticSeverityHint,
				},
			)
			d.Add(
				diagnostics.Diagnostic{
					Range: protocol.Range{
						Start: protocol.Position{Line: 1, Character: 0},
					},
					Message:  "x",
					Severity: protocol.DiagnosticSeverityInformation,
				},
			)
			d.Add(
				diagnostics.Diagnostic{
					Range: protocol.Range{
						Start: protocol.Position{Line: 1, Character: 0},
					},
					Message:  "x",
					Severity: protocol.DiagnosticSeverityWarning,
				},
			)
			d.Add(
				diagnostics.Diagnostic{
					Range: protocol.Range{
						Start: protocol.Position{Line: 1, Character: 0},
					},
					Message:  "x",
					Severity: protocol.DiagnosticSeverityError,
				},
			)
			Expect(d).To(HaveLen(1))
			Expect(d[0].Severity).To(Equal(protocol.DiagnosticSeverityError))
		})

		It("Should track multiple different messages at same location", func() {
			var d diagnostics.Diagnostics
			d.Add(
				diagnostics.Diagnostic{
					Range: protocol.Range{
						Start: protocol.Position{Line: 5, Character: 10},
					},
					Message:  "msg1",
					Severity: protocol.DiagnosticSeverityError,
				},
			)
			d.Add(
				diagnostics.Diagnostic{
					Range: protocol.Range{
						Start: protocol.Position{Line: 5, Character: 10},
					},
					Message:  "msg2",
					Severity: protocol.DiagnosticSeverityWarning,
				},
			)
			d.Add(
				diagnostics.Diagnostic{
					Range: protocol.Range{
						Start: protocol.Position{Line: 5, Character: 10},
					},
					Message:  "msg3",
					Severity: protocol.DiagnosticSeverityHint,
				},
			)
			Expect(d).To(HaveLen(3))
		})
	})

	Describe("AtLocation", func() {
		It("Should return empty slice when no diagnostics at location", func() {
			var d diagnostics.Diagnostics
			d.Add(
				diagnostics.Diagnostic{
					Range: protocol.Range{
						Start: protocol.Position{Line: 1, Character: 0},
					},
					Message:  "x",
					Severity: protocol.DiagnosticSeverityError,
				},
			)
			indices := d.AtLocation(protocol.Position{Line: 2, Character: 0})
			Expect(indices).To(BeEmpty())
		})

		It("Should return single index when one diagnostic at location", func() {
			var d diagnostics.Diagnostics
			d.Add(
				diagnostics.Diagnostic{
					Range: protocol.Range{
						Start: protocol.Position{Line: 1, Character: 0},
					},
					Message:  "x",
					Severity: protocol.DiagnosticSeverityError,
				},
			)
			indices := d.AtLocation(protocol.Position{Line: 1, Character: 0})
			Expect(indices).To(HaveLen(1))
			Expect(indices[0]).To(Equal(0))
		})

		It(
			"Should return multiple indices when multiple diagnostics at location",
			func() {
				var d diagnostics.Diagnostics
				d.Add(
					diagnostics.Diagnostic{
						Range: protocol.Range{
							Start: protocol.Position{Line: 1, Character: 0},
						},
						Message:  "msg1",
						Severity: protocol.DiagnosticSeverityError,
					},
				)
				d.Add(
					diagnostics.Diagnostic{
						Range: protocol.Range{
							Start: protocol.Position{Line: 2, Character: 5},
						},
						Message:  "other",
						Severity: protocol.DiagnosticSeverityWarning,
					},
				)
				d.Add(
					diagnostics.Diagnostic{
						Range: protocol.Range{
							Start: protocol.Position{Line: 1, Character: 0},
						},
						Message:  "msg2",
						Severity: protocol.DiagnosticSeverityInformation,
					},
				)
				d.Add(
					diagnostics.Diagnostic{
						Range: protocol.Range{
							Start: protocol.Position{Line: 1, Character: 0},
						},
						Message:  "msg3",
						Severity: protocol.DiagnosticSeverityHint,
					},
				)
				indices := d.AtLocation(protocol.Position{Line: 1, Character: 0})
				Expect(indices).To(HaveLen(3))
				Expect(indices).To(ContainElements(0, 2, 3))
			},
		)
	})

	Describe("Ok", func() {
		It("Should return true when empty", func() {
			var d diagnostics.Diagnostics
			Expect(d.Ok()).To(BeTrue())
		})

		It("Should return true when only warnings exist", func() {
			var d diagnostics.Diagnostics
			d.Add(diagnostics.Warningf(nil, "warning"))
			Expect(d.Ok()).To(BeTrue())
		})

		It("Should return true when only info exists", func() {
			var d diagnostics.Diagnostics
			d.Add(info("info"))
			Expect(d.Ok()).To(BeTrue())
		})

		It("Should return true when only hints exist", func() {
			var d diagnostics.Diagnostics
			d.Add(hint("hint"))
			Expect(d.Ok()).To(BeTrue())
		})

		It("Should return false when errors exist", func() {
			var d diagnostics.Diagnostics
			d.Add(diagnostics.Errorf(nil, "error"))
			Expect(d.Ok()).To(BeFalse())
		})

		It("Should return false when errors exist alongside warnings", func() {
			var d diagnostics.Diagnostics
			d.Add(diagnostics.Warningf(nil, "warning"))
			d.Add(diagnostics.Errorf(nil, "error"))
			d.Add(hint("hint"))
			Expect(d.Ok()).To(BeFalse())
		})
	})

	Describe("Errors", func() {
		It("Should return empty slice when no errors", func() {
			var d diagnostics.Diagnostics
			d.Add(diagnostics.Warningf(nil, "warning"))
			d.Add(hint("hint"))
			Expect(d.Errors()).To(BeEmpty())
		})

		It("Should return only error-level diagnostics", func() {
			var d diagnostics.Diagnostics
			d.Add(diagnostics.Errorf(nil, "error1"))
			d.Add(diagnostics.Warningf(nil, "warning"))
			d.Add(diagnostics.Errorf(nil, "error2"))
			d.Add(hint("hint"))
			errs := d.Errors()
			Expect(errs).To(HaveLen(2))
			Expect(errs[0].Message).To(Equal("error1"))
			Expect(errs[1].Message).To(Equal("error2"))
		})
	})

	Describe("Empty", func() {
		It("Should return true when no diagnostics", func() {
			var d diagnostics.Diagnostics
			Expect(d.Empty()).To(BeTrue())
		})

		It("Should return false when diagnostics exist", func() {
			var d diagnostics.Diagnostics
			d.Add(diagnostics.Warningf(nil, "warning"))
			Expect(d.Empty()).To(BeFalse())
		})
	})

	Describe("Merge", func() {
		It("Should merge diagnostics from another collection", func() {
			var d1, d2 diagnostics.Diagnostics
			d1.Add(diagnostics.Errorf(nil, "error1"))
			d2.Add(diagnostics.Errorf(nil, "error2"))
			d1.Merge(d2)
			Expect(d1).To(HaveLen(2))
		})

		It("Should deduplicate when merging", func() {
			var d1, d2 diagnostics.Diagnostics
			d1.Add(diagnostics.Errorf(nil, "same error"))
			d2.Add(diagnostics.Errorf(nil, "same error"))
			d1.Merge(d2)
			Expect(d1).To(HaveLen(1))
		})
	})

	Describe("String", func() {
		It("Should return success message when empty", func() {
			var d diagnostics.Diagnostics
			Expect(d.String()).To(Equal("analysis successful"))
		})

		It("Should format single diagnostic", func() {
			var d diagnostics.Diagnostics
			d.Add(diagnostics.Diagnostic{
				Range: protocol.Range{
					Start: protocol.Position{Line: 10, Character: 5},
				},
				Severity: protocol.DiagnosticSeverityError,
				Message:  "undefined symbol",
			})
			Expect(d.String()).To(Equal("11:5 error: undefined symbol"))
		})

		It("Should format multiple diagnostics with newlines", func() {
			var d diagnostics.Diagnostics
			d.Add(diagnostics.Diagnostic{
				Range: protocol.Range{
					Start: protocol.Position{Line: 1, Character: 0},
				},
				Severity: protocol.DiagnosticSeverityError,
				Message:  "first error",
			})
			d.Add(diagnostics.Diagnostic{
				Range: protocol.Range{
					Start: protocol.Position{Line: 2, Character: 10},
				},
				Severity: protocol.DiagnosticSeverityWarning,
				Message:  "a warning",
			})
			expected := "2:0 error: first error\n3:10 warning: a warning"
			Expect(d.String()).To(Equal(expected))
		})

		DescribeTable("Should render each severity label",
			func(sev protocol.DiagnosticSeverity, label string) {
				var d diagnostics.Diagnostics
				d.Add(diagnostics.Diagnostic{
					Range: protocol.Range{
						Start: protocol.Position{Line: 1, Character: 0},
					},
					Severity: sev,
					Message:  "m",
				})
				Expect(d.String()).To(Equal("2:0 " + label + ": m"))
			},
			Entry("info", protocol.DiagnosticSeverityInformation, "info"),
			Entry("hint", protocol.DiagnosticSeverityHint, "hint"),
			Entry("unknown", protocol.DiagnosticSeverity(99), "severity(99)"),
		)

		DescribeTable("Should omit the position for a diagnostic without a range",
			func(sev protocol.DiagnosticSeverity, label string) {
				var d diagnostics.Diagnostics
				d.Add(diagnostics.Diagnostic{Severity: sev, Message: "m"})
				Expect(d.String()).To(Equal(label + ": m"))
			},
			Entry("error", protocol.DiagnosticSeverityError, "error"),
			Entry("warning", protocol.DiagnosticSeverityWarning, "warning"),
			Entry("info", protocol.DiagnosticSeverityInformation, "info"),
			Entry("hint", protocol.DiagnosticSeverityHint, "hint"),
		)

		It("Should omit the position but keep the code without a range", func() {
			var d diagnostics.Diagnostics
			d.Add(diagnostics.Diagnostic{
				Severity: protocol.DiagnosticSeverityError,
				Code:     "TEST002",
				Message:  "wrong arg count",
			})
			Expect(d.String()).To(Equal("error [TEST002]: wrong arg count"))
		})

		It("Should mix positioned and unpositioned diagnostics", func() {
			var d diagnostics.Diagnostics
			d.Add(diagnostics.Diagnostic{
				Range: protocol.Range{
					Start: protocol.Position{Line: 1, Character: 0},
				},
				Severity: protocol.DiagnosticSeverityError,
				Message:  "first error",
			})
			d.Add(diagnostics.Error(errors.New("edge mismatch"), nil))
			Expect(d.String()).To(Equal("2:0 error: first error\nerror: edge mismatch"))
		})

		It("Should keep the position for a token at line 1 column 0", func() {
			var d diagnostics.Diagnostics
			ctx := ruleCtxAt(&fakeToken{line: 1, column: 0, text: "x"}, nil)
			d.Add(diagnostics.Errorf(ctx, "m"))
			Expect(d.String()).To(Equal("1:0 error: m"))
		})

		It("Should give a token with no place in the source an empty range", func() {
			ctx := ruleCtxAt(&fakeToken{line: 0, column: -1, text: "<EOF>"}, nil)
			Expect(diagnostics.Errorf(ctx, "m").Range).To(Equal(protocol.Range{}))
		})

		It("Should end at the start when the stop has no place in the source", func() {
			ctx := ruleCtxAt(
				&fakeToken{line: 4, column: 2, text: "x"},
				&fakeToken{line: 0, column: -1, text: "<missing ';'>"},
			)
			start := protocol.Position{Line: 3, Character: 2}
			Expect(diagnostics.Errorf(ctx, "m").Range).To(Equal(protocol.Range{
				Start: start,
				End:   start,
			}))
		})

		It("Should keep the position set by WithRange", func() {
			var d diagnostics.Diagnostics
			d.Add(diagnostics.Error(errors.New("m"), nil).WithRange(
				protocol.Position{Line: 3, Character: 2},
				protocol.Position{Line: 3, Character: 5},
			))
			Expect(d.String()).To(Equal("4:2 error: m"))
		})

		It("Should render notes without a position", func() {
			var d diagnostics.Diagnostics
			d.Add(diagnostics.Error(hintedError{msg: "m", hint: "use f64(value)"}, nil))
			Expect(d.String()).To(Equal("error: m\n  note: use f64(value)"))
		})

		It("Should separate multiple unpositioned diagnostics with newlines", func() {
			var d diagnostics.Diagnostics
			d.Add(diagnostics.Error(errors.New("first"), nil))
			d.Add(diagnostics.Warningf(nil, "second"))
			Expect(d.String()).To(Equal("error: first\nwarning: second"))
		})
	})

	Describe("Add methods with nil context", func() {
		It("Should handle nil context for Error", func() {
			var d diagnostics.Diagnostics
			d.Add(diagnostics.Error(errors.New("error"), nil))
			Expect(d).To(HaveLen(1))
			Expect(d[0].Range.Start.Line).To(BeZero())
			Expect(d[0].Range.Start.Character).To(BeZero())
		})

		It("Should handle nil context for Warningf", func() {
			var d diagnostics.Diagnostics
			d.Add(diagnostics.Warningf(nil, "warning"))
			Expect(d).To(HaveLen(1))
			Expect(d[0].Severity).To(Equal(protocol.DiagnosticSeverityWarning))
		})
	})

	Describe("Error Codes", func() {
		It("Should add error with code", func() {
			var d diagnostics.Diagnostics
			d.Add(diagnostics.Errorf(nil, "type error").WithCode("TEST001"))
			Expect(d).To(HaveLen(1))
			Expect(d[0].Code).To(Equal(diagnostics.ErrorCode("TEST001")))
			Expect(d[0].Message).To(Equal("type error"))
		})

		It("Should format error code in string output", func() {
			var d diagnostics.Diagnostics
			d.Add(diagnostics.Diagnostic{
				Range: protocol.Range{
					Start: protocol.Position{Line: 1, Character: 5},
				},
				Severity: protocol.DiagnosticSeverityError,
				Code:     "TEST002",
				Message:  "wrong arg count",
			})
			Expect(d.String()).To(Equal("2:5 error [TEST002]: wrong arg count"))
		})
	})

	Describe("Notes", func() {
		It("Should add error with note", func() {
			var d diagnostics.Diagnostics
			d.Add(
				diagnostics.Error(errors.New("type mismatch"), nil).
					WithNote("expected i64"),
			)
			Expect(d).To(HaveLen(1))
			Expect(d[0].Notes).To(HaveLen(1))
			Expect(d[0].Notes[0].Message).To(Equal("expected i64"))
		})

		It("Should add error with code and note", func() {
			var d diagnostics.Diagnostics
			d.Add(
				diagnostics.Errorf(nil, "wrong type").
					WithCode("TEST003").
					WithNote("signature: add(x i64, y i64) i64"),
			)
			Expect(d).To(HaveLen(1))
			Expect(d[0].Code).To(Equal(diagnostics.ErrorCode("TEST003")))
			Expect(d[0].Notes).To(HaveLen(1))
			Expect(d[0].Notes[0].Message).To(Equal("signature: add(x i64, y i64) i64"))
		})

		It("Should format notes in string output", func() {
			var d diagnostics.Diagnostics
			d.Add(diagnostics.Diagnostic{
				Range: protocol.Range{
					Start: protocol.Position{Line: 1, Character: 0},
				},
				Severity: protocol.DiagnosticSeverityError,
				Message:  "error msg",
				Notes: []protocol.DiagnosticRelatedInformation{
					{Message: "additional context"},
				},
			})
			str := d.String()
			Expect(str).To(ContainSubstring("error msg"))
			Expect(str).To(ContainSubstring("note: additional context"))
		})

		It("Should format note with position", func() {
			var d diagnostics.Diagnostics
			d.Add(diagnostics.Diagnostic{
				Range: protocol.Range{
					Start: protocol.Position{Line: 5, Character: 2},
				},
				Severity: protocol.DiagnosticSeverityError,
				Message:  "error here",
				Notes: []protocol.DiagnosticRelatedInformation{{
					Message: "related to this",
					Location: protocol.Location{Range: protocol.Range{
						Start: protocol.Position{Line: 3, Character: 10},
					}},
				}},
			})
			str := d.String()
			Expect(str).To(ContainSubstring("4:10 note: related to this"))
		})

		Describe("Kind", func() {
			var kind diagnostics.Kind
			BeforeEach(func() {
				kind = diagnostics.Kind{
					Code:     "TEST004",
					Severity: protocol.DiagnosticSeverityWarning,
					Message:  "deprecated symbol",
				}
			})

			It("Should make a diagnostic of the kind at the context", func() {
				d := kind.At(
					ruleCtxAt(
						&fakeToken{line: 3, column: 4, text: "now"},
						&fakeToken{line: 3, column: 4, text: "now"},
					),
				)
				Expect(d.Code).To(Equal(diagnostics.ErrorCode("TEST004")))
				Expect(d.Severity).To(Equal(protocol.DiagnosticSeverityWarning))
				Expect(d.Message).To(Equal("deprecated symbol"))
				Expect(d.Range).To(Equal(protocol.Range{
					Start: protocol.Position{Line: 2, Character: 4},
					End:   protocol.Position{Line: 2, Character: 7},
				}))
			})
		})

		Describe("Kind.Atf", func() {
			It("Should give the diagnostic the message of the format", func() {
				kind := diagnostics.Kind{
					Code:     "TEST006",
					Severity: protocol.DiagnosticSeverityWarning,
				}
				d := kind.Atf(
					ruleCtxAt(&fakeToken{line: 3, column: 4, text: "x"}, nil),
					"cannot use %s in %s",
					"x",
					"a loop",
				)
				Expect(d.Code).To(Equal(diagnostics.ErrorCode("TEST006")))
				Expect(d.Severity).To(Equal(protocol.DiagnosticSeverityWarning))
				Expect(d.Message).To(Equal("cannot use x in a loop"))
				Expect(
					d.Range.Start,
				).To(Equal(protocol.Position{Line: 2, Character: 4}))
			})

			DescribeTable("Should start the message with the headline of the kind",
				func(detail, message string) {
					kind := diagnostics.Kind{Code: "TEST009", Message: "type mismatch"}
					Expect(kind.Atf(nil, "%s", detail).Message).To(Equal(message))
					Expect(
						kind.Wrap(errors.New(detail), nil).Message,
					).To(Equal(message))
					Expect(diagnostics.Error(kind.Errorf("%s", detail), nil).Message).
						To(Equal(message))
				},
				Entry("a detail", "expected i32", "type mismatch: expected i32"),
				Entry(
					"a detail that starts with the headline",
					"type mismatch: expected i32",
					"type mismatch: expected i32",
				),
				Entry(
					"a detail that ends with the headline",
					"x has a type mismatch",
					"x has a type mismatch",
				),
				Entry(
					"a detail that ends with the headline joined to a word",
					"x has atype mismatch",
					"type mismatch: x has atype mismatch",
				),
			)

			It("Should move the text of a wrapping error to the end", func() {
				kind := diagnostics.Kind{Code: "TEST010", Message: "type mismatch"}
				err := errors.Wrap(
					kind.Errorf("type mismatch: expected i32"),
					"bad default",
				)
				Expect(diagnostics.Error(err, nil).Message).
					To(Equal("type mismatch: expected i32 (bad default)"))
			})

			It("Should leave the range empty with no context", func() {
				d := diagnostics.Kind{Code: "TEST007"}.Atf(nil, "too large")
				Expect(d.Range).To(Equal(protocol.Range{}))
			})
		})

		Describe("Kind.Mark", func() {
			var kind diagnostics.Kind
			BeforeEach(func() {
				kind = diagnostics.Kind{
					Code:     "TEST008",
					Severity: protocol.DiagnosticSeverityWarning,
				}
			})

			It("Should give the diagnostic of a marked error the kind", func() {
				d := diagnostics.Error(kind.Errorf("value %d out of range", 300), nil)
				Expect(d.Code).To(Equal(diagnostics.ErrorCode("TEST008")))
				Expect(d.Severity).To(Equal(protocol.DiagnosticSeverityWarning))
				Expect(d.Message).To(Equal("value 300 out of range"))
			})

			It("Should keep the kind and the hint under a wrapping error", func() {
				marked := kind.Mark(hintedError{msg: "type mismatch", hint: "cast it"})
				d := diagnostics.Error(errors.Wrap(marked, "bad default"), nil)
				Expect(d.Code).To(Equal(diagnostics.ErrorCode("TEST008")))
				Expect(d.Message).To(Equal("type mismatch (bad default)"))
				Expect(d.Notes).To(Equal([]protocol.DiagnosticRelatedInformation{
					{Message: "cast it"},
				}))
			})

			It("Should leave an unmarked error with no code", func() {
				d := diagnostics.Error(errors.New("plain"), nil)
				Expect(d.Code).To(BeEmpty())
				Expect(d.Severity).To(Equal(protocol.DiagnosticSeverityError))
			})
		})

		Describe("Kind.Wrap", func() {
			It("Should give the diagnostic of an error the code and severity", func() {
				kind := diagnostics.Kind{
					Code:     "TEST005",
					Severity: protocol.DiagnosticSeverityWarning,
				}
				d := kind.Wrap(
					hintedError{msg: "type mismatch", hint: "hint: use f64(value)"},
					ruleCtxAt(&fakeToken{line: 3, column: 4, text: "x"}, nil),
				)
				Expect(d.Code).To(Equal(diagnostics.ErrorCode("TEST005")))
				Expect(d.Severity).To(Equal(protocol.DiagnosticSeverityWarning))
				Expect(d.Message).To(Equal("type mismatch"))
				Expect(
					d.Range.Start,
				).To(Equal(protocol.Position{Line: 2, Character: 4}))
				Expect(d.Notes).To(Equal([]protocol.DiagnosticRelatedInformation{
					{Message: "hint: use f64(value)"},
				}))
			})
		})

		Describe("WithEdits", func() {
			It("Should add a fix with the title and the edits", func() {
				edits := []protocol.TextEdit{
					{NewText: "import time\n\n"},
					{
						Range: protocol.Range{
							Start: protocol.Position{Line: 2, Character: 4},
							End:   protocol.Position{Line: 2, Character: 7},
						},
						NewText: "time.now",
					},
				}
				d := diagnostics.Errorf(nil, "deprecated").
					WithEdits("Replace 'now' with 'time.now'", edits...)
				Expect(d.Fixes).To(Equal([]diagnostics.Fix{
					{Title: "Replace 'now' with 'time.now'", Edits: edits},
				}))
				Expect(d.Notes).To(BeEmpty())
			})
		})

		Describe("WithFix", func() {
			const source = "if x + 1 { }"
			var (
				first *fakeToken
				last  *fakeToken
				at    protocol.Range
			)
			BeforeEach(func() {
				first = &fakeToken{
					line:   1,
					column: 3,
					text:   "x",
					source: source,
					start:  3,
				}
				last = &fakeToken{
					line: 1, column: 7, text: "1", source: source, start: 7, stop: 7,
				}
				at = protocol.Range{
					Start: protocol.Position{Character: 3},
					End:   protocol.Position{Character: 8},
				}
			})

			It("Should add a fix and a hint at the range of the diagnostic", func() {
				ctx := ruleCtxAt(first, last)
				d := diagnostics.Warningf(ctx, "numeric").WithFix(ctx, "x + 1 != 0")
				Expect(d.Fixes).To(Equal([]diagnostics.Fix{{
					Title: "Change to `x + 1 != 0`",
					Edits: []protocol.TextEdit{{Range: at, NewText: "x + 1 != 0"}},
				}}))
				Expect(d.Notes).To(Equal([]protocol.DiagnosticRelatedInformation{
					{Message: "hint: change `x + 1` to `x + 1 != 0`"},
				}))
			})

			It("Should place the hint of a fix at another range", func() {
				d := diagnostics.Warningf(ruleCtxAt(first, nil), "numeric").
					WithFix(ruleCtxAt(first, last), "x + 1 != 0")
				Expect(d.Fixes).To(Equal([]diagnostics.Fix{{
					Title: "Change to `x + 1 != 0`",
					Edits: []protocol.TextEdit{{Range: at, NewText: "x + 1 != 0"}},
				}}))
				Expect(d.Notes).To(Equal([]protocol.DiagnosticRelatedInformation{{
					Message:  "hint: change `x + 1` to `x + 1 != 0`",
					Location: protocol.Location{Range: at},
				}}))
			})

			It("Should take the place of the hint from the error", func() {
				ctx := ruleCtxAt(first, last)
				d := diagnostics.Error(hintedError{msg: "m", hint: "use f64(value)"}, ctx).
					WithFix(ctx, "f64(x + 1)")
				Expect(d.Notes).To(Equal([]protocol.DiagnosticRelatedInformation{
					{Message: "hint: change `x + 1` to `f64(x + 1)`"},
				}))
			})

			It("Should keep each fix", func() {
				ctx := ruleCtxAt(first, last)
				d := diagnostics.Warningf(ctx, "numeric").
					WithFix(ctx, "x + 1 != 0").
					WithFix(ctx, "true")
				Expect(d.Fixes).To(HaveLen(2))
				Expect(d.Notes).To(HaveLen(2))
			})
		})

		Describe("WithReplacements", func() {
			const source = "if x + 1 { }"
			var (
				x     *fakeToken
				one   *fakeToken
				atX   protocol.Range
				atOne protocol.Range
			)
			BeforeEach(func() {
				x = &fakeToken{
					line: 1, column: 3, text: "x", source: source, start: 3, stop: 3,
				}
				one = &fakeToken{
					line: 1, column: 7, text: "1", source: source, start: 7, stop: 7,
				}
				atX = protocol.Range{
					Start: protocol.Position{Character: 3},
					End:   protocol.Position{Character: 4},
				}
				atOne = protocol.Range{
					Start: protocol.Position{Character: 7},
					End:   protocol.Position{Character: 8},
				}
			})

			It("Should add one fix and one hint for the replacements", func() {
				d := diagnostics.Warningf(ruleCtxAt(x, one), "numeric").
					WithReplacements(
						diagnostics.Replacement{Node: ruleCtxAt(x, x), Text: "y"},
						diagnostics.Replacement{Node: ruleCtxAt(one, one), Text: "2"},
					)
				Expect(d.Fixes).To(Equal([]diagnostics.Fix{{
					Title: "Change to `y` and `2`",
					Edits: []protocol.TextEdit{
						{Range: atX, NewText: "y"},
						{Range: atOne, NewText: "2"},
					},
				}}))
				Expect(d.Notes).To(Equal([]protocol.DiagnosticRelatedInformation{{
					Message:  "hint: change to `y` and `2`",
					Location: protocol.Location{Range: atX},
				}}))
			})

			It("Should panic with no replacements", func() {
				d := diagnostics.Warningf(ruleCtxAt(x, one), "numeric")
				Expect(func() { d.WithReplacements() }).To(Panic())
			})
		})

		It("Should skip empty note", func() {
			var d diagnostics.Diagnostics
			d.Add(diagnostics.Error(errors.New("error"), nil).WithNote(""))
			Expect(d).To(HaveLen(1))
			Expect(d[0].Notes).To(BeEmpty())
		})
	})

	Describe("Position.Advance", func() {
		DescribeTable(
			"Should walk body bytes and reset column on newlines",
			func(body string, start protocol.Position, off int, expected protocol.Position) {
				Expect(diagnostics.Advance(start, body, off)).To(Equal(expected))
			},
			Entry("zero offset returns start unchanged",
				"abc", protocol.Position{Line: 1, Character: 1}, 0,
				protocol.Position{Line: 1, Character: 1}),
			Entry("walks N non-newline bytes incrementing Col",
				"abc", protocol.Position{Line: 1, Character: 1}, 2,
				protocol.Position{Line: 1, Character: 3}),
			Entry("newline bumps Line and resets Col to 0",
				"a\nb", protocol.Position{Line: 1, Character: 1}, 2,
				protocol.Position{Line: 2, Character: 0}),
			Entry("consecutive newlines each reset Col",
				"\n\n", protocol.Position{Line: 1, Character: 1}, 2,
				protocol.Position{Line: 3, Character: 0}),
			Entry("mixed text and newline",
				"abc\ndef", protocol.Position{Line: 1, Character: 1}, 6,
				protocol.Position{Line: 2, Character: 2}),
			Entry("offset past len(body) clamps at end of body",
				"abc", protocol.Position{Line: 1, Character: 1}, 100,
				protocol.Position{Line: 1, Character: 4}),
			Entry("empty body returns start unchanged",
				"", protocol.Position{Line: 5, Character: 7}, 0,
				protocol.Position{Line: 5, Character: 7}),
			Entry("empty body with non-zero offset still returns start",
				"", protocol.Position{Line: 5, Character: 7}, 10,
				protocol.Position{Line: 5, Character: 7}),
			Entry("trailing newline lands on next line at col 0",
				"abc\n", protocol.Position{Line: 1, Character: 1}, 4,
				protocol.Position{Line: 2, Character: 0}),
			Entry("starts on a non-zero line and column",
				"xy", protocol.Position{Line: 7, Character: 3}, 2,
				protocol.Position{Line: 7, Character: 5}),
		)

		It("Should not mutate the receiver", func() {
			start := protocol.Position{Line: 1, Character: 1}
			_ = diagnostics.Advance(start, "a\nb", 3)
			Expect(start).To(Equal(protocol.Position{Line: 1, Character: 1}))
		})
	})

	DescribeTable("TokenStart",
		func(line, column int, expected protocol.Position) {
			t := &fakeToken{line: line, column: column, text: "x"}
			Expect(diagnostics.TokenStart(t)).To(Equal(expected))
		},
		Entry("Should drop the 1-indexed line by one", 3, 4,
			protocol.Position{Line: 2, Character: 4}),
		Entry("Should start a token at line 0 at line 0", 0, 4,
			protocol.Position{Character: 4}),
		Entry("Should start a token at column -1 at character 0", 3, -1,
			protocol.Position{Line: 2}),
		Entry("Should start a token with no place in the source at 0", 0, -1,
			protocol.Position{}),
	)

	DescribeTable("TokenEnd",
		func(line, column int, text string, expected protocol.Position) {
			t := &fakeToken{line: line, column: column, text: text}
			Expect(diagnostics.TokenEnd(t)).To(Equal(expected))
		},
		Entry("Should count the code points of the text", 3, 4, "é1",
			protocol.Position{Line: 2, Character: 6}),
		Entry("Should end a text with a newline on its last line", 3, 4, "a\nbc",
			protocol.Position{Line: 3, Character: 2}),
		Entry("Should end a token with no place in the source at its start", 0, -1,
			"<EOF>", protocol.Position{}),
		Entry("Should end a token at column -1 at its start", 3, -1, "<EOF>",
			protocol.Position{Line: 2}),
	)

	Describe("Diagnostic.WithRange", func() {
		It("Should override Start and End regardless of prior values", func() {
			d := diagnostics.Diagnostic{
				Range: protocol.Range{
					Start: protocol.Position{Line: 1, Character: 0},
					End:   protocol.Position{Line: 1, Character: 5},
				},
			}
			out := d.WithRange(
				protocol.Position{Line: 3, Character: 2},
				protocol.Position{Line: 3, Character: 8},
			)
			Expect(out.Range.Start).To(Equal(protocol.Position{Line: 3, Character: 2}))
			Expect(out.Range.End).To(Equal(protocol.Position{Line: 3, Character: 8}))
		})

		It("Should return a copy and leave the original unchanged", func() {
			d := diagnostics.Diagnostic{
				Range: protocol.Range{
					Start: protocol.Position{Line: 1, Character: 0},
					End:   protocol.Position{Line: 1, Character: 5},
				},
			}
			_ = d.WithRange(
				protocol.Position{Line: 9, Character: 9},
				protocol.Position{Line: 9, Character: 9},
			)
			Expect(d.Range.Start).To(Equal(protocol.Position{Line: 1, Character: 0}))
			Expect(d.Range.End).To(Equal(protocol.Position{Line: 1, Character: 5}))
		})

		It("Should preserve unrelated fields", func() {
			d := diagnostics.Diagnostic{
				Severity: protocol.DiagnosticSeverityWarning,
				Message:  "msg",
				Code:     "C001",
				Notes:    []protocol.DiagnosticRelatedInformation{{Message: "n"}},
			}
			out := d.WithRange(
				protocol.Position{Line: 2, Character: 0},
				protocol.Position{Line: 2, Character: 4},
			)
			Expect(out.Severity).To(Equal(protocol.DiagnosticSeverityWarning))
			Expect(out.Message).To(Equal("msg"))
			Expect(out.Code).To(Equal(diagnostics.ErrorCode("C001")))
			Expect(out.Notes).To(HaveLen(1))
		})
	})
})

var _ = Describe("Diagnostic.Range", func() {
	It("Should convert 1-indexed ANTLR lines to a 0-indexed range", func() {
		d := diagnostics.Errorf(ruleCtxAt(
			&fakeToken{line: 3, column: 4, text: "foo"},
			&fakeToken{line: 5, column: 2, text: "bar"},
		), "msg")
		Expect(d.Range.Start).To(Equal(protocol.Position{Line: 2, Character: 4}))
		Expect(d.Range.End).To(Equal(protocol.Position{Line: 4, Character: 5}))
	})

	It("Should derive the end from the start token when stop is missing", func() {
		d := diagnostics.Errorf(
			ruleCtxAt(&fakeToken{line: 2, column: 1, text: "name"}, nil),
			"msg",
		)
		Expect(d.Range.Start).To(Equal(protocol.Position{Line: 1, Character: 1}))
		Expect(d.Range.End).To(Equal(protocol.Position{Line: 1, Character: 5}))
	})

	It("Should count the stop token's characters, not its bytes", func() {
		d := diagnostics.Errorf(ruleCtxAt(
			&fakeToken{line: 1, column: 0, text: "x"},
			&fakeToken{line: 1, column: 4, text: `"°C"`},
		), "msg")
		Expect(d.Range.End).To(Equal(protocol.Position{Line: 0, Character: 8}))
	})

	It("Should end a multi-line stop token on its last line", func() {
		d := diagnostics.Errorf(ruleCtxAt(
			&fakeToken{line: 1, column: 0, text: "x"},
			&fakeToken{line: 1, column: 4, text: "`ab\ncd`"},
		), "msg")
		Expect(d.Range.End).To(Equal(protocol.Position{Line: 1, Character: 3}))
	})

	It("Should end a multi-line start token on its last line when stop is missing",
		func() {
			d := diagnostics.Errorf(
				ruleCtxAt(&fakeToken{line: 1, column: 4, text: "`ab\ncd`"}, nil),
				"msg",
			)
			Expect(d.Range.End).To(Equal(protocol.Position{Line: 1, Character: 3}))
		},
	)

	It("Should leave the range zero for a nil context", func() {
		d := diagnostics.Errorf(nil, "msg")
		Expect(d.Range).To(Equal(protocol.Range{}))
	})
})

var _ = Describe("Error with HintProvider", func() {
	It("Should extract a hint into a note", func() {
		d := diagnostics.Error(hintedError{msg: "bad type", hint: "use i64"}, nil)
		Expect(d.Message).To(Equal("bad type"))
		Expect(d.Notes).To(HaveLen(1))
		Expect(d.Notes[0].Message).To(Equal("use i64"))
	})

	It("Should skip an empty hint", func() {
		d := diagnostics.Error(hintedError{msg: "bad type"}, nil)
		Expect(d.Notes).To(BeEmpty())
	})
})

var _ = Describe("Diagnostics.Error", func() {
	It("Should report the formatted diagnostics as the error message", func() {
		d := diagnostics.Diagnostics{{
			Severity: protocol.DiagnosticSeverityError,
			Message:  "boom",
		}}
		var err error = &d
		Expect(err.Error()).To(Equal(d.String()))
	})
})
