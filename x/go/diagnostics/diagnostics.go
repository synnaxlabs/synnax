// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package diagnostics provides error, warning, and hint reporting for language
// analysis.
package diagnostics

import (
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/antlr4-go/antlr/v4"
	"github.com/synnaxlabs/x/errors"
	xmath "github.com/synnaxlabs/x/math"
	"go.lsp.dev/protocol"
)

// ErrReported marks an error whose cause already has a diagnostic. Add drops a
// diagnostic built from it, so one mistake reports once.
var ErrReported = errors.New("already reported")

// Advance returns the position reached by walking off bytes of body from pos, resetting
// the character on each newline. Positions are 0-indexed, matching protocol.Position.
func Advance(pos protocol.Position, body string, off int) protocol.Position {
	for i := 0; i < off && i < len(body); i++ {
		if body[i] == '\n' {
			pos.Line++
			pos.Character = 0
		} else {
			pos.Character++
		}
	}
	return pos
}

func severityLabel(s protocol.DiagnosticSeverity) string {
	switch s {
	case protocol.DiagnosticSeverityError:
		return "error"
	case protocol.DiagnosticSeverityWarning:
		return "warning"
	case protocol.DiagnosticSeverityInformation:
		return "info"
	case protocol.DiagnosticSeverityHint:
		return "hint"
	default:
		return fmt.Sprintf("severity(%d)", s)
	}
}

// HintProvider is implemented by errors that include a hint for fixing the issue.
type HintProvider interface {
	GetHint() string
}

// Fix is a change to the source that resolves a diagnostic.
type Fix struct {
	// Title names the change.
	Title string `json:"title"`
	// Edits are the replacements that make the change together.
	Edits []protocol.TextEdit `json:"edits"`
}

// Diagnostic represents a single compiler diagnostic message.
type Diagnostic struct {
	Code     ErrorCode                               `json:"code"`
	Message  string                                  `json:"message"`
	Severity protocol.DiagnosticSeverity             `json:"severity"`
	Range    protocol.Range                          `json:"range"`
	Notes    []protocol.DiagnosticRelatedInformation `json:"notes"`
	// Fixes each resolve the diagnostic on their own.
	Fixes []Fix `json:"fixes"`
	cause error
	// hinted is set when the first note is the hint of cause.
	hinted bool
}

func rangeOf(ctx antlr.ParserRuleContext) protocol.Range {
	if ctx == nil {
		return protocol.Range{}
	}
	start := ctx.GetStart()
	stop := ctx.GetStop()
	r := protocol.Range{Start: position(start)}
	switch {
	case stop == nil:
		r.End = tokenEnd(start)
	case unplaced(stop):
		r.End = r.Start
	default:
		r.End = tokenEnd(stop)
	}
	return r
}

// unplaced reports whether t has no place in the source, such as a token that error
// recovery makes at line 0 or column -1.
func unplaced(t antlr.Token) bool { return t.GetLine() < 1 || t.GetColumn() < 0 }

// position returns the start of t. ANTLR lines are 1-indexed, so the line drops by one.
// An unplaced token starts at 0.
func position(t antlr.Token) protocol.Position {
	return protocol.Position{
		Line:      xmath.MustNarrow[uint32](max(t.GetLine()-1, 0)),
		Character: xmath.MustNarrow[uint32](max(t.GetColumn(), 0)),
	}
}

// tokenEnd returns the position just past t. Characters count code points to match
// the ANTLR column of the start. The text of an unplaced token is a placeholder such as
// "<EOF>", so its end is its start.
func tokenEnd(t antlr.Token) protocol.Position {
	end := position(t)
	if unplaced(t) {
		return end
	}
	text := t.GetText()
	if i := strings.LastIndexByte(text, '\n'); i >= 0 {
		end.Line += xmath.MustNarrow[uint32](strings.Count(text, "\n"))
		end.Character = 0
		text = text[i+1:]
	}
	end.Character += xmath.MustNarrow[uint32](utf8.RuneCountInString(text))
	return end
}

