// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package ansi styles terminal text with 24-bit ANSI escape codes.
package ansi

// Style is the parameter list of an ANSI SGR escape code.
type Style string

// Colors of the Oracle CLI.
const (
	Purple  Style = "38;2;157;78;221"
	Pink    Style = "38;2;255;107;157"
	Cyan    Style = "38;2;0;217;255"
	Green   Style = "38;2;57;255;20"
	Yellow  Style = "38;2;255;230;109"
	Orange  Style = "38;2;255;159;28"
	Red     Style = "38;2;255;71;87"
	DimGray Style = "38;2;107;114;128"
)

// Bold returns s with bold text added.
func (s Style) Bold() Style { return "1;" + s }

// Render wraps text in the escape codes of s.
func (s Style) Render(text string) string {
	return "\x1b[" + string(s) + "m" + text + "\x1b[0m"
}
