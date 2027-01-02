// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package handle

import (
	"strconv"
	"strings"
)

// Followed returns the handle that a rename from prev to next gives a record with the
// handle h, or an empty one when h stays. A handle follows the name for as long as it
// is prev itself, as an upgrade can leave it, or the one that prev gives, in any case
// and with or without a number, as a create adds it when another record has the handle.
// The handle of a record with no name always follows. word is the handle of a name that
// gives none, or empty.
func Followed(h Handle, prev, next, word string) Handle {
	if h == "" || next == prev ||
		(prev != "" && !ComesFrom(h, From(prev, word)) && !ComesFrom(h, prev)) {
		return ""
	}
	to := From(next, "")
	if ComesFrom(h, to) {
		return ""
	}
	return to
}

// ComesFrom reports whether h is the handle made, or made with a number after it as a
// create adds it, in any case.
func ComesFrom(h, made Handle) bool {
	h, made = Fold(h), Fold(made)
	if h == made {
		return true
	}
	i := strings.LastIndexByte(h, '_')
	if i < 0 {
		return false
	}
	n, err := strconv.Atoi(h[i+1:])
	return err == nil && n > 1 && h == Numbered(made, n)
}