// Error creates an error diagnostic from an existing error. It takes the kind that
// marks the error and the hint of a HintProvider, if the error has them.
func Error(err error, ctx antlr.ParserRuleContext) Diagnostic {
	d := Diagnostic{
		Severity: protocol.DiagnosticSeverityError,
		Message:  err.Error(),
		Range:    rangeOf(ctx),
		cause:    err,
	}
	if marked, ok := errors.AsType[*kindError](err); ok {
		d.Code, d.Severity = marked.kind.Code, marked.kind.Severity
		// The text of an error that wraps the marked error moves to the end.
		own := marked.Error()
		d.Message = marked.kind.describe(own)
		if outer, ok := strings.CutSuffix(err.Error(), own); ok && outer != "" {
			d.Message += " (" + strings.TrimSuffix(outer, ": ") + ")"
		}
	}
	var hp HintProvider
	if errors.As(err, &hp) {
		if hint := hp.GetHint(); hint != "" {
			d.Notes = append(
				d.Notes,
				protocol.DiagnosticRelatedInformation{Message: hint},
			)
			d.hinted = true
		}
	}
	return d
}

// Errorf creates an error diagnostic with a formatted message.
func Errorf(ctx antlr.ParserRuleContext, format string, args ...any) Diagnostic {
	return Diagnostic{
		Severity: protocol.DiagnosticSeverityError,
		Message:  fmt.Sprintf(format, args...),
		Range:    rangeOf(ctx),
	}
}

// Warningf creates a warning diagnostic with a formatted message.
func Warningf(ctx antlr.ParserRuleContext, format string, args ...any) Diagnostic {
	return Diagnostic{
		Severity: protocol.DiagnosticSeverityWarning,
		Message:  fmt.Sprintf(format, args...),
		Range:    rangeOf(ctx),
	}
}

// WithCode returns a copy of the diagnostic with the given error code.
func (d Diagnostic) WithCode(code ErrorCode) Diagnostic {
	d.Code = code
	return d
}

// WithRange returns a copy of the diagnostic with an explicit range, overriding the
// range of its context.
func (d Diagnostic) WithRange(start, end protocol.Position) Diagnostic {
	d.Range = protocol.Range{Start: start, End: end}
	return d
}

// WithNote returns a copy of the diagnostic with an additional note.
func (d Diagnostic) WithNote(note string) Diagnostic {
	if note != "" {
		d.Notes = append(d.Notes, protocol.DiagnosticRelatedInformation{Message: note})
	}
	return d
}

// Replacement is new text for the code at a node.
type Replacement struct {
	// Node is the code to replace.
	Node antlr.ParserRuleContext
	// Text is the new code.
	Text string
}

// WithFix attaches a fix that changes the code at ctx to newText, and its hint note.
func (d Diagnostic) WithFix(ctx antlr.ParserRuleContext, newText string) Diagnostic {
	return d.WithReplacements(Replacement{Node: ctx, Text: newText})
}

// WithReplacements attaches one fix that makes each replacement, and its hint note.
func (d Diagnostic) WithReplacements(replacements ...Replacement) Diagnostic {
	var (
		edits = make([]protocol.TextEdit, len(replacements))
		texts = make([]string, len(replacements))
	)
	for i, r := range replacements {
		edits[i] = protocol.TextEdit{Range: rangeOf(r.Node), NewText: r.Text}
		texts[i] = "`" + r.Text + "`"
	}
	to := strings.Join(texts, " and ")
	// The hint of one replacement names the code that it changes.
	hint := "hint: change to " + to
	if len(replacements) == 1 {
		start, stop := replacements[0].Node.GetStart(), replacements[0].Node.GetStop()
		hint = fmt.Sprintf(
			"hint: change `%s` to %s",
			start.GetInputStream().GetText(start.GetStart(), stop.GetStop()),
			to,
		)
	}
	note := protocol.DiagnosticRelatedInformation{Message: hint}
	if edits[0].Range != d.Range {
		note.Location.Range = edits[0].Range
	}
	if d.hinted {
		d.Notes, d.hinted = slices.Clone(d.Notes[1:]), false
	}
	d.Notes = append(d.Notes, note)
	return d.WithEdits("Change to "+to, edits...)
}

