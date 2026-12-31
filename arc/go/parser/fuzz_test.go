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

	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/x/diagnostics"
)

// checkDiagnostics fails t when diags is not nil exactly when the parse of source gave
// no tree, or when a diagnostic is outside source.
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
	last := uint32(strings.Count(source, "\n"))
	for _, d := range *diags {
		if d.Range.Start.Line > last || d.Range.End.Line > last {
			t.Fatalf("range %v is past line %d of %q", d.Range, last, source)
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
