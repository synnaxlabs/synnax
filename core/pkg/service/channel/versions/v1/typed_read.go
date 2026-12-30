// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v1

import (
	"strings"
	"unicode/utf8"

	"github.com/synnaxlabs/arc/analyzer/codes"
	"github.com/synnaxlabs/arc/text"
	"go.lsp.dev/protocol"
)

// UntypeChannelReads returns the edits that remove the type of each variable of src
// that has a type and reads a channel, as the quick fix of the editor does. A v0.62
// Core let such a variable follow the channel. a is the analysis of src. It returns no
// edit for a variable that has no fix.
func UntypeChannelReads(src Source, a Analysis) []text.Edit {
	lines := strings.SplitAfter(src.Text, "\n")
	// A position of a diagnostic counts runes, not UTF-16 units.
	offset := func(p protocol.Position) int {
		before := strings.Join(lines[:p.Line], "")
		return utf8.RuneCountInString(before) + int(p.Character)
	}
	var edits []text.Edit
	for _, d := range *a.Diagnostics {
		if d.Code != codes.LiveValue.Code || len(d.Fixes) == 0 {
			continue
		}
		for _, e := range d.Fixes[0].Edits {
			edits = append(edits, text.Edit{
				Start: offset(e.Range.Start),
				End:   offset(e.Range.End),
				Text:  e.NewText,
			})
		}
	}
	return edits
}