// WithEdits returns a copy of the diagnostic with a fix of the title and edits.
func (d Diagnostic) WithEdits(title string, edits ...protocol.TextEdit) Diagnostic {
	d.Fixes = append(d.Fixes, Fix{Title: title, Edits: edits})
	return d
}

// Diagnostics is a collection of diagnostic messages.
type Diagnostics []Diagnostic

var _ error = (*Diagnostics)(nil)

// Ok returns true if there are no error-level diagnostics. Warnings, info, and hints
// are allowed.
func (d *Diagnostics) Ok() bool {
	for _, diag := range *d {
		if diag.Severity == protocol.DiagnosticSeverityError {
			return false
		}
	}
	return true
}

// Empty returns true if there are no diagnostics at all.
func (d *Diagnostics) Empty() bool { return len(*d) == 0 }

// Error implements the error interface.
func (d *Diagnostics) Error() string { return d.String() }

// Unwrap returns the errors that the diagnostics were created from, so that errors.Is
// matches them.
func (d *Diagnostics) Unwrap() []error {
	var causes []error
	for _, diag := range *d {
		if diag.cause != nil {
			causes = append(causes, diag.cause)
		}
	}
	return causes
}

// Add appends diag unless its cause was already reported or an equal diagnostic sits
// at the same position.
func (d *Diagnostics) Add(diag Diagnostic) {
	if errors.Is(diag.cause, ErrReported) {
		return
	}
	for _, idx := range d.AtLocation(diag.Range.Start) {
		existing := (*d)[idx]
		if existing.Message == diag.Message {
			if diag.Severity < existing.Severity {
				(*d)[idx] = diag
			}
			return
		}
	}
	*d = append(*d, diag)
}

// Merge appends all diagnostics from other into d, using Add to preserve deduplication
// semantics.
func (d *Diagnostics) Merge(other Diagnostics) {
	for _, diag := range other {
		d.Add(diag)
	}
}

// AtLocation returns the indices of all diagnostics at the given position.
func (d *Diagnostics) AtLocation(start protocol.Position) []int {
	var indices []int
	for i, diag := range *d {
		if diag.Range.Start == start {
			indices = append(indices, i)
		}
	}
	return indices
}

// Errors returns only error-level diagnostics.
func (d *Diagnostics) Errors() []Diagnostic {
	var errors []Diagnostic
	for _, diag := range *d {
		if diag.Severity == protocol.DiagnosticSeverityError {
			errors = append(errors, diag)
		}
	}
	return errors
}

// String formats all diagnostics as a human-readable string with line:column severity:
// message format. The line:column prefix is omitted for diagnostics without a range.
func (d *Diagnostics) String() string {
	if len(*d) == 0 {
		return "analysis successful"
	}
	var sb strings.Builder
	for i, diag := range *d {
		if i > 0 {
			sb.WriteString("\n")
		}
		// Positions are stored 0-indexed; display lines 1-indexed for humans.
		if diag.Range != (protocol.Range{}) {
			_, _ = fmt.Fprintf(&sb,
				"%d:%d ",
				diag.Range.Start.Line+1,
				diag.Range.Start.Character,
			)
		}
		if diag.Code != "" {
			_, _ = fmt.Fprintf(&sb,
				"%s [%s]: %s",
				severityLabel(diag.Severity),
				diag.Code,
				diag.Message,
			)
		} else {
			_, _ = fmt.Fprintf(&sb,
				"%s: %s",
				severityLabel(diag.Severity),
				diag.Message,
			)
		}
		for _, note := range diag.Notes {
			sb.WriteString("\n")
			// Placed notes always set a non-zero End, so a zero Range means unplaced
			// even for a note at 0:0.
			if note.Location.Range != (protocol.Range{}) {
				start := note.Location.Range.Start
				_, _ = fmt.Fprintf(
					&sb,
					"  %d:%d note: %s",
					start.Line+1,
					start.Character,
					note.Message,
				)
			} else {
				_, _ = fmt.Fprintf(&sb, "  note: %s", note.Message)
			}
		}
	}
	return sb.String()
}
