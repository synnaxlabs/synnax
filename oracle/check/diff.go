// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package check

import (
	"fmt"
	"strings"
)

// unifiedDiff returns a short line-by-line diff between want and got. It does no LCS
// matching, because every byte difference in a generated file is a real change.
//
// The output stops after maxLines operations. A substitution counts as one but prints
// two lines. A cut output ends with the count of source lines left. Empty when want ==
// got.
func unifiedDiff(label, want, got string, maxLines int) string {
	if want == got {
		return ""
	}
	wantLines := strings.Split(want, "\n")
	gotLines := strings.Split(got, "\n")
	var sb strings.Builder
	fmt.Fprintf(&sb, "--- %s (on disk)\n", label)
	fmt.Fprintf(&sb, "+++ %s (generated)\n", label)
	var emitted, i, j int
	for i < len(wantLines) || j < len(gotLines) {
		if emitted >= maxLines {
			fmt.Fprintf(&sb, "... up to %d source line(s) remain unprocessed\n",
				(len(wantLines)-i)+(len(gotLines)-j))
			break
		}
		switch {
		case i >= len(wantLines):
			fmt.Fprintf(&sb, "+%s\n", gotLines[j])
			j++
		case j >= len(gotLines):
			fmt.Fprintf(&sb, "-%s\n", wantLines[i])
			i++
		case wantLines[i] == gotLines[j]:
			i++
			j++
			continue
		default:
			fmt.Fprintf(&sb, "-%s\n", wantLines[i])
			fmt.Fprintf(&sb, "+%s\n", gotLines[j])
			i++
			j++
		}
		emitted++
	}
	return sb.String()
}
