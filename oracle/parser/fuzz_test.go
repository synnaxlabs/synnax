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

	"github.com/synnaxlabs/oracle/parser"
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
	}
}

// FuzzParse asserts that no source makes Parse panic, that it gives either a schema or
// an error, and that each diagnostic points into the source.
func FuzzParse(f *testing.F) {
	for _, source := range []string{
		"",
		"import \"schemas/x/label\"\n\n@go output \"core/pkg/label\"\n",
		"Key = uuid\nName string {\n    @validate required\n}",
		"Range struct {\n    key uuid { @key }\n" +
			"    name string = \"a\\n\"\n    n int32?\n}",
		"Page struct<T, K extends uuid = uuid> extends Base, x.Other {\n    -old\n}",
		"A struct {\n    rows map<string, Row<T>>\n    fixed uint8[16] = [1, 2]\n}",
		"A struct {\n    every TimeSpan = 1h30m\n" +
			"    rate Rate = 25Hz\n    p P = {x = -1.5}\n}",
		"State enum {\n    on = 1\n    off = \"off\" { @doc value \"Off.\" }\n}",
		"Shape union type kind Base {\n    circle Circle\n" +
			"    square { side float64 }\n    -line\n}",
		"A struct {\n    action rename { name string }\n    action drop = Drop\n}",
		"// line\n/* block */ @doc value \"\"\"\n    Text.\n\"\"\"",
		"Zones const Zone = [{key = \"utc\", offset = 0}]",
	} {
		f.Add(source)
	}
	f.Fuzz(func(t *testing.T, source string) {
		schema, diags := parser.Parse(source)
		checkDiagnostics(t, source, schema != nil, diags)
	})
}
