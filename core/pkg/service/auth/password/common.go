// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package password

import (
	_ "embed"
	"strings"
)

// commonFile holds a comment with the source and license of the list, an empty line,
// then one lowercase password per line.
//
//go:embed common.txt
var commonFile string

// isCommon reports whether the list holds plaintext in any letter case. It scans the
// list, since that takes far less time than the hash that follows.
func isCommon(plaintext string) bool {
	_, list, _ := strings.Cut(commonFile, "\n\n")
	for entry := range strings.SplitSeq(list, "\n") {
		if strings.EqualFold(entry, plaintext) {
			return true
		}
	}
	return false
}
