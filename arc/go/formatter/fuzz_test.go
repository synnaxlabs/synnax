// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package formatter_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/synnaxlabs/arc/formatter"
	"github.com/synnaxlabs/arc/parser"
)

// contentOf returns the names, literals, and comments of source in sorted order,
// because
// the formatter can move a declaration and its comments. The formatter writes each line
// end as \n, also in a string. The comments have no white space, because the formatter
// can change their indent.
func contentOf(source string) []string {
	var content []string
	for _, token := range parser.NewLexer(source, parser.Config{}).GetAllTokens() {
		switch token.GetTokenType() {
		case parser.ArcLexerIDENTIFIER,
			parser.ArcLexerCHANNEL_PATH,
			parser.ArcLexerINTEGER_LITERAL,
			parser.ArcLexerFLOAT_LITERAL,
			parser.ArcLexerTRUE,
			parser.ArcLexerFALSE,
			parser.ArcLexerSTR_LITERAL,
			parser.ArcLexerSTR_LITERAL_MULTI:
			text := strings.ReplaceAll(token.GetText(), "\r\n", "\n")
			content = append(content, text)
		case parser.ArcLexerSINGLE_LINE_COMMENT,
			parser.ArcLexerMULTI_LINE_COMMENT:
			content = append(content, strings.Join(strings.Fields(token.GetText()), ""))
		}
	}
	slices.Sort(content)
	return content
}

// FuzzFormat asserts that no source makes the formatter panic, and that the format of a
// source that parses keeps each name, literal, and comment.
func FuzzFormat(f *testing.F) {
	for _, source := range []string{
		"",
		"x:=42 // answer",
		"import(\ntime\nmath.trig as trig\n)",
		"func add(x f64,y f64=1.5)f64{return x+y}",
		"func f(){c chan f64}(a i64,b str){\n\n\n\n\nn$=0\nn+=1\na=n}",
		"func f(){\nfor i,v:=[1,2]{\nif v>1{break}else{continue}\n}\n}",
		"struct Point {\nx f64, // one\nlonger f64 psi // two\n}\n" +
			"p:=Point{x=1,longer=2psi}",
		"sensor->avg(window=5s)->{high:alarm,low:next}",
		"start=>main()\nsequence main(){\nstage a{\n1->v\n\n// limit\n" +
			"x:=5\nx>5=>next\n}\n}",
		"/* block\n comment */ f\"{x:.2f} {y}\"->log",
		"`one\r\n  two`->log\r\n-y^2 ->out",
	} {
		f.Add(source, 0, strings.Count(source, "\n"))
	}
	f.Fuzz(func(t *testing.T, source string, startLine, endLine int) {
		formatted := []string{
			formatter.Format(source),
			formatter.FormatRange(source, startLine, endLine),
		}
		if program, _ := parser.Parse(source); program == nil {
			return
		}
		want := contentOf(source)
		for _, text := range formatted {
			if got := contentOf(text); !slices.Equal(got, want) {
				t.Fatalf(
					"%q formats to %q, which has %q, not %q",
					source,
					text,
					got,
					want,
				)
			}
		}
	})
}
