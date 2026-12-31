// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package parser_test

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/x/diagnostics"
	"go.lsp.dev/protocol"
)

// checkDiagnostics fails t when diags is not nil exactly when the parse of source gave
// no tree, or when a range of a diagnostic is outside source. A range can end one
// column past the end of a line, where the parser reports the end of the source.
func checkDiagnostics(
	t *testing.T,
	source string,
	hasTree bool,
	diags *diagnostics.Diagnostics,
) {
	t.Helper()
	if hasTree != (diags == nil) {
		t.Fatalf("tree %t with diagnostics %v for %q", hasTree, diags, source)
	}
	if diags == nil {
		return
	}
	if diags.Ok() {
		t.Fatalf("no tree and no error for %q", source)
	}
	lines := strings.Split(source, "\n")
	inside := func(p protocol.Position) bool {
		return int(p.Line) < len(lines) &&
			int(p.Character) <= utf8.RuneCountInString(lines[p.Line])+1
	}
	check := func(r protocol.Range) {
		t.Helper()
		ordered := r.Start.Line < r.End.Line ||
			r.Start.Line == r.End.Line && r.Start.Character <= r.End.Character
		if !ordered || !inside(r.Start) || !inside(r.End) {
			t.Fatalf("range %v is not inside %q", r, source)
		}
	}
	for _, d := range *diags {
		check(d.Range)
		for _, note := range d.Notes {
			check(note.Location.Range)
		}
		for _, fix := range d.Fixes {
			for _, edit := range fix.Edits {
				check(edit.Range)
			}
		}
	}
}

// FuzzParse asserts that no source makes a parse panic, that a parse gives either a
// tree or an error, and that each diagnostic points into the source.
func FuzzParse(f *testing.F) {
	for _, source := range []string{
		"",
		"x + 1",
		"x := 1\ny = x[0:2]\nreturn -y ^ 2",
		"authority (200 valve 100 plc.valve 50)",
		"import (\n\ttime\n\tmath.trig as trig\n)",
		"func add(x f64, y f64 = 1.5) f64 {\n\treturn x + y\n}",
		"func f(){c chan f64} (a i64, b str) {\n\tn $= 0\n\tn += 1\n\ta = n\n}",
		"func f() {\n\tfor i, v := [1, 2] {\n" +
			"\t\tif v > 1 { break } else { continue }\n\t}\n}",
		"struct Point {x f64, y f64 psi}\np := Point{x = 1, y = 2psi}",
		"sensor -> avg(window=5s) -> {high: alarm, low: next}",
		"true => main()\nsequence main() {\n\tstage a {\n\t\tp > 5psi => next\n\t}\n}",
		"0 -> valve-1 // comment\n/* block */ f\"{x:.2f} {y}\" -> log",
		"stage { a -> b, c = 3 }",
	} {
		f.Add(source, false, false)
		f.Add(source, true, true)
	}
	f.Fuzz(func(t *testing.T, source string, dashedNames, freeLines bool) {
		cfg := parser.Config{AllowDashedNames: dashedNames, FreeLines: freeLines}
		program, diags := parser.Parse(source, cfg)
		checkDiagnostics(t, source, program != nil, diags)
		body, diags := parser.ParseBody(source, cfg)
		checkDiagnostics(t, parser.WrapBlock(source), body != nil, diags)
	})
}
